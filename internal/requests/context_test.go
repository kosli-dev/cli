package requests

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/require"
)

// stalledServer answers no request until the test ends. started receives one
// value per request that arrived.
func stalledServer(t *testing.T) (server *httptest.Server, started chan struct{}, requests *atomic.Int32) {
	t.Helper()
	started = make(chan struct{}, 10)
	requests = &atomic.Int32{}
	release := make(chan struct{})
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		started <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	return server, started, requests
}

func newRetryingClient(t *testing.T) *Client {
	t.Helper()
	client, err := NewKosliClient("", 3, false, logger.NewStandardLogger())
	require.NoError(t, err)
	return client
}

func TestDoAbortsARequestInFlightWhenItsContextIsCancelled(t *testing.T) {
	server, started, requests := stalledServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, err := newRetryingClient(t).Do(&RequestParams{Context: ctx, Method: http.MethodGet, URL: server.URL})
		done <- err
	}()
	<-started
	cancel()

	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("the request did not return after its context was cancelled")
	}
	require.EqualValues(t, 1, requests.Load(), "a cancelled request was retried")
}

func TestUploadAbortsAnUploadInFlightWhenItsContextIsCancelled(t *testing.T) {
	server, started, requests := stalledServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- newRetryingClient(t).Upload(&UploadParams{
			Context: ctx, Method: http.MethodPut, URL: server.URL, Body: bytes.NewReader([]byte("content")), Size: 7,
		})
	}()
	<-started
	cancel()

	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("the upload did not return after its context was cancelled")
	}
	require.EqualValues(t, 1, requests.Load(), "a cancelled upload was retried")
}

func TestDoDoesNotSendARequestWhoseContextIsAlreadyCancelled(t *testing.T) {
	server, _, requests := stalledServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := newRetryingClient(t).Do(&RequestParams{Context: ctx, Method: http.MethodGet, URL: server.URL})

	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, requests.Load())
}

func TestDoHandsTheRequestContextToTheTokenSourceAndRenewal(t *testing.T) {
	type key struct{}
	ctx := context.WithValue(context.Background(), key{}, "the command's context")
	var statuses atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if statuses.Add(1) == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()

	client := newRetryingClient(t)
	var sourceCtx, renewCtx context.Context
	client.UseTokenSource("stored", func(ctx context.Context) (string, error) {
		sourceCtx = ctx
		return "stored", nil
	})
	client.RenewSourcedToken(func(ctx context.Context, _ string) (string, error) {
		renewCtx = ctx
		return "renewed", nil
	})

	_, err := client.Do(&RequestParams{Context: ctx, Method: http.MethodGet, URL: server.URL, Token: "stored"})

	require.NoError(t, err)
	require.Equal(t, "the command's context", sourceCtx.Value(key{}))
	require.Equal(t, "the command's context", renewCtx.Value(key{}))
}

func TestARequestWithoutAContextIsRefused(t *testing.T) {
	client := newRetryingClient(t)

	_, err := client.Do(&RequestParams{Method: http.MethodGet, URL: "http://localhost:1"})
	require.EqualError(t, err, "request to http://localhost:1 has no context")

	err = client.Upload(&UploadParams{Method: http.MethodPut, URL: "http://localhost:1", Body: bytes.NewReader(nil)})
	require.EqualError(t, err, "request to http://localhost:1 has no context")
	require.False(t, errors.Is(err, context.Canceled))
}

// A refresh uses a token that works only once, so one that has started must
// finish: cut short, the new token is lost and the stored login with it.
func TestCancellingARequestDoesNotCancelItsTokenSourceOrRenewal(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	t.Run("token source", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		client := newRetryingClient(t)
		var sourceErr error
		client.UseTokenSource("stored", func(sourceCtx context.Context) (string, error) {
			cancel()
			sourceErr = sourceCtx.Err()
			return "refreshed", nil
		})
		before := requests.Load()

		_, err := client.Do(&RequestParams{Context: ctx, Method: http.MethodGet, URL: server.URL, Token: "stored"})

		require.NoError(t, sourceErr, "the token source saw the cancellation")
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, before, requests.Load(), "the request was sent after its context was cancelled")
	})

	t.Run("renewal", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		client := newRetryingClient(t)
		client.UseTokenSource("stored", func(context.Context) (string, error) { return "stored", nil })
		var renewErr error
		client.RenewSourcedToken(func(renewCtx context.Context, _ string) (string, error) {
			cancel()
			renewErr = renewCtx.Err()
			return "renewed", nil
		})
		before := requests.Load()

		_, err := client.Do(&RequestParams{Context: ctx, Method: http.MethodGet, URL: server.URL, Token: "stored"})

		require.NoError(t, renewErr, "the renewal saw the cancellation")
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, before+1, requests.Load(), "the request was sent again after its context was cancelled")
	})
}
