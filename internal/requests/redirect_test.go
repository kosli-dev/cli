package requests

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/require"
)

func TestOriginIsTheSchemeHostAndPortInOneForm(t *testing.T) {
	for address, want := range map[string]string{
		"https://app.kosli.com":           "https://app.kosli.com:443",
		"HTTPS://App.Kosli.com:443/oauth": "https://app.kosli.com:443",
		"http://localhost":                "http://localhost:80",
		"http://127.0.0.1:8001/x?y=z":     "http://127.0.0.1:8001",
		"https://App.Kosl\u0130.com":      "https://app.kosl\u0130.com:443",
	} {
		parsed, err := url.Parse(address)
		require.NoError(t, err)
		require.Equal(t, want, Origin(parsed), address)
	}
}

func TestCheckSameOriginRedirect(t *testing.T) {
	for _, tt := range []struct {
		name, from, to string
		refused        bool
	}{
		{name: "another path of the same origin", from: "https://app.kosli.com/oauth/token", to: "https://app.kosli.com/login"},
		{name: "the same origin with its port written out", from: "https://app.kosli.com/a", to: "https://APP.kosli.com:443/b"},
		{name: "another host", from: "https://app.kosli.com/a", to: "https://elsewhere.example/a", refused: true},
		{name: "a subdomain", from: "https://app.kosli.com/a", to: "https://eu.app.kosli.com/a", refused: true},
		{name: "another port", from: "https://app.kosli.com/a", to: "https://app.kosli.com:8443/a", refused: true},
		{name: "plain http on the same host", from: "https://app.kosli.com/a", to: "http://app.kosli.com/a", refused: true},
		{name: "a host with a look-alike capital letter", from: "https://app.kosli.com/a", to: "https://app.kosl\u0130.com/a", refused: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			first, err := http.NewRequest(http.MethodPost, tt.from, nil)
			require.NoError(t, err)
			next, err := http.NewRequest(http.MethodPost, tt.to, nil)
			require.NoError(t, err)

			err = CheckSameOriginRedirect(next, []*http.Request{first})

			if !tt.refused {
				require.NoError(t, err)
				return
			}
			var elsewhere *CrossOriginRedirectError
			require.ErrorAs(t, err, &elsewhere)
			require.Equal(t, "https://app.kosli.com", elsewhere.From)
			require.Equal(t, next.URL.Scheme+"://"+next.URL.Host, elsewhere.To)
		})
	}
}

// The origin a redirect is held to is the one first asked, so a chain cannot
// leave it one allowed step at a time.
func TestCheckSameOriginRedirectHoldsToTheFirstRequest(t *testing.T) {
	first, _ := http.NewRequest(http.MethodPost, "https://app.kosli.com/a", nil)
	second, _ := http.NewRequest(http.MethodPost, "https://app.kosli.com/b", nil)
	third, _ := http.NewRequest(http.MethodPost, "https://elsewhere.example/c", nil)

	err := CheckSameOriginRedirect(third, []*http.Request{first, second})

	var elsewhere *CrossOriginRedirectError
	require.ErrorAs(t, err, &elsewhere)
}

func TestCheckSameOriginRedirectStopsALoop(t *testing.T) {
	first, _ := http.NewRequest(http.MethodGet, "https://app.kosli.com/a", nil)
	via := make([]*http.Request, 10)
	for i := range via {
		via[i] = first
	}

	err := CheckSameOriginRedirect(first, via)

	require.EqualError(t, err, "stopped after 10 redirects")
}

// redirecting is a server that sends every request on to target with status,
// and counts the requests it was sent.
func redirecting(t *testing.T, target string, status int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	asked := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		http.Redirect(w, r, target+r.URL.Path, status)
	}))
	t.Cleanup(server.Close)
	return server, asked
}

// recording is a server that keeps the body of every request it was sent.
func recording(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirected" {
			http.Redirect(w, r, "/landed", http.StatusTemporaryRedirect)
			return
		}
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, r.Method+" "+r.URL.Path+" "+string(body))
	}))
	t.Cleanup(server.Close)
	return server, &bodies
}

func postSecret(t *testing.T, ctx context.Context, address string, retries int) (*http.Response, error) {
	t.Helper()
	client, err := NewKosliClient("", retries, false, logger.NewStandardLogger())
	require.NoError(t, err)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader("refresh_token=SECRET"))
	require.NoError(t, err)
	return client.HttpClient.Do(request)
}

func TestARequestHeldToItsOriginStopsAtARedirectElsewhere(t *testing.T) {
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			elsewhere, sent := recording(t)
			host, asked := redirecting(t, elsewhere.URL, status)

			_, err := postSecret(t, SameOriginRedirects(context.Background()), host.URL+"/oauth/token", 3)

			var refused *CrossOriginRedirectError
			require.ErrorAs(t, err, &refused)
			require.Equal(t, elsewhere.URL, refused.To)
			require.Empty(t, *sent, "nothing is sent to the other origin")
			require.EqualValues(t, 1, asked.Load(), "a refused redirect is not asked for again")
		})
	}
}

func TestARequestHeldToItsOriginFollowsARedirectOnIt(t *testing.T) {
	host, sent := recording(t)

	response, err := postSecret(t, SameOriginRedirects(context.Background()), host.URL+"/redirected", 0)

	require.NoError(t, err)
	_ = response.Body.Close()
	require.Equal(t, []string{"POST /landed refresh_token=SECRET"}, *sent)
}

func TestAnyOtherRequestFollowsARedirectElsewhere(t *testing.T) {
	elsewhere, sent := recording(t)
	host, _ := redirecting(t, elsewhere.URL, http.StatusTemporaryRedirect)

	response, err := postSecret(t, context.Background(), host.URL+"/artifact", 0)

	require.NoError(t, err)
	_ = response.Body.Close()
	require.Equal(t, []string{"POST /artifact refresh_token=SECRET"}, *sent)
}

func TestCheckCredentialRedirect(t *testing.T) {
	for _, tt := range []struct {
		name, from, to string
		refused        bool
	}{
		{name: "another path of the same origin", from: "https://jira.example/a", to: "https://jira.example/b"},
		{name: "https on the same host", from: "http://jira.example/a", to: "https://jira.example/a"},
		{name: "another host", from: "https://jira.example/a", to: "https://elsewhere.example/a", refused: true},
		{name: "https on another host", from: "http://jira.example/a", to: "https://elsewhere.example/a", refused: true},
		{name: "a host that only looks the same", from: "https://jira.example/a", to: "https://jİra.example/a", refused: true},
		{name: "https on a host that only looks the same", from: "http://jira.example/a", to: "https://jİra.example/a", refused: true},
		{name: "a subdomain", from: "https://jira.example/a", to: "https://sso.jira.example/a", refused: true},
		{name: "another port", from: "https://jira.example/a", to: "https://jira.example:8443/a", refused: true},
		{name: "https on another port", from: "http://jira.example/a", to: "https://jira.example:8443/a", refused: true},
		{name: "https from a port of its own", from: "http://jira.example:8080/a", to: "https://jira.example/a", refused: true},
		{name: "plain http on the same host", from: "https://jira.example/a", to: "http://jira.example/a", refused: true},
		{name: "plain http on another host", from: "https://jira.example/a", to: "http://elsewhere.example/a", refused: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			first, err := http.NewRequest(http.MethodGet, tt.from, nil)
			require.NoError(t, err)
			next, err := http.NewRequest(http.MethodGet, tt.to, nil)
			require.NoError(t, err)

			err = CheckCredentialRedirect(next, []*http.Request{first})

			if !tt.refused {
				require.NoError(t, err)
				return
			}
			var elsewhere *CrossOriginRedirectError
			require.ErrorAs(t, err, &elsewhere)
			hint := "If " + elsewhere.To + " is the right address, set the base URL to it"
			if first.URL.Scheme == "https" && next.URL.Scheme == "http" {
				require.NotContains(t, err.Error(), hint)
			} else {
				require.ErrorContains(t, err, hint)
			}
		})
	}
}

func TestCheckCredentialRedirectStopsAfterTenRedirects(t *testing.T) {
	for _, to := range []string{"http://jira.example/a", "https://jira.example/a"} {
		first, err := http.NewRequest(http.MethodGet, "http://jira.example/a", nil)
		require.NoError(t, err)
		next, err := http.NewRequest(http.MethodGet, to, nil)
		require.NoError(t, err)
		via := make([]*http.Request, maxRedirects)
		for i := range via {
			via[i] = first
		}

		require.ErrorContains(t, CheckCredentialRedirect(next, via), "stopped after 10 redirects")
	}
}
