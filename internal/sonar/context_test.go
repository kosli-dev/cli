package sonar_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/sonar"
	"github.com/stretchr/testify/require"
)

// holdsNothing is a request no lookup gets to.
const holdsNothing = -1

// holdingSonar answers as its handler does until request number hold, counted
// from 0, which it holds after cancelling the caller's context.
type holdingSonar struct {
	*httptest.Server
	requests atomic.Int32
}

func newHoldingSonar(t *testing.T, sonarQube http.Handler, hold int, midAnswer bool, cancel func()) *holdingSonar {
	t.Helper()
	s := &holdingSonar{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if int(s.requests.Add(1))-1 != hold {
			sonarQube.ServeHTTP(w, r)
			return
		}
		if midAnswer {
			_, _ = w.Write([]byte(`{"`))
			w.(http.Flusher).Flush()
			// lets the client start on the body; one that has not is cancelled all the same
			time.Sleep(50 * time.Millisecond)
		}
		cancel()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			t.Errorf("request %d (%s) was not ended by the cancellation", hold+1, r.URL.Path)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

type sonarLookup struct {
	sonarQube func() http.Handler
	config    func(t *testing.T, serverURL string) *sonar.SonarConfig
}

// sonarLookups between them make every request the package has.
var sonarLookups = map[string]sonarLookup{
	"CE task on a short-lived branch": {
		sonarQube: func() http.Handler { return (&fakeSonarCloudCETask{currentTaskID: shortTaskID}).handler() },
		config: func(t *testing.T, serverURL string) *sonar.SonarConfig {
			return newCETaskConfig(t, serverURL, false)
		},
	},
	"revision on a short-lived branch": {
		sonarQube: func() http.Handler { return (&fakeSonarCloudBranches{}).handler() },
		config: func(t *testing.T, serverURL string) *sonar.SonarConfig {
			return sonar.NewSonarConfig("tok", t.TempDir(), "", revProjectKey, serverURL, shortLatestCommit, "", shortBranch, 5)
		},
	},
	"pull request": {
		sonarQube: func() http.Handler { return (&fakeSonarProject{}).handler() },
		config: func(t *testing.T, serverURL string) *sonar.SonarConfig {
			return sonar.NewSonarConfig("tok", t.TempDir(), "", revProjectKey, serverURL, "", revPullRequest, "", 5)
		},
	},
}

func TestGetSonarResults_CancelledDuringAnyRequest_EndsThere(t *testing.T) {
	for name, lookup := range sonarLookups {
		t.Run(name, func(t *testing.T) {
			whole := newHoldingSonar(t, lookup.sonarQube(), holdsNothing, false, func() {})
			_, err := lookup.config(t, whole.URL).GetSonarResults(context.Background(), discardLogger())
			require.NoError(t, err)
			total := int(whole.requests.Load())
			require.Positive(t, total)

			for hold := range total {
				for moment, midAnswer := range map[string]bool{"before the answer": false, "partway through the answer": true} {
					t.Run(fmt.Sprintf("request %d of %d, %s", hold+1, total, moment), func(t *testing.T) {
						t.Parallel()
						ctx, cancel := context.WithCancel(context.Background())
						defer cancel()
						server := newHoldingSonar(t, lookup.sonarQube(), hold, midAnswer, cancel)

						results, err := lookup.config(t, server.URL).GetSonarResults(ctx, discardLogger())

						require.Equal(t, context.Canceled, err)
						require.Nil(t, results)
						require.EqualValues(t, hold+1, server.requests.Load())
					})
				}
			}
		})
	}
}

func TestGetSonarResults_CancelledContext_SendsNothing(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for name, lookup := range sonarLookups {
		t.Run(name, func(t *testing.T) {
			server := newHoldingSonar(t, lookup.sonarQube(), holdsNothing, false, func() {})

			_, err := lookup.config(t, server.URL).GetSonarResults(cancelled, discardLogger())

			require.Equal(t, context.Canceled, err)
			require.Zero(t, server.requests.Load())
		})
	}
}
