package digest

import (
	"context"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	godigest "github.com/opencontainers/go-digest"
	"github.com/stretchr/testify/require"
)

// fakeRegistry answers the manifest HEAD with a chosen Docker-Content-Digest.
func fakeRegistry(t *testing.T, contentDigest string) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Docker-Content-Digest", contentDigest)
		w.Header().Set("Content-Type", "application/vnd.docker.distribution.manifest.v2+json")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func registryHost(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	parsed, err := url.Parse(srv.URL)
	require.NoError(t, err)
	return parsed.Host
}

// trustFakeRegistry makes lookups trust the fake's self-signed certificate.
func trustFakeRegistry(t *testing.T, srv *httptest.Server) {
	t.Helper()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	t.Cleanup(SetOciLookupOverride(func(lookup *OciLookup) {
		lookup.TrustedRoots = roots
	}))
}

// TestOciSha256RejectsNonSha256RegistryDigest covers a registry answering with
// an algorithm other than sha256. go-digest accepts sha384 and sha512, so
// without an explicit check the digest string cannot be split as assumed.
func TestOciSha256RejectsNonSha256RegistryDigest(t *testing.T) {
	for _, tc := range []struct {
		algorithm     string
		contentDigest string
	}{
		{algorithm: "sha384", contentDigest: "sha384:" + strings.Repeat("b", 96)},
		{algorithm: "sha512", contentDigest: "sha512:" + strings.Repeat("c", 128)},
	} {
		t.Run(tc.algorithm, func(t *testing.T) {
			srv := fakeRegistry(t, tc.contentDigest)
			trustFakeRegistry(t, srv)
			host := registryHost(t, srv)

			fingerprint, err := OciSha256Anonymous(context.Background(), host+"/repo:tag")

			require.Error(t, err)
			require.Empty(t, fingerprint)
			require.Contains(t, err.Error(), "Kosli fingerprints are sha256")
			require.Contains(t, err.Error(), tc.algorithm)
		})
	}
}

func TestOciSha256ReturnsTheSha256Fingerprint(t *testing.T) {
	want := strings.Repeat("a", 64)
	srv := fakeRegistry(t, "sha256:"+want)
	trustFakeRegistry(t, srv)
	host := registryHost(t, srv)

	fingerprint, err := OciSha256Anonymous(context.Background(), host+"/repo:tag")

	require.NoError(t, err)
	require.Equal(t, want, fingerprint)
}

// Without the override, TLS verification rejects the fake's self-signed certificate.
func TestOciSha256RefusesAFakeRegistryWithoutTheOverride(t *testing.T) {
	host := registryHost(t, fakeRegistry(t, "sha256:"+strings.Repeat("a", 64)))

	fingerprint, err := OciSha256Anonymous(context.Background(), host+"/repo:tag")

	var certErr x509.UnknownAuthorityError
	require.ErrorAs(t, err, &certErr, "must fail on TLS verification, not on something incidental")
	require.Empty(t, fingerprint)
}

// Concurrent Set/restore pairs would lose updates and leave an override
// installed, so only readers race the single setter.
func TestSetOciLookupOverride_Race(t *testing.T) {
	fake := func(lookup *OciLookup) { lookup.DiscoverHostCredentials = true }
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			applyOciLookupOverride(&OciLookup{})
		}()
	}
	for i := 0; i < 50; i++ {
		SetOciLookupOverride(fake)()
	}
	wg.Wait()

	lookup := OciLookup{}
	applyOciLookupOverride(&lookup)
	require.False(t, lookup.DiscoverHostCredentials, "override leaked")
}

// TestLookupFor pins the credential decision itself, which is the load-bearing
// property of the anonymous lookup: only the caller-or-host source with no
// caller credentials may discover the host's.
func TestLookupFor(t *testing.T) {
	for _, tc := range []struct {
		name     string
		source   credentialSource
		username string
		password string
		want     OciLookup
	}{
		{
			name:   "no credentials presents nothing, not discovery",
			source: noCredentials,
			want:   OciLookup{},
		},
		{
			name:     "no credentials ignores any credentials passed alongside it",
			source:   noCredentials,
			username: "user",
			password: "pass",
			want:     OciLookup{},
		},
		{
			name:     "caller credentials are presented, without discovery",
			source:   callerOrHostCredentials,
			username: "user",
			password: "pass",
			want:     OciLookup{Username: "user", Password: "pass"},
		},
		{
			name:     "caller credentials, password only",
			source:   callerOrHostCredentials,
			password: "pass",
			want:     OciLookup{Password: "pass"},
		},
		{
			name:   "no caller credentials enables discovery",
			source: callerOrHostCredentials,
			want:   OciLookup{DiscoverHostCredentials: true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, lookupFor(tc.source, tc.username, tc.password))
		})
	}
}

// TestNoCredentialsIsTheZeroValue means a lookup that fails to state its
// credential source presents nothing rather than the host's credentials.
func TestNoCredentialsIsTheZeroValue(t *testing.T) {
	var unset credentialSource
	require.Equal(t, noCredentials, unset)
	require.False(t, lookupFor(unset, "", "").DiscoverHostCredentials)
}

func TestSha256FingerprintFromDigest(t *testing.T) {
	validHex := strings.Repeat("a", 64)

	for _, tc := range []struct {
		name        string
		digest      string
		want        string
		wantErrText string
	}{
		{name: "sha256 digest yields its hex", digest: "sha256:" + validHex, want: validHex},
		{name: "sha384 is rejected", digest: "sha384:" + strings.Repeat("b", 96), wantErrText: "algorithm is sha384"},
		{name: "sha512 is rejected", digest: "sha512:" + strings.Repeat("c", 128), wantErrText: "algorithm is sha512"},
		{name: "empty is rejected", digest: "", wantErrText: "unparseable digest"},
		{name: "bare hex without an algorithm is rejected", digest: validHex, wantErrText: "unparseable digest"},
		{name: "non hex is rejected", digest: "sha256:" + strings.Repeat("z", 64), wantErrText: "unparseable digest"},
		{name: "uppercase hex is rejected", digest: "sha256:" + strings.Repeat("A", 64), wantErrText: "unparseable digest"},
		{name: "wrong length is rejected", digest: "sha256:" + strings.Repeat("a", 63), wantErrText: "unparseable digest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Sha256FingerprintFromDigest(tc.digest)
			if tc.wantErrText != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.wantErrText)
				require.Empty(t, got)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestSha256FingerprintValidatesWhatItIsHanded covers the exported typed entry
// point. godigest.Digest is a string type, so an unvalidated value must not be
// split into a fingerprint.
func TestSha256FingerprintValidatesWhatItIsHanded(t *testing.T) {
	for _, tc := range []struct{ name, digest string }{
		{name: "non hex encoded portion", digest: "sha256:hello"},
		{name: "empty encoded portion", digest: "sha256:"},
		{name: "uppercase encoded portion", digest: "sha256:" + strings.Repeat("A", 64)},
		{name: "wrong length", digest: "sha256:abc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Sha256Fingerprint(godigest.Digest(tc.digest))
			require.Error(t, err)
			require.Empty(t, got)
			require.Contains(t, err.Error(), "invalid digest")
		})
	}

	valid := strings.Repeat("a", 64)
	got, err := Sha256Fingerprint(godigest.Digest("sha256:" + valid))
	require.NoError(t, err)
	require.Equal(t, valid, got)
}
