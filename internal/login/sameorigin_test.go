package login

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kosli-dev/cli/internal/logger"
	"github.com/kosli-dev/cli/internal/requests"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

// elsewhere is a server at another address that keeps what it is sent, and
// answers as a token endpoint would.
type elsewhere struct {
	*httptest.Server
	mu   sync.Mutex
	sent []string
}

func newElsewhere(t *testing.T) *elsewhere {
	t.Helper()
	other := &elsewhere{}
	other.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		other.mu.Lock()
		other.sent = append(other.sent, r.Method+" "+r.URL.Path+" "+string(body))
		other.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"not-kosli's","token_type":"Bearer","refresh_token":"not-kosli's","expires_in":600}`))
	}))
	t.Cleanup(other.Close)
	return other
}

func (e *elsewhere) wasSent() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.sent...)
}

// hostSending is a Kosli server that sends a request for one of paths on to
// target, keeping its method, and answers any other as a server with a login does.
func hostSending(t *testing.T, target string, paths ...string) *httptest.Server {
	t.Helper()
	var host *httptest.Server
	host = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, path := range paths {
			if r.URL.Path == path {
				http.Redirect(w, r, target+r.URL.Path, http.StatusTemporaryRedirect)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case metadataPath:
			_, _ = w.Write([]byte(`{
				"device_authorization_endpoint": "` + host.URL + `/oauth/device_authorization",
				"authorization_endpoint": "` + host.URL + `/settings/authorize",
				"code_challenge_methods_supported": ["S256"]}`))
		case "/landed":
			_, _ = w.Write([]byte(`{"access_token":"kosli's","token_type":"Bearer","refresh_token":"kosli's","expires_in":600}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(host.Close)
	return host
}

func kosliClient(t *testing.T) *http.Client {
	t.Helper()
	client, err := requests.NewKosliClient("", 3, false, logger.NewStandardLogger())
	require.NoError(t, err)
	return client.HttpClient
}

// What a login is given is a secret only the host it was given by may see, so
// a host that points elsewhere is not followed there, whichever request it is.
func TestNoLoginRequestIsFollowedToAnotherAddress(t *testing.T) {
	ctx := context.Background()
	for _, request := range []struct {
		name string
		path string
		make func(f *Flow) error
	}{
		{"the request for a one-time code", "/oauth/device_authorization", func(f *Flow) error {
			_, err := f.Start(ctx)
			return err
		}},
		{"the poll for a confirmed code", "/oauth/token", func(f *Flow) error {
			_, err := f.Wait(ctx, &Code{device: &oauth2.DeviceAuthResponse{DeviceCode: "device-code", Interval: 1}})
			return err
		}},
		{"the swap of a code from the browser", "/oauth/token", func(f *Flow) error {
			_, err := f.swap(ctx, &Redirect{config: f.config, verifier: "verifier"}, "code")
			return err
		}},
		{"the refresh", "/oauth/token", func(f *Flow) error {
			_, err := f.Refresh(ctx, &Login{RefreshToken: "refresh-token"})
			return err
		}},
		{"the revocation", "/oauth/revoke", func(f *Flow) error {
			return f.Revoke(ctx, &Login{RefreshToken: "refresh-token"})
		}},
	} {
		for clientName, client := range map[string]func(*testing.T) *http.Client{
			"the CLI's client": kosliClient,
			"a plain client":   func(*testing.T) *http.Client { return &http.Client{} },
		} {
			t.Run(request.name+" with "+clientName, func(t *testing.T) {
				other := newElsewhere(t)
				host := hostSending(t, other.URL, request.path)

				err := request.make(NewFlow(host.URL, client(t)))

				var sent *SentElsewhereError
				require.ErrorAs(t, err, &sent)
				require.Equal(t, host.URL, sent.Host)
				require.Equal(t, other.URL, sent.Elsewhere)
				require.Empty(t, other.wasSent(), "nothing is sent to the other address")
			})
		}
	}
}

// A server with no login, behind a sign-in at another address, sends every
// path there. Its metadata carries no secret, so that is a server that does
// not offer the login, and not one that tried to pass a login on.
func TestMetadataSentToAnotherAddressIsAServerWithNoLogin(t *testing.T) {
	for clientName, client := range map[string]func(*testing.T) *http.Client{
		"the CLI's client": kosliClient,
		"a plain client":   func(*testing.T) *http.Client { return &http.Client{} },
	} {
		t.Run(clientName, func(t *testing.T) {
			other := newElsewhere(t)
			host := hostSending(t, other.URL, metadataPath)

			_, err := NewFlow(host.URL, client(t)).Start(context.Background())

			var notOffered *NotOfferedError
			require.ErrorAs(t, err, &notOffered)
			require.Equal(t, host.URL, notOffered.Host)
			require.Empty(t, notOffered.Elsewhere)
			require.Empty(t, other.wasSent(), "the metadata is not asked for at the other address")
		})
	}
}

// A client with no transport of its own uses the default one.
func TestAClientWithNoTransportIsHeldToItsOrigin(t *testing.T) {
	other := newElsewhere(t)
	host := hostSending(t, other.URL, "/oauth/token")

	response, err := heldToOrigin(&http.Client{}).Post(host.URL+"/oauth/token", "text/plain", strings.NewReader("secret"))
	if response != nil {
		_ = response.Body.Close()
	}

	var refused *requests.CrossOriginRedirectError
	require.ErrorAs(t, err, &refused)
	require.Empty(t, other.wasSent())
}

func TestSentElsewhereErrorNamesBothAddresses(t *testing.T) {
	err := &SentElsewhereError{Host: "https://app.kosli.com", Elsewhere: "https://elsewhere.example"}

	require.Equal(t, "https://app.kosli.com sent the login on to https://elsewhere.example, "+
		"which is another address, so it was not followed and nothing was sent there", err.Error())
}

// A server without a login sends its endpoints on to its own sign-in page,
// which is how it is told apart from one that has a login.
func TestALoginRequestIsFollowedOnTheHostItself(t *testing.T) {
	for clientName, client := range map[string]func(*testing.T) *http.Client{
		"the CLI's client": kosliClient,
		"a plain client":   func(*testing.T) *http.Client { return &http.Client{} },
	} {
		t.Run(clientName, func(t *testing.T) {
			var host *httptest.Server
			var landed []string
			host = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth/token" {
					http.Redirect(w, r, host.URL+"/landed", http.StatusTemporaryRedirect)
					return
				}
				body, _ := io.ReadAll(r.Body)
				landed = append(landed, r.URL.Path+" "+string(body))
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"access_token":"kosli's","token_type":"Bearer","refresh_token":"next","expires_in":600}`))
			}))
			t.Cleanup(host.Close)

			login, err := NewFlow(host.URL, client(t)).Refresh(context.Background(), &Login{RefreshToken: "refresh-token"})

			require.NoError(t, err)
			require.Equal(t, "kosli's", login.AccessToken)
			require.Len(t, landed, 1)
			require.True(t, strings.HasPrefix(landed[0], "/landed "), landed[0])
		})
	}
}
