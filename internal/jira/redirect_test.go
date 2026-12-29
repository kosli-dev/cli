package jira

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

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

func TestJiraClientDoesNotFollowARedirectToAnotherHost(t *testing.T) {
	for name, config := range map[string]*JiraConfig{
		"API token":             {Username: "user", APIToken: "fake-token"},
		"personal access token": {PAT: "fake-token"},
	} {
		t.Run(name, func(t *testing.T) {
			url, reached := redirectingServer(t, http.StatusFound)
			config.BaseURL = url
			client, err := config.NewJiraClient()
			require.NoError(t, err)

			_, _, err = client.Issue.GetWithContext(context.Background(), "ABC-1", nil)

			require.Zero(t, reached.Load())
			require.ErrorContains(t, err, "redirect from "+url)
		})
	}
}
