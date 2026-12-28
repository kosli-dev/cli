package digest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/stretchr/testify/require"
)

// recordingRegistry is a fake registry that records the Authorization header
// of every manifest request it is sent.
type recordingRegistry struct {
	host string
	// user and secret are the only credentials a registry requiring them accepts.
	user   string
	secret string

	mu             sync.Mutex
	authorizations []string
}

func (r *recordingRegistry) manifestAuthorizations() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.authorizations...)
}

// newRecordingRegistry starts a fake registry that lookups trust. With
// requireBasicAuth it answers only requests carrying its user and secret.
func newRecordingRegistry(t *testing.T, requireBasicAuth bool, manifest http.HandlerFunc) *recordingRegistry {
	t.Helper()
	registry := &recordingRegistry{user: randomSecret(t), secret: randomSecret(t)}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requireBasicAuth {
			user, secret, ok := r.BasicAuth()
			if !ok || user != registry.user || secret != registry.secret {
				w.Header().Set("WWW-Authenticate", `Basic realm="fake"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		if r.URL.Path == "/v2/" {
			w.WriteHeader(http.StatusOK)
			return
		}
		registry.mu.Lock()
		registry.authorizations = append(registry.authorizations, r.Header.Get("Authorization"))
		registry.mu.Unlock()
		manifest(w, r)
	}))
	t.Cleanup(srv.Close)
	trustFakeRegistry(t, srv)
	registry.host = registryHost(t, srv)
	return registry
}

// randomSecret makes up a credential, so the tests hold no literal one.
func randomSecret(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 16)
	_, err := rand.Read(raw)
	require.NoError(t, err)
	return hex.EncodeToString(raw)
}

// authFile is an auth file holding the registry's own credentials.
func (r *recordingRegistry) authFile() string {
	return authFileFor(r.host, r.user, r.secret)
}

// staleAuthFile is an auth file holding credentials the registry refuses.
func (r *recordingRegistry) staleAuthFile() string {
	return authFileFor(r.host, r.user, r.secret+"-stale")
}

func manifestWithDigest(contentDigest string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Docker-Content-Digest", contentDigest)
		w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
		w.WriteHeader(http.StatusOK)
	}
}

// isolatedHost points every auth file location at an empty temporary home, so
// a test sees only the auth files it writes and never the developer's own.
func isolatedHost(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("DOCKER_CONFIG", "")
	t.Setenv("REGISTRY_AUTH_FILE", "")
	return home
}

func writeAuthFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func authFileFor(host, user, secret string) string {
	auth := base64.StdEncoding.EncodeToString([]byte(user + ":" + secret))
	return fmt.Sprintf(`{"auths": {%q: {"auth": %q}}}`, host, auth)
}

func TestOciSha256DiscoversHostCredentials(t *testing.T) {
	want := strings.Repeat("a", 64)

	for _, tc := range []struct {
		name string
		// arrange writes the host's auth files for the registry.
		arrange func(t *testing.T, home string, registry *recordingRegistry)
	}{
		{
			name: "from the Docker config file",
			arrange: func(t *testing.T, home string, registry *recordingRegistry) {
				writeAuthFile(t, filepath.Join(home, ".docker", "config.json"),
					registry.authFile())
			},
		},
		{
			name: "from the Docker config in $DOCKER_CONFIG",
			arrange: func(t *testing.T, home string, registry *recordingRegistry) {
				dir := filepath.Join(home, "elsewhere")
				t.Setenv("DOCKER_CONFIG", dir)
				writeAuthFile(t, filepath.Join(dir, "config.json"),
					registry.authFile())
			},
		},
		{
			name: "from the Podman auth file",
			arrange: func(t *testing.T, home string, registry *recordingRegistry) {
				writeAuthFile(t, filepath.Join(home, ".config", "containers", "auth.json"),
					registry.authFile())
			},
		},
		{
			name: "from the Podman auth file in $XDG_RUNTIME_DIR",
			arrange: func(t *testing.T, home string, registry *recordingRegistry) {
				dir := filepath.Join(home, "run")
				t.Setenv("XDG_RUNTIME_DIR", dir)
				writeAuthFile(t, filepath.Join(dir, "containers", "auth.json"),
					registry.authFile())
			},
		},
		{
			// A host can hold both files, so finding one must not end the search.
			name: "from the Podman auth file when the Docker config holds another registry",
			arrange: func(t *testing.T, home string, registry *recordingRegistry) {
				writeAuthFile(t, filepath.Join(home, ".docker", "config.json"),
					authFileFor("other.example.com", "someone", randomSecret(t)))
				writeAuthFile(t, filepath.Join(home, ".config", "containers", "auth.json"),
					registry.authFile())
			},
		},
		{
			name: "from the Docker config when the Podman auth file holds another registry",
			arrange: func(t *testing.T, home string, registry *recordingRegistry) {
				writeAuthFile(t, filepath.Join(home, ".config", "containers", "auth.json"),
					authFileFor("other.example.com", "someone", randomSecret(t)))
				writeAuthFile(t, filepath.Join(home, ".docker", "config.json"),
					registry.authFile())
			},
		},
		{
			name: "from $REGISTRY_AUTH_FILE ahead of the Docker config",
			arrange: func(t *testing.T, home string, registry *recordingRegistry) {
				writeAuthFile(t, filepath.Join(home, ".docker", "config.json"),
					registry.staleAuthFile())
				authFile := filepath.Join(home, "ci-auth.json")
				t.Setenv("REGISTRY_AUTH_FILE", authFile)
				writeAuthFile(t, authFile, registry.authFile())
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := isolatedHost(t)
			registry := newRecordingRegistry(t, true, manifestWithDigest("sha256:"+want))
			tc.arrange(t, home, registry)

			fingerprint, err := OciSha256(context.Background(), registry.host+"/repo:tag", "", "")

			require.NoError(t, err)
			require.Equal(t, want, fingerprint)
		})
	}
}

func TestOciSha256DiscoversCredentialsFromACredentialHelper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake credential helper is a shell script")
	}
	home := isolatedHost(t)
	want := strings.Repeat("a", 64)
	registry := newRecordingRegistry(t, true, manifestWithDigest("sha256:"+want))

	helperDir := t.TempDir()
	helper := fmt.Sprintf("#!/bin/sh\necho '{\"ServerURL\":%q,\"Username\":%q,\"Secret\":%q}'\n",
		registry.host, registry.user, registry.secret)
	require.NoError(t, os.WriteFile(filepath.Join(helperDir, "docker-credential-fake"), []byte(helper), 0o700))
	t.Setenv("PATH", helperDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	writeAuthFile(t, filepath.Join(home, ".docker", "config.json"),
		fmt.Sprintf(`{"credHelpers": {%q: "fake"}}`, registry.host))

	fingerprint, err := OciSha256(context.Background(), registry.host+"/repo:tag", "", "")

	require.NoError(t, err)
	require.Equal(t, want, fingerprint)
}

func TestOciSha256PresentsCallerCredentialsAheadOfTheHosts(t *testing.T) {
	home := isolatedHost(t)
	want := strings.Repeat("a", 64)
	registry := newRecordingRegistry(t, true, manifestWithDigest("sha256:"+want))
	writeAuthFile(t, filepath.Join(home, ".docker", "config.json"),
		registry.staleAuthFile())

	fingerprint, err := OciSha256(context.Background(), registry.host+"/repo:tag", registry.user, registry.secret)

	require.NoError(t, err)
	require.Equal(t, want, fingerprint)
}

func TestOciSha256IsAnonymousWhenTheHostHoldsNoCredentials(t *testing.T) {
	isolatedHost(t)
	want := strings.Repeat("a", 64)
	registry := newRecordingRegistry(t, false, manifestWithDigest("sha256:"+want))

	fingerprint, err := OciSha256(context.Background(), registry.host+"/repo:tag", "", "")

	require.NoError(t, err)
	require.Equal(t, want, fingerprint)
	require.Equal(t, []string{""}, registry.manifestAuthorizations())
}

// The anonymous lookup resolves registries named by an untrusted source, so it
// must not offer them a credential the host holds, even one filed under that
// very registry.
func TestOciSha256AnonymousPresentsNoHostCredential(t *testing.T) {
	home := isolatedHost(t)
	want := strings.Repeat("a", 64)
	registry := newRecordingRegistry(t, false, manifestWithDigest("sha256:"+want))
	hostCredentials := registry.authFile()
	writeAuthFile(t, filepath.Join(home, ".docker", "config.json"), hostCredentials)
	writeAuthFile(t, filepath.Join(home, ".config", "containers", "auth.json"), hostCredentials)

	fingerprint, err := OciSha256Anonymous(context.Background(), registry.host+"/repo:tag")

	require.NoError(t, err)
	require.Equal(t, want, fingerprint)
	require.Equal(t, []string{""}, registry.manifestAuthorizations())
}

func TestOciSha256NamesAnAuthFileItCannotParse(t *testing.T) {
	home := isolatedHost(t)
	registry := newRecordingRegistry(t, false, manifestWithDigest("sha256:"+strings.Repeat("a", 64)))
	dockerConfig := filepath.Join(home, ".docker", "config.json")
	writeAuthFile(t, dockerConfig, "{not json")

	fingerprint, err := OciSha256(context.Background(), registry.host+"/repo:tag", "", "")

	require.ErrorContains(t, err, dockerConfig)
	require.Empty(t, fingerprint)
	require.Empty(t, registry.manifestAuthorizations(), "no request should follow unreadable credentials")
}

func TestOciSha256DigestsTheManifestWhenTheRegistryNamesNoDigest(t *testing.T) {
	isolatedHost(t)
	manifest := []byte(`{"schemaVersion": 2}`)
	registry := newRecordingRegistry(t, false, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(manifest)
		}
	})
	sum := sha256.Sum256(manifest)

	fingerprint, err := OciSha256Anonymous(context.Background(), registry.host+"/repo:tag")

	require.NoError(t, err)
	require.Equal(t, hex.EncodeToString(sum[:]), fingerprint)
}

func TestOciSha256ReportsTheRegistrysOwnError(t *testing.T) {
	isolatedHost(t)
	registry := newRecordingRegistry(t, false, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"errors":[{"code":"MANIFEST_UNKNOWN","message":"manifest unknown"}]}`))
		}
	})

	fingerprint, err := OciSha256Anonymous(context.Background(), registry.host+"/repo:missing")

	require.ErrorContains(t, err, "MANIFEST_UNKNOWN")
	require.Empty(t, fingerprint)
}

// The registry client falls back to plain HTTP for loopback and private-network
// hosts, which would send credentials in clear.
func TestOciSha256RefusesAPlainHTTPRegistry(t *testing.T) {
	isolatedHost(t)
	var requests int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")

	fingerprint, err := OciSha256(context.Background(), host+"/repo:tag", randomSecret(t), randomSecret(t))

	require.Error(t, err)
	require.Empty(t, fingerprint)
	mu.Lock()
	defer mu.Unlock()
	require.Zero(t, requests, "nothing may be sent to a registry over plain HTTP")
}

// Docker Hub is filed under a different name by each tool that logs in to it.
func TestAuthFromFileFindsDockerHubCredentialsUnderEachOfItsNames(t *testing.T) {
	hub, err := name.NewRepository("library/alpine")
	require.NoError(t, err)

	for _, key := range []string{"https://index.docker.io/v1/", "index.docker.io", "docker.io"} {
		t.Run(key, func(t *testing.T) {
			user, secret := randomSecret(t), randomSecret(t)
			path := filepath.Join(t.TempDir(), "auth.json")
			writeAuthFile(t, path, authFileFor(key, user, secret))

			auth, found, err := authFromFile(path, hub)

			require.NoError(t, err)
			require.True(t, found)
			presented, err := auth.Authorization()
			require.NoError(t, err)
			require.Equal(t, user, presented.Username)
			require.Equal(t, secret, presented.Password)
		})
	}
}

// A registry asked for one digest must not be able to answer with another.
func TestOciSha256RefusesADigestOtherThanTheOneRequested(t *testing.T) {
	requested := "sha256:" + strings.Repeat("a", 64)
	other := "sha256:" + strings.Repeat("b", 64)

	for _, tc := range []struct {
		name     string
		manifest http.HandlerFunc
	}{
		{name: "named in the response header", manifest: manifestWithDigest(other)},
		{
			name: "of the manifest it sends",
			manifest: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
				w.WriteHeader(http.StatusOK)
				if r.Method == http.MethodGet {
					_, _ = w.Write([]byte(`{"schemaVersion": 2}`))
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolatedHost(t)
			registry := newRecordingRegistry(t, false, tc.manifest)

			fingerprint, err := OciSha256Anonymous(context.Background(), registry.host+"/repo@"+requested)

			require.ErrorContains(t, err, "the registry answered with")
			require.ErrorContains(t, err, requested)
			require.Empty(t, fingerprint)
		})
	}
}

func TestOciSha256AcceptsTheDigestRequested(t *testing.T) {
	isolatedHost(t)
	want := strings.Repeat("a", 64)
	registry := newRecordingRegistry(t, false, manifestWithDigest("sha256:"+want))

	fingerprint, err := OciSha256Anonymous(context.Background(), registry.host+"/repo@sha256:"+want)

	require.NoError(t, err)
	require.Equal(t, want, fingerprint)
}

// writeRegistryCA saves srv's certificate where a host keeps the CA of one
// registry: <certsDir>/<registry host>/ca.crt.
func writeRegistryCA(t *testing.T, certsDir, host string, srv *httptest.Server) {
	t.Helper()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	writeAuthFile(t, filepath.Join(certsDir, host, "ca.crt"), string(ca))
}

// systemCertDirs points the system-wide certificate directories at temporary
// ones, so a test never reads the developer's /etc.
func systemCertDirs(t *testing.T) (containers, docker string) {
	t.Helper()
	containers, docker = t.TempDir(), t.TempDir()
	previous := registryCertDirs
	registryCertDirs = []string{containers, docker}
	t.Cleanup(func() { registryCertDirs = previous })
	return containers, docker
}

func TestOciSha256TrustsARegistryCAFromTheHostsCertificateDirectories(t *testing.T) {
	want := strings.Repeat("a", 64)

	for _, tc := range []struct {
		name string
		// certsDir picks the directory the CA is saved under.
		certsDir func(home, containers, docker string) string
	}{
		{
			name:     "the user's containers directory",
			certsDir: func(home, _, _ string) string { return filepath.Join(home, ".config", "containers", "certs.d") },
		},
		{
			name:     "the system's containers directory",
			certsDir: func(_, containers, _ string) string { return containers },
		},
		{
			name:     "the system's Docker directory",
			certsDir: func(_, _, docker string) string { return docker },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := isolatedHost(t)
			containers, docker := systemCertDirs(t)
			srv := fakeRegistry(t, "sha256:"+want)
			host := registryHost(t, srv)
			writeRegistryCA(t, tc.certsDir(home, containers, docker), host, srv)

			fingerprint, err := OciSha256Anonymous(context.Background(), host+"/repo:tag")

			require.NoError(t, err)
			require.Equal(t, want, fingerprint)
		})
	}
}

func TestOciSha256DoesNotTrustAnotherRegistrysCA(t *testing.T) {
	isolatedHost(t)
	containers, _ := systemCertDirs(t)
	srv := fakeRegistry(t, "sha256:"+strings.Repeat("a", 64))
	writeRegistryCA(t, containers, "another.example.com", srv)

	_, err := OciSha256Anonymous(context.Background(), registryHost(t, srv)+"/repo:tag")

	var certErr x509.UnknownAuthorityError
	require.ErrorAs(t, err, &certErr)
}

func TestOciSha256NamesARegistryCAItCannotRead(t *testing.T) {
	isolatedHost(t)
	containers, _ := systemCertDirs(t)
	srv := fakeRegistry(t, "sha256:"+strings.Repeat("a", 64))
	host := registryHost(t, srv)
	broken := filepath.Join(containers, host, "ca.crt")
	writeAuthFile(t, broken, "not a certificate")

	_, err := OciSha256Anonymous(context.Background(), host+"/repo:tag")

	require.ErrorContains(t, err, broken)
}
