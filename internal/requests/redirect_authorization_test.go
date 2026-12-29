package requests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCheckMarkedRedirectKeepsTheAuthorizationHeaderOnlyOnTheFirstOrigin(t *testing.T) {
	for _, tt := range []struct {
		name    string
		via     []string
		to      string
		marked  bool
		want    string
		refused string
	}{
		{name: "another path of the same origin", via: []string{"https://app.kosli.com/a"}, to: "https://app.kosli.com/b", want: "Bearer SECRET"},
		{name: "the same origin with its port written out", via: []string{"https://app.kosli.com/a"}, to: "https://app.kosli.com:443/b", want: "Bearer SECRET"},
		{name: "the same host in another case", via: []string{"https://app.kosli.com/a"}, to: "https://APP.Kosli.com/b", want: "Bearer SECRET"},
		{name: "an IPv6 host with its port written out", via: []string{"https://[::1]/a"}, to: "https://[::1]:443/b", want: "Bearer SECRET"},
		{name: "an IPv6 host on another port", via: []string{"https://[::1]/a"}, to: "https://[::1]:8443/b"},
		{name: "another port", via: []string{"https://app.kosli.com/a"}, to: "https://app.kosli.com:8443/b"},
		{name: "a subdomain", via: []string{"https://app.kosli.com/a"}, to: "https://eu.app.kosli.com/b"},
		{name: "another host", via: []string{"https://app.kosli.com/a"}, to: "https://bucket.example/b"},
		{name: "a host with a look-alike capital letter", via: []string{"https://app.kosli.com/a"}, to: "https://app.kosl\u0130.com/b"},
		{name: "another host written after a user name", via: []string{"https://app.kosli.com/a"}, to: "https://app.kosli.com@bucket.example/b"},
		{name: "back to the first origin after another", via: []string{"https://app.kosli.com/a", "https://bucket.example/b"}, to: "https://app.kosli.com/c"},
		{name: "plain http on this machine onto https", via: []string{"http://localhost:8001/a"}, to: "https://localhost/b"},
		{name: "plain http on the same host", via: []string{"https://app.kosli.com/a"}, to: "http://app.kosli.com/b", refused: "http://app.kosli.com"},
		{name: "plain http written after a user name", via: []string{"https://app.kosli.com/a"}, to: "http://app.kosli.com@bucket.example/b", refused: "http://bucket.example"},
		{name: "plain http after another host", via: []string{"https://app.kosli.com/a", "https://bucket.example/b"}, to: "http://bucket.example/c", refused: "http://bucket.example"},
		{name: "a marked request on its origin", via: []string{"https://app.kosli.com/a"}, to: "https://app.kosli.com/b", marked: true, want: "Bearer SECRET"},
		{name: "a marked request to a host with a look-alike capital letter", via: []string{"https://app.kosli.com/a"}, to: "https://app.kosl\u0130.com/b", marked: true, refused: "https://app.kosl\u0130.com"},
		{name: "a marked request to another port", via: []string{"https://app.kosli.com/a"}, to: "https://app.kosli.com:8443/b", marked: true, refused: "https://app.kosli.com:8443"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			if tt.marked {
				ctx = SameOriginRedirects(ctx)
			}
			var via []*http.Request
			for _, address := range tt.via {
				hop, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
				require.NoError(t, err)
				via = append(via, hop)
			}
			next, err := http.NewRequestWithContext(ctx, http.MethodGet, tt.to, nil)
			require.NoError(t, err)
			next.Header.Set("Authorization", "Bearer SECRET")

			err = checkMarkedRedirect(next, via)

			if tt.refused != "" {
				var elsewhere *CrossOriginRedirectError
				require.ErrorAs(t, err, &elsewhere)
				require.Equal(t, via[0].URL.Scheme+"://"+via[0].URL.Host, elsewhere.From)
				require.Equal(t, tt.refused, elsewhere.To)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, next.Header.Get("Authorization"))
		})
	}
}

func TestCheckMarkedRedirectStopsALoop(t *testing.T) {
	first, _ := http.NewRequest(http.MethodGet, "https://app.kosli.com/a", nil)
	via := make([]*http.Request, 10)
	for i := range via {
		via[i] = first
	}

	require.EqualError(t, checkMarkedRedirect(first, via), "stopped after 10 redirects")
}

func getWithToken(t *testing.T, address string) {
	t.Helper()
	_, err := newTestClient(t).Do(&RequestParams{Context: context.Background(), Method: http.MethodGet, URL: address, Token: "SECRET"})
	require.NoError(t, err)
}

func TestATokenIsNotSentOnARedirectToAnotherPort(t *testing.T) {
	elsewhere, seen := recordingServer(t)
	host, _ := redirecting(t, elsewhere.URL, http.StatusFound)

	getWithToken(t, host.URL+"/api/v2/flows/acme")

	require.Len(t, *seen, 1)
	require.Empty(t, (*seen)[0].Get("Authorization"))
}

func TestATokenIsNotSentAgainOnARedirectBackToItsOrigin(t *testing.T) {
	var seen []string
	var elsewhere *httptest.Server
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, elsewhere.URL+"/back", http.StatusFound)
			return
		}
		seen = append(seen, r.URL.Path+" "+r.Header.Get("Authorization"))
	}))
	t.Cleanup(host.Close)
	elsewhere, _ = redirecting(t, host.URL, http.StatusFound)

	getWithToken(t, host.URL+"/start")

	require.Equal(t, []string{"/back "}, seen)
}
