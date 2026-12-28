package main

import (
	"context"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/digest"
	"github.com/stretchr/testify/require"
)

// heldLookup cancels the command when a fingerprint lookup arrives, and then
// waits for the lookup to end.
func heldLookup(t *testing.T, lookups *atomic.Int32, cancel func()) http.HandlerFunc {
	return func(_ http.ResponseWriter, r *http.Request) {
		lookups.Add(1)
		cancel()
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
			t.Error("the lookup was not ended by the cancellation")
		}
	}
}

// holdingRegistry starts a registry that holds every request, and returns the
// name of an image in it.
func holdingRegistry(t *testing.T, lookups *atomic.Int32, cancel func()) string {
	t.Helper()
	registry := httptest.NewTLSServer(heldLookup(t, lookups, cancel))
	t.Cleanup(registry.Close)
	roots := x509.NewCertPool()
	roots.AddCert(registry.Certificate())
	t.Cleanup(digest.SetOciLookupOverride(func(lookup *digest.OciLookup) {
		*lookup = digest.OciLookup{TrustedRoots: roots}
	}))
	return registry.Listener.Addr().String() + "/acme/app:1.0"
}

// holdingDockerDaemon points docker clients at a daemon that lists two running
// containers and holds every request to inspect an image.
func holdingDockerDaemon(t *testing.T, lookups *atomic.Int32, cancel func()) {
	t.Helper()
	inspect := heldLookup(t, lookups, cancel)
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/_ping":
			w.Header().Set("Api-Version", "1.51")
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `[{"Id": "1", "Names": ["/one"], "Image": "acme/one:1"}, {"Id": "2", "Names": ["/two"], "Image": "acme/two:1"}]`)
		default:
			inspect(w, r)
		}
	}))
	t.Cleanup(daemon.Close)
	t.Setenv("DOCKER_HOST", "tcp://"+daemon.Listener.Addr().String())
}

func TestACommandCancelledDuringAFingerprintLookupEndsThere(t *testing.T) {
	const image = "<image>"
	trail := []string{"--flow", "flow", "--trail", "trail", "--name", "app"}
	urls := []string{"--build-url", "https://example.com/build", "--commit-url", "https://example.com/commit"}
	with := func(command []string, flags ...[]string) []string {
		for _, f := range flags {
			command = append(command, f...)
		}
		return command
	}
	fingerprinting := map[string][]string{
		"fingerprint":     {"fingerprint", image},
		"allow artifact":  {"allow", "artifact", image, "--environment", "prod", "--reason", "because"},
		"assert artifact": {"assert", "artifact", image, "--flow", "flow"},
		"report artifact": with([]string{"report", "artifact", image, "--flow", "flow", "--git-commit", "HEAD", "--repo-root", "../.."}, urls),
		"attest artifact": with([]string{"attest", "artifact", image, "--commit", "HEAD", "--repo-root", "../.."}, trail, urls),
		"attest generic":  with([]string{"attest", "generic", image}, trail),
	}

	run := func(t *testing.T, lookups *atomic.Int32, ctx context.Context, args []string) {
		var sent atomic.Int32
		kosli := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
		t.Cleanup(kosli.Close)
		saved := global
		t.Cleanup(func() { global = saved })
		args = append(args, "--host", kosli.URL, "--org", "acme", "--api-token", "secret-token", "--max-api-retries", "0")
		cmd, err := newRootCmd(io.Discard, io.Discard, args)
		require.NoError(t, err)

		err = innerMain(ctx, cmd, append([]string{"kosli"}, args...))

		require.ErrorIs(t, err, context.Canceled)
		require.EqualValues(t, 1, lookups.Load())
		require.Zero(t, sent.Load(), "the command went on to Kosli")
	}

	for name, command := range fingerprinting {
		t.Run(name+", registry", func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var lookups atomic.Int32
			held := holdingRegistry(t, &lookups, cancel)
			args := strings.Split(strings.ReplaceAll(strings.Join(command, "\n"), image, held), "\n")
			run(t, &lookups, ctx, append(args, "--artifact-type", "oci"))
		})
		t.Run(name+", docker", func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var lookups atomic.Int32
			holdingDockerDaemon(t, &lookups, cancel)
			args := strings.Split(strings.ReplaceAll(strings.Join(command, "\n"), image, "acme/app:1.0"), "\n")
			run(t, &lookups, ctx, append(args, "--artifact-type", "docker"))
		})
	}

	for name, args := range map[string][]string{
		"snapshot docker":           {"snapshot", "docker", "prod"},
		"snapshot docker --generic": {"snapshot", "docker", "prod", "--generic"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var lookups atomic.Int32
			holdingDockerDaemon(t, &lookups, cancel)
			run(t, &lookups, ctx, args)
		})
	}
}

// The build is over, so the interrupt decides the exit code and not the build.
func TestRunBuildInterruptedDuringTheFingerprintLookupIsNotABuildFailure(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	var lookups atomic.Int32
	image := holdingRegistry(t, &lookups, func() { cancel(&interruptedError{sig: syscall.SIGTERM}) })
	o := &attestArtifactOptions{
		fingerprintOptions: &fingerprintOptions{artifactType: "oci"},
		buildCmd:           []string{"go", "version"},
	}

	err := o.runBuild(ctx, image, nil, io.Discard, io.Discard)

	require.ErrorContains(t, err, "interrupted by SIGTERM")
	_, buildFailed := buildExitCode(err)
	require.False(t, buildFailed, err)
	require.EqualValues(t, 1, lookups.Load())
}
