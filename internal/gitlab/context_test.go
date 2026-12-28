package gitlab

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/types"
	"github.com/stretchr/testify/require"
)

func TestGitlabCallsWithACancelledContextSendNothing(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(server.Close)
	config := newPaginationConfig(server.URL)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	for name, call := range map[string]func() error{
		"merge requests for a commit": func() error { _, err := config.MergeRequestsForCommit(cancelled, "abc123"); return err },
		"merge request approvers":     func() error { _, err := config.GetMergeRequestApprovers(cancelled, 3, 1); return err },
		"merge request reviews":       func() error { _, _, err := config.GetMergeRequestReviews(cancelled, 3); return err },
		"merge request commits":       func() error { _, err := config.GetMergeRequestCommits(cancelled, mrWithIID(3)); return err },
		"evidence, old payload":       func() error { _, err := config.PREvidenceForCommitV1(cancelled, "abc123"); return err },
		"evidence, new payload":       func() error { _, err := config.PREvidenceForCommitV2(cancelled, "abc123"); return err },
	} {
		t.Run(name, func(t *testing.T) {
			requests.Store(0)
			err := call()
			require.ErrorIs(t, err, context.Canceled)
			require.Zero(t, requests.Load())
		})
	}
}

// holdingGitlab answers like oddRepliesServer until the request numbered
// hold, counting from 0. That one cancels the caller's context and is held
// until the caller hangs up, so only a request that carries the context ends.
type holdingGitlab struct {
	*httptest.Server
	requests atomic.Int32
}

// holdsNothing is a request number no lookup reaches.
const holdsNothing = -1

func newHoldingGitlab(t *testing.T, hold int, cancel context.CancelFunc) *holdingGitlab {
	t.Helper()
	gitlab := oddRepliesServer(t, oddBaseline()).Config.Handler
	g := &holdingGitlab{}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if int(g.requests.Add(1))-1 != hold {
			gitlab.ServeHTTP(w, r)
			return
		}
		cancel()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			t.Errorf("request %d (%s) was not ended by the cancellation", hold, r.URL.Path)
		}
		// Not a status the client tries again.
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(g.Close)
	return g
}

func TestGitlabLookupCancelledDuringAnyRequestEndsThere(t *testing.T) {
	for name, lookup := range map[string]func(context.Context, *GitlabConfig) ([]*types.PREvidence, error){
		"old payload": func(ctx context.Context, c *GitlabConfig) ([]*types.PREvidence, error) {
			return c.PREvidenceForCommitV1(ctx, oddCommit)
		},
		"new payload": func(ctx context.Context, c *GitlabConfig) ([]*types.PREvidence, error) {
			return c.PREvidenceForCommitV2(ctx, oddCommit)
		},
	} {
		t.Run(name, func(t *testing.T) {
			whole := newHoldingGitlab(t, holdsNothing, func() {})
			_, err := lookup(context.Background(), newPaginationConfig(whole.URL))
			require.NoError(t, err)
			total := int(whole.requests.Load())
			require.Positive(t, total)

			for hold := range total {
				t.Run(fmt.Sprintf("request %d of %d", hold+1, total), func(t *testing.T) {
					ctx, cancel := context.WithCancel(context.Background())
					defer cancel()
					gitlab := newHoldingGitlab(t, hold, cancel)

					_, err := lookup(ctx, newPaginationConfig(gitlab.URL))

					require.ErrorIs(t, err, context.Canceled)
					require.EqualValues(t, hold+1, gitlab.requests.Load())
				})
			}
		})
	}
}
