package github

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

func TestGitHubCallsWithACancelledContextSendNothing(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	config := newRestConfig(server.URL)
	finder := CommitFinder{Token: "fake-token", BaseURL: server.URL + "/"}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	for name, call := range map[string]func() error{
		"pull requests for a commit": func() error { _, err := config.PullRequestsForCommit(cancelled, "abc123"); return err },
		"pull request approvers":     func() error { _, err := config.GetPullRequestApprovers(cancelled, 7); return err },
		"evidence from REST":         func() error { _, err := config.PREvidenceForCommitV1(cancelled, "abc123"); return err },
		"evidence by number":         func() error { _, err := config.PREvidenceByPRNumber(cancelled, 7); return err },
		"commit by SHA":              func() error { _, err := finder.CommitBySHA(cancelled, "acme/widget", lookedUpSHA); return err },
	} {
		t.Run(name, func(t *testing.T) {
			requests.Store(0)
			err := call()
			require.ErrorIs(t, err, context.Canceled)
			require.Zero(t, requests.Load())
		})
	}
}

// cancellingGitHub stands in for GitHub's connection. It cancels the caller's
// context once a GraphQL answer is in hand, so the cancellation cannot race
// the reading of that answer, and like a real connection it sends nothing for
// a context that is already cancelled.
type cancellingGitHub struct {
	cancel        context.CancelFunc
	status        int
	answer        string
	graphQL, rest int
}

func (g *cancellingGitHub) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	status, answer := http.StatusOK, `[{"number":7}]`
	if strings.HasSuffix(req.URL.Path, "/graphql") {
		g.graphQL++
		g.cancel()
		status, answer = g.status, g.answer
	} else {
		g.rest++
	}
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Body:       io.NopCloser(strings.NewReader(answer)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Request:    req,
	}, nil
}

// through returns a context whose GitHub clients connect through github: the
// oauth2 client they are built on takes its connection from the context.
func (g *cancellingGitHub) through(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	g.cancel = cancel
	return context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Transport: g})
}

func TestHybridLookupCancelledAfterItsFirstAnswerDoesNotFallBack(t *testing.T) {
	github := &cancellingGitHub{
		status: http.StatusOK,
		answer: `{"data":{"repository":{"object":{"associatedPullRequests":{"nodes":[]}}}}}`,
	}

	_, err := newRestConfig("http://github.invalid").PREvidenceForCommitHybrid(github.through(t), "abc123")

	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, github.graphQL)
	require.Zero(t, github.rest)
}

// Sleep is left unset, so the wait is the real one: without the caller's
// context it would last ten seconds and be followed by another attempt.
func TestLookupByNumberCancelledDuringARetryWaitDoesNotTryAgain(t *testing.T) {
	github := &cancellingGitHub{status: http.StatusInternalServerError}

	start := time.Now()
	_, err := newRestConfig("http://github.invalid").PREvidenceByPRNumber(github.through(t), 7)

	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, github.graphQL)
	require.Less(t, time.Since(start), 5*time.Second)
}
