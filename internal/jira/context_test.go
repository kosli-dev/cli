package jira

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/require"
)

func TestJiraLookupWithACancelledContextSendsNothing(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	t.Cleanup(server.Close)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	result, err := lookUpIssue(cancelled, server.URL)

	require.Equal(t, context.Canceled, err)
	require.Nil(t, result)
	require.Zero(t, requests.Load())
}

func TestJiraLookupCancelledWhileJiraAnswersReturnsTheContextError(t *testing.T) {
	for name, startAnswer := range map[string]func(w http.ResponseWriter){
		"before the answer": func(http.ResponseWriter) {},
		"halfway through the answer": func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"key":`))
			w.(http.Flusher).Flush()
			// lets the client start on the body; one that has not is cancelled all the same
			time.Sleep(50 * time.Millisecond)
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				startAnswer(w)
				cancel()
				select {
				case <-r.Context().Done():
				case <-time.After(5 * time.Second):
					t.Error("the request was not ended by the cancellation")
				}
			}))
			t.Cleanup(server.Close)

			result, err := lookUpIssue(ctx, server.URL)

			require.Equal(t, context.Canceled, err)
			require.Nil(t, result)
		})
	}
}

func lookUpIssue(ctx context.Context, baseURL string) (*JiraIssueInfo, error) {
	jc := NewJiraConfig(baseURL, "user@example.com", "token", "")
	return jc.GetJiraIssueInfo(ctx, "EX-1", "", logger.NewLogger(io.Discard, io.Discard, false))
}
