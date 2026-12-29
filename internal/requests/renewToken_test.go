package requests

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func TestATokenRefusedOnAnotherOriginAfterARedirectIsNotRenewed(t *testing.T) {
	elsewhere := newAcceptingOnly(t, "a-token-never-given")
	host, _ := redirecting(t, elsewhere.URL, http.StatusFound)
	client := newTestClient(t)
	client.UseTokenSource("first-token", givingOnly("first-token"))
	client.RenewSourcedToken(func(context.Context, string) (string, error) {
		t.Fatal("the token never reached the address that refused it, so renewing it cannot help")
		return "", nil
	})

	_, err := client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: host.URL + "/api/v2/flows/acme", Token: "first-token"})

	require.EqualError(t, err, "redirect from "+host.URL+" to "+elsewhere.URL+" was followed without your credentials, as it is another address, and was refused with HTTP 401 Unauthorized")
	require.Equal(t, []string{""}, elsewhere.authorized)
}

func TestATokenRefusedOnItsOwnOriginAfterARedirectAwayAndBackIsNotRenewed(t *testing.T) {
	server := newAcceptingOnly(t, "a-token-never-given")
	var hostURL string
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, hostURL+"/landed", http.StatusFound)
	}))
	t.Cleanup(elsewhere.Close)
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, elsewhere.URL+"/away", http.StatusFound)
			return
		}
		server.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(host.Close)
	hostURL = host.URL
	client := newTestClient(t)
	client.UseTokenSource("first-token", givingOnly("first-token"))
	client.RenewSourcedToken(func(context.Context, string) (string, error) {
		t.Fatal("the token was not sent on the request refused, so renewing it cannot help")
		return "", nil
	})

	_, err := client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: host.URL + "/start", Token: "first-token"})

	var redirected *RedirectedWithoutCredentialsError
	require.ErrorAs(t, err, &redirected)
	require.EqualError(t, err, "redirect from "+host.URL+" to "+elsewhere.URL+" was followed without your credentials, as it is another address, and was refused with HTTP 401 Unauthorized")
	require.Equal(t, []string{""}, server.authorized)
}

func TestATokenDroppedOnARedirectToAnAddressWithAUserNameIsNotRenewed(t *testing.T) {
	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(refused.Close)
	withUser, err := url.Parse(refused.URL + "/away")
	require.NoError(t, err)
	withUser.User = url.UserPassword("someone", "something")
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, withUser.String(), http.StatusFound)
	}))
	t.Cleanup(host.Close)
	client := newTestClient(t)
	client.UseTokenSource("first-token", givingOnly("first-token"))
	client.RenewSourcedToken(func(context.Context, string) (string, error) {
		t.Fatal("the token was not sent on the request refused, so renewing it cannot help")
		return "", nil
	})

	_, err = client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: host.URL + "/start", Token: "first-token"})

	var redirected *RedirectedWithoutCredentialsError
	require.ErrorAs(t, err, &redirected)
	require.Equal(t, refused.URL, redirected.To)
}

func TestARedirectRefusedAfterTwoOtherAddressesNamesTheFirst(t *testing.T) {
	last := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(last.Close)
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, last.URL+"/away", http.StatusFound)
	}))
	t.Cleanup(first.Close)
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, first.URL+"/away", http.StatusFound)
	}))
	t.Cleanup(host.Close)
	client := newTestClient(t)
	client.UseTokenSource("first-token", givingOnly("first-token"))

	_, err := client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: host.URL + "/start", Token: "first-token"})

	var redirected *RedirectedWithoutCredentialsError
	require.ErrorAs(t, err, &redirected)
	require.Equal(t, first.URL, redirected.To)
}

func TestATokenRefusedAfterARedirectOnItsOwnOriginIsRenewed(t *testing.T) {
	server := newAcceptingOnly(t, "renewed-token")
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/landed", http.StatusFound)
			return
		}
		server.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(host.Close)
	client := newTestClient(t)
	client.UseTokenSource("first-token", givingOnly("first-token"))
	client.RenewSourcedToken(func(context.Context, string) (string, error) { return "renewed-token", nil })

	resp, err := client.Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: host.URL + "/start", Token: "first-token"})

	require.NoError(t, err)
	require.Equal(t, `{"ok":true}`, resp.Body)
	require.Equal(t, []string{"Bearer first-token", "Bearer renewed-token"}, server.authorized)
}

func TestARequestWithoutCredentialsRefusedOnAnotherOriginKeepsTheAnswer(t *testing.T) {
	elsewhere := newAcceptingOnly(t, "a-token-never-given")
	host, _ := redirecting(t, elsewhere.URL, http.StatusFound)

	_, err := newTestClient(t).Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: host.URL + "/api/v2/flows/acme"})

	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	require.Equal(t, "Invalid token", apiErr.Message)
}

func TestARequestWithoutCredentialsRedirectedToAnAddressWithAUserNameKeepsTheAnswer(t *testing.T) {
	elsewhere := newAcceptingOnly(t, "a-token-never-given")
	withUser, err := url.Parse(elsewhere.URL + "/api/v2/flows/acme")
	require.NoError(t, err)
	withUser.User = url.UserPassword("someone", "something")
	host, _ := redirecting(t, withUser.String(), http.StatusFound)

	_, err = newTestClient(t).Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: host.URL + "/api/v2/flows/acme"})

	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	require.Equal(t, "Invalid token", apiErr.Message)
}

func TestAnAnswerOtherThan401OnAnotherOriginAfterARedirectIsKept(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"Request has expired"}`))
	}))
	t.Cleanup(elsewhere.Close)
	host, _ := redirecting(t, elsewhere.URL, http.StatusFound)

	_, err := newTestClient(t).Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: host.URL + "/download", Token: "first-token"})

	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	require.Equal(t, "Request has expired", apiErr.Message)
}
