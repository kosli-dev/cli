package github

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/requests"
	"github.com/stretchr/testify/require"
)

// redirectingServer answers every request with a redirect to another server,
// and counts the requests that reach that one.
func redirectingServer(t *testing.T, status int) (string, *atomic.Int32) {
	t.Helper()
	var reached atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Add(1)
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(elsewhere.Close)
	server := httptest.NewServer(http.RedirectHandler(elsewhere.URL, status))
	t.Cleanup(server.Close)
	return server.URL, &reached
}

func TestGithubClientsDoNotFollowARedirectToAnotherHost(t *testing.T) {
	for name, call := range map[string]func(url string) error{
		"REST": func(url string) error {
			finder := CommitFinder{Token: "fake-token", BaseURL: url + "/"}
			_, err := finder.CommitBySHA(context.Background(), "acme/widget", lookedUpSHA)
			return err
		},
		"GraphQL": func(url string) error {
			config := newRestConfig(url)
			config.Sleep = func(time.Duration) { t.Error("waited to retry a redirect that is always refused") }
			_, err := config.PREvidenceByPRNumber(context.Background(), 7)
			return err
		},
	} {
		for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect} {
			t.Run(name+" "+http.StatusText(status), func(t *testing.T) {
				url, reached := redirectingServer(t, status)

				err := call(url)

				require.Zero(t, reached.Load())
				var refused *requests.CrossOriginRedirectError
				require.ErrorAs(t, err, &refused)
			})
		}
	}
}
