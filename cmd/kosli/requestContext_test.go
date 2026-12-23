package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A command waiting for Kosli to answer fails with the context's error as soon
// as its context is cancelled, and the request is not sent again.
func TestACommandFailsWithTheContextErrorWhenCancelledDuringARequest(t *testing.T) {
	started := make(chan struct{}, 10)
	release := make(chan struct{})
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		started <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)

	saved := global
	defer func() { global = saved }()
	args := []string{"list", "flows", "--host", server.URL, "--org", "acme", "--api-token", "secret-token"}
	cmd, err := newRootCmd(io.Discard, io.Discard, args)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- innerMain(ctx, cmd, append([]string{"kosli"}, args...)) }()
	<-started
	cancel()

	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("the command did not return after its context was cancelled")
	}
	require.EqualValues(t, 1, requests.Load(), "the cancelled request was sent again")
}
