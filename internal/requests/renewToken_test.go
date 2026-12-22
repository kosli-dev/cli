package requests

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// acceptingOnly is a server that answers 401 to any bearer token but
// accepted, and records the Authorization header and the body of each request.
type acceptingOnly struct {
	*httptest.Server
	mu         sync.Mutex
	authorized []string
	bodies     []string
}

func newAcceptingOnly(t *testing.T, accepted string) *acceptingOnly {
	t.Helper()
	s := &acceptingOnly{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.authorized = append(s.authorized, r.Header.Get("Authorization"))
		s.bodies = append(s.bodies, string(body))
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+accepted {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Invalid token"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(s.Close)
	return s
}

func givingOnly(token string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return token, nil }
}

func TestARejectedSourcedTokenIsRenewedAndTheRequestSentAgain(t *testing.T) {
	server := newAcceptingOnly(t, "renewed-token")
	client := newTestClient(t)
	client.UseTokenSource("first-token", givingOnly("sent-token"))
	var rejected []string
	client.RenewSourcedToken(func(_ context.Context, token string) (string, error) {
		rejected = append(rejected, token)
		return "renewed-token", nil
	})

	resp, err := client.Do(&RequestParams{Context: context.Background(), Method: http.MethodPut, URL: server.URL, Token: "first-token", Payload: map[string]string{"name": "x"}})
	require.NoError(t, err)
	require.Equal(t, `{"ok":true}`, resp.Body)
	require.Equal(t, []string{"sent-token"}, rejected, "the token renewed is the one Kosli saw")
	require.Equal(t, []string{"Bearer sent-token", "Bearer renewed-token"}, server.authorized)
	require.Equal(t, server.bodies[0], server.bodies[1], "the same request is sent again")
}

func TestARenewedTokenThatIsAlsoRejectedIsNotRenewedAgain(t *testing.T) {
	server := newAcceptingOnly(t, "a-token-never-given")
	client := newTestClient(t)
	client.UseTokenSource("first-token", givingOnly("first-token"))
	calls := 0
	client.RenewSourcedToken(func(context.Context, string) (string, error) {
		calls++
		return "renewed-token", nil
	})

	_, err := client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: server.URL, Token: "first-token"})
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	require.Equal(t, http.StatusUnauthorized, apiErr.StatusCode)
	require.Equal(t, 1, calls)
	require.Len(t, server.authorized, 2)
}

func TestARenewalThatFailsIsTheError(t *testing.T) {
	server := newAcceptingOnly(t, "a-token-never-given")
	client := newTestClient(t)
	client.UseTokenSource("first-token", givingOnly("first-token"))
	failed := errors.New("your Kosli login has expired")
	client.RenewSourcedToken(func(context.Context, string) (string, error) { return "", failed })

	_, err := client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: server.URL, Token: "first-token"})
	require.ErrorIs(t, err, failed)
	require.Len(t, server.authorized, 1)
}

func TestARejectedTokenThatIsNotSourcedIsNeverRenewed(t *testing.T) {
	server := newAcceptingOnly(t, "a-token-never-given")
	client := newTestClient(t)
	client.UseTokenSource("first-token", givingOnly("first-token"))
	client.RenewSourcedToken(func(context.Context, string) (string, error) {
		t.Fatal("a token not from the source, which may not even be Kosli's, is never renewed")
		return "", nil
	})

	_, err := client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: server.URL, Token: "a-token-for-another-service"})
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	require.Equal(t, "Invalid token", apiErr.Message)
	require.Len(t, server.authorized, 1)
}

func TestARejectedSourcedTokenWithNoRenewalStands(t *testing.T) {
	server := newAcceptingOnly(t, "a-token-never-given")
	client := newTestClient(t)
	client.UseTokenSource("first-token", givingOnly("first-token"))

	_, err := client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: server.URL, Token: "first-token"})
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	require.Len(t, server.authorized, 1)
}

func TestTheTokenRenewedIsTheOneTheLastAttemptWasSentWith(t *testing.T) {
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.Header().Set("Content-Type", "application/json")
		switch {
		case attempts == 1:
			w.WriteHeader(http.StatusServiceUnavailable)
		case r.Header.Get("Authorization") == "Bearer renewed-token":
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Invalid token"}`))
		}
	}))
	t.Cleanup(server.Close)
	client := newRetryingTestClient(t)
	calls := 0
	client.UseTokenSource("first-token", countingSource(&calls, "first-token", "refreshed-token"))
	var rejected []string
	client.RenewSourcedToken(func(_ context.Context, token string) (string, error) {
		rejected = append(rejected, token)
		return "renewed-token", nil
	})

	_, err := client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: server.URL, Token: "first-token"})
	require.NoError(t, err)
	require.Equal(t, []string{"refreshed-token"}, rejected, "a retry carried the source's newer token, and that is the one Kosli rejected")
}
