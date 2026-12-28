package digest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/docker/cli/cli/config"
	"github.com/docker/cli/cli/config/types"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	godigest "github.com/opencontainers/go-digest"
)

// OciLookup is what a registry lookup presents and trusts. Its zero value
// presents no credential and trusts the system's certificate authorities and
// the ones the host keeps for the registry.
type OciLookup struct {
	Username string
	Password string
	// DiscoverHostCredentials lets a lookup with no Username or Password read
	// the host's auth files and run the credential helpers they name.
	DiscoverHostCredentials bool
	// TrustedRoots replaces every other certificate authority when set.
	TrustedRoots *x509.CertPool
}

// manifestMediaTypes are every manifest kind a registry may answer with, so
// it returns the digest of the manifest a pull of the same reference resolves.
var manifestMediaTypes = strings.Join([]string{
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.docker.distribution.manifest.v2+json",
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.oci.image.manifest.v1+json",
}, ", ")

// A manifest larger than this is not one, and is not read into memory.
const maxManifestBytes = 8 << 20

// registryDigest asks ref's registry for the digest of its manifest. The
// digest is whatever the registry reports, so the caller must validate it.
func registryDigest(ctx context.Context, ref name.Reference, lookup OciLookup) (godigest.Digest, error) {
	reported, err := reportedDigest(ctx, ref, lookup)
	if err != nil {
		return "", err
	}
	// A reference by digest already names the answer, so a registry that
	// reports another one is broken or lying.
	if requested, byDigest := ref.(name.Digest); byDigest && reported.String() != requested.DigestStr() {
		return "", fmt.Errorf("the registry answered with %s for a manifest requested as %s", reported, requested.DigestStr())
	}
	return reported, nil
}

func reportedDigest(ctx context.Context, ref name.Reference, lookup OciLookup) (godigest.Digest, error) {
	auth, err := lookup.authenticator(ref.Context())
	if err != nil {
		return "", err
	}

	registryHost := ref.Context().RegistryStr()
	roots := lookup.TrustedRoots
	if roots == nil {
		if roots, err = hostTrustedRoots(registryHost); err != nil {
			return "", err
		}
	}
	base := http.DefaultTransport.(*http.Transport).Clone()
	if roots != nil {
		base.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	roundTripper, err := transport.NewWithContext(ctx, ref.Context().Registry, auth,
		httpsOnly{host: registryHost, next: base}, []string{ref.Scope(transport.PullScope)})
	if err != nil {
		return "", err
	}
	client := &http.Client{Transport: roundTripper}

	manifestURL := url.URL{
		Scheme: "https",
		Host:   registryHost,
		Path:   fmt.Sprintf("/v2/%s/manifests/%s", ref.Context().RepositoryStr(), ref.Identifier()),
	}

	head, err := requestManifest(ctx, client, http.MethodHead, manifestURL)
	if err != nil {
		return "", err
	}
	_ = head.Body.Close()
	if contentDigest := head.Header.Get("Docker-Content-Digest"); head.StatusCode == http.StatusOK && contentDigest != "" {
		return godigest.Digest(contentDigest), nil
	}

	// A HEAD response has no body, so a GET is what carries the registry's
	// error message, and the manifest itself when the HEAD named no digest.
	get, err := requestManifest(ctx, client, http.MethodGet, manifestURL)
	if err != nil {
		return "", err
	}
	defer func() { _ = get.Body.Close() }()
	if err := transport.CheckError(get, http.StatusOK); err != nil {
		return "", err
	}
	if contentDigest := get.Header.Get("Docker-Content-Digest"); contentDigest != "" {
		return godigest.Digest(contentDigest), nil
	}
	return manifestDigest(ctx, get.Body)
}

// manifestDigest computes the digest of the manifest read from body.
func manifestDigest(ctx context.Context, body io.Reader) (godigest.Digest, error) {
	manifest, err := io.ReadAll(io.LimitReader(body, maxManifestBytes+1))
	if err != nil {
		return "", err
	}
	// A cancelled answer can end cleanly though cut short, when the registry
	// finishes it while the connection closes.
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if len(manifest) > maxManifestBytes {
		return "", fmt.Errorf("the registry answered with a manifest larger than %d bytes", maxManifestBytes)
	}
	return godigest.FromBytes(manifest), nil
}

// httpsOnly refuses plain HTTP to the registry. The registry client would
// otherwise fall back to it for loopback and private-network hosts, and send
// the credentials in clear.
type httpsOnly struct {
	host string
	next http.RoundTripper
}

func (t httpsOnly) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host == t.host && req.URL.Scheme != "https" {
		return nil, fmt.Errorf("refusing to contact the registry %s over plain HTTP", t.host)
	}
	return t.next.RoundTrip(req)
}

func requestManifest(ctx context.Context, client *http.Client, method string, manifestURL url.URL) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, manifestURL.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", manifestMediaTypes)
	return client.Do(req)
}

func (lookup OciLookup) authenticator(repo name.Repository) (authn.Authenticator, error) {
	if lookup.Username != "" || lookup.Password != "" {
		return &authn.Basic{Username: lookup.Username, Password: lookup.Password}, nil
	}
	if !lookup.DiscoverHostCredentials {
		return authn.Anonymous, nil
	}
	return hostAuthenticator(repo)
}

// hostAuthenticator finds the credential the host holds for repo's registry.
// Every auth file is consulted in turn, because a host can hold a Docker
// config for one registry and a Podman auth file for another.
func hostAuthenticator(repo name.Repository) (authn.Authenticator, error) {
	for _, path := range hostAuthFiles() {
		auth, found, err := authFromFile(path, repo)
		if err != nil {
			return nil, fmt.Errorf("failed to read registry credentials from %s: %w", path, err)
		}
		if found {
			return auth, nil
		}
	}
	return authn.Anonymous, nil
}

// hostAuthFiles lists the auth files that may hold registry credentials, the
// most specific first.
func hostAuthFiles() []string {
	var paths []string
	if explicit := os.Getenv("REGISTRY_AUTH_FILE"); explicit != "" {
		paths = append(paths, explicit)
	}
	if runtimeDir := os.Getenv("XDG_RUNTIME_DIR"); runtimeDir != "" {
		paths = append(paths, filepath.Join(runtimeDir, "containers", "auth.json"))
	}
	home, _ := os.UserHomeDir()
	configDir := os.Getenv("XDG_CONFIG_HOME")
	if configDir == "" && home != "" {
		configDir = filepath.Join(home, ".config")
	}
	if configDir != "" {
		paths = append(paths, filepath.Join(configDir, "containers", "auth.json"))
	}
	// Not config.Dir(), which reads the environment once per process.
	dockerConfigDir := os.Getenv(config.EnvOverrideConfigDir)
	if dockerConfigDir == "" && home != "" {
		dockerConfigDir = filepath.Join(home, ".docker")
	}
	if dockerConfigDir != "" {
		paths = append(paths, filepath.Join(dockerConfigDir, config.ConfigFileName))
	}
	return paths
}

// authFromFile reads the credential a Docker config or Podman auth file holds
// for repo's registry, running the credential helper the file names for it.
func authFromFile(path string, repo name.Repository) (authn.Authenticator, bool, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = file.Close() }()

	configFile, err := config.LoadFromReader(file)
	if err != nil {
		return nil, false, err
	}

	for _, key := range authFileKeys(repo) {
		// Not GetAuthConfig, which looks every Docker Hub name up under one key.
		found, err := configFile.GetCredentialsStore(key).Get(key)
		if err != nil {
			return nil, false, err
		}
		// A store fills ServerAddress in even when it finds nothing.
		found.ServerAddress = ""
		if found != (types.AuthConfig{}) {
			return authn.FromConfig(authn.AuthConfig{
				Username:      found.Username,
				Password:      found.Password,
				Auth:          found.Auth,
				IdentityToken: found.IdentityToken,
				RegistryToken: found.RegistryToken,
			}), true, nil
		}
	}
	return nil, false, nil
}

// authFileKeys are the names an auth file may hold repo's registry under.
// Docker Hub has three: docker login, the registry's own host name, and
// podman login each write a different one.
func authFileKeys(repo name.Repository) []string {
	if repo.RegistryStr() == name.DefaultRegistry {
		return []string{authn.DefaultAuthKey, name.DefaultRegistry, "docker.io"}
	}
	return []string{repo.RegistryStr()}
}

// registryCertDirs are the system-wide directories that hold one
// subdirectory of CA certificates per registry. The second is where Docker
// itself looks, so a host set up for docker pull is already set up for this.
var registryCertDirs = []string{"/etc/containers/certs.d", "/etc/docker/certs.d"}

// hostTrustedRoots returns the system's certificate authorities plus the ones
// the host keeps for registryHost, or nil when it keeps none.
func hostTrustedRoots(registryHost string) (*x509.CertPool, error) {
	certDirs := registryCertDirs
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		certDirs = append([]string{filepath.Join(home, ".config", "containers", "certs.d")}, certDirs...)
	}

	// Only the first directory that exists is read, as Podman does.
	for _, certDir := range certDirs {
		entries, err := os.ReadDir(filepath.Join(certDir, registryHost))
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			continue
		}
		if err != nil {
			return nil, err
		}

		var roots *x509.CertPool
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".crt") {
				continue
			}
			path := filepath.Join(certDir, registryHost, entry.Name())
			pem, err := os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("failed to read the registry certificate authority %s: %w", path, err)
			}
			if roots == nil {
				if roots, err = x509.SystemCertPool(); err != nil {
					return nil, err
				}
			}
			if !roots.AppendCertsFromPEM(pem) {
				return nil, fmt.Errorf("the registry certificate authority %s holds no certificate", path)
			}
		}
		return roots, nil
	}
	return nil, nil
}
