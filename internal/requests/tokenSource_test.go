package requests

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/require"
)

// countingSource gives each token of tokens in turn, and counts its calls.
func countingSource(calls *int, tokens ...string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) {
		token := tokens[min(*calls, len(tokens)-1)]
		*calls++
		return token, nil
	}
}

func TestARequestWithTheSourcedTokenCarriesWhatTheSourceGivesWhenItIsSent(t *testing.T) {
	kosli, seen := recordingServer(t)
	client := newTestClient(t)
	calls := 0
	client.UseTokenSource("first-token", countingSource(&calls, "first-token", "refreshed-token"))

	for range 2 {
		_, err := client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: kosli.URL, Token: "first-token"})
		require.NoError(t, err)
	}

	require.Len(t, *seen, 2)
	require.Equal(t, "Bearer first-token", (*seen)[0].Get("Authorization"))
	require.Equal(t, "Bearer refreshed-token", (*seen)[1].Get("Authorization"))
}

func TestARequestWithAnotherTokenIsSentWithItAndTheSourceIsNotAsked(t *testing.T) {
	kosli, seen := recordingServer(t)
	client := newTestClient(t)
	calls := 0
	client.UseTokenSource("first-token", countingSource(&calls, "refreshed-token"))

	_, err := client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: kosli.URL, Token: "given-token"})
	require.NoError(t, err)
	_, err = client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: kosli.URL})
	require.NoError(t, err)

	require.Equal(t, "Bearer given-token", (*seen)[0].Get("Authorization"))
	require.Empty(t, (*seen)[1].Get("Authorization"))
	require.Zero(t, calls)
}

func TestARequestWhoseSourceFailsIsNotSent(t *testing.T) {
	kosli, seen := recordingServer(t)
	client := newTestClient(t)
	client.UseTokenSource("first-token", func(context.Context) (string, error) {
		return "", errors.New("the login has ended")
	})

	_, err := client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: kosli.URL, Token: "first-token"})
	require.EqualError(t, err, "the login has ended")
	require.Empty(t, *seen)
}

func TestADryRunDoesNotAskTheSource(t *testing.T) {
	client := newTestClient(t)
	calls := 0
	client.UseTokenSource("first-token", countingSource(&calls, "refreshed-token"))

	_, err := client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: "https://kosli.example", Token: "first-token", DryRun: true})
	require.NoError(t, err)
	require.Zero(t, calls)
}

// failingOnceServer answers the first request with 503, so the client retries,
// and every later one with 200. It records the headers of each.
func failingOnceServer(t *testing.T) (*httptest.Server, *[]http.Header) {
	t.Helper()
	var seen []http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Clone())
		if len(seen) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func newRetryingTestClient(t *testing.T) *Client {
	t.Helper()
	client, err := NewKosliClient("", 1, false, logger.NewStandardLogger())
	require.NoError(t, err)
	return client
}

// A retry can wait longer than the token has left: a Retry-After is honoured
// for up to a minute or more. So each attempt asks the source again.
func TestARetryOfARequestWithTheSourcedTokenCarriesWhatTheSourceGivesThen(t *testing.T) {
	kosli, seen := failingOnceServer(t)
	client := newRetryingTestClient(t)
	calls := 0
	client.UseTokenSource("first-token", countingSource(&calls, "first-token", "refreshed-token"))

	_, err := client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: kosli.URL, Token: "first-token"})
	require.NoError(t, err)

	require.Len(t, *seen, 2)
	require.Equal(t, "Bearer first-token", (*seen)[0].Get("Authorization"))
	require.Equal(t, "Bearer refreshed-token", (*seen)[1].Get("Authorization"))
}

func TestARetryWhoseSourceFailsIsNotSent(t *testing.T) {
	kosli, seen := failingOnceServer(t)
	client := newRetryingTestClient(t)
	calls := 0
	client.UseTokenSource("first-token", func(context.Context) (string, error) {
		calls++
		if calls > 1 {
			return "", errors.New("your Kosli login has expired")
		}
		return "first-token", nil
	})

	_, err := client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: kosli.URL, Token: "first-token"})
	require.ErrorContains(t, err, "your Kosli login has expired")
	require.Len(t, *seen, 1)
}

func TestARetryOfARequestWithAnotherTokenDoesNotAskTheSource(t *testing.T) {
	kosli, seen := failingOnceServer(t)
	client := newRetryingTestClient(t)
	calls := 0
	client.UseTokenSource("first-token", countingSource(&calls, "refreshed-token"))

	_, err := client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: kosli.URL, Token: "given-token"})
	require.NoError(t, err)

	require.Len(t, *seen, 2)
	require.Equal(t, "Bearer given-token", (*seen)[1].Get("Authorization"))
	require.Zero(t, calls)
}
