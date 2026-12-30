package gitlab

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func TestGitlabClientDoesNotFollowARedirectToAnotherHost(t *testing.T) {
	baseURL, reached := redirectingServer(t, http.StatusFound)
	// Well under the time the client takes to give up on a request it retries.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, err := newPaginationConfig(baseURL).MergeRequestsForCommit(ctx, "abc123")

	require.Zero(t, reached.Load())
	var refused *requests.CrossOriginRedirectError
	require.ErrorAs(t, err, &refused)
}

func TestGitlabRetriesOnlyWhatMayPass(t *testing.T) {
	for name, tt := range map[string]struct {
		status int
		err    error
		retry  bool
	}{
		"a refused redirect":   {status: http.StatusFound, err: &requests.CrossOriginRedirectError{}},
		"an unknown host":      {err: &net.DNSError{IsNotFound: true}},
		"http on an https URL": {err: http.ErrSchemeMismatch},
		"a DNS server error":   {err: &net.DNSError{IsTemporary: true}, retry: true},
		"a refused dial":       {err: &net.OpError{Op: "dial", Err: errors.New("connection refused")}, retry: true},
		"a rate limit":         {status: http.StatusTooManyRequests, retry: true},
		"a server error":       {status: http.StatusBadGateway, retry: true},
		"a request not found":  {status: http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			var resp *http.Response
			if tt.status != 0 {
				resp = &http.Response{StatusCode: tt.status}
			}
			err := tt.err
			if err != nil {
				err = &url.Error{Op: "Get", URL: "https://gitlab.example", Err: err}
			}

			retry, _ := checkRetry(context.Background(), resp, err)

			require.Equal(t, tt.retry, retry)
		})
	}
}
