package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/kosli-dev/cli/internal/intoto"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/stretchr/testify/require"
)

func TestAttestInTotoFindsTheAttestationWithTheGivenContext(t *testing.T) {
	var requests atomic.Int32
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(github.Close)
	trustedRoot, err := root.NewTrustedRootFromPath(filepath.Join(intotoFixtures, "trusted_root.json"))
	require.NoError(t, err)
	savedTrustRoots := intotoTrustRoots
	intotoTrustRoots = func() *intoto.TrustRoots { return intoto.FixedTrustRoots(trustedRoot) }
	t.Cleanup(func() { intotoTrustRoots = savedTrustRoots })
	o := &attestInTotoOptions{
		fingerprint: intotoDigest,
		kind:        intoto.KindProvenance,
		source:      intotoSourceGitHub,
		github:      intoto.GitHubRepository{Owner: "acme", Name: "widget", Token: "a-token", BaseURL: github.URL + "/"},
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	err = o.run(cancelled, nil)

	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, requests.Load())
}
