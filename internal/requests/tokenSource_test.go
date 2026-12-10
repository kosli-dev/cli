package requests

import (
	"context"
	"errors"
	"net/http"
	"testing"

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
		_, err := client.Do(&RequestParams{Method: http.MethodGet, URL: kosli.URL, Token: "first-token"})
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

	_, err := client.Do(&RequestParams{Method: http.MethodGet, URL: kosli.URL, Token: "given-token"})
	require.NoError(t, err)
	_, err = client.Do(&RequestParams{Method: http.MethodGet, URL: kosli.URL})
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

	_, err := client.Do(&RequestParams{Method: http.MethodGet, URL: kosli.URL, Token: "first-token"})
	require.EqualError(t, err, "the login has ended")
	require.Empty(t, *seen)
}

func TestADryRunDoesNotAskTheSource(t *testing.T) {
	client := newTestClient(t)
	calls := 0
	client.UseTokenSource("first-token", countingSource(&calls, "refreshed-token"))

	_, err := client.Do(&RequestParams{Method: http.MethodGet, URL: "https://kosli.example", Token: "first-token", DryRun: true})
	require.NoError(t, err)
	require.Zero(t, calls)
}
