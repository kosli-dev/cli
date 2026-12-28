package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestEvaluateCancelledDuringThePolicyFetchEndsThere(t *testing.T) {
	inputFile := filepath.Join(t.TempDir(), "input.json")
	require.NoError(t, os.WriteFile(inputFile, []byte("{}"), 0o600))

	for name, command := range map[string][]string{
		"evaluate input":             {"evaluate", "input", "--input-file", inputFile},
		"evaluate trail":             {"evaluate", "trail", "my-trail", "--flow", "my-flow"},
		"evaluate trails":            {"evaluate", "trails", "my-trail", "--flow", "my-flow"},
		"evaluate trail server-side": {"evaluate", "trail", "my-trail", "--flow", "my-flow", "--server-side"},
	} {
		for moment, midPolicy := range map[string]bool{"before the policy": false, "partway through the policy": true} {
			t.Run(name+", "+moment, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var fetches, evaluations atomic.Int32
				policies := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					fetches.Add(1)
					if midPolicy {
						_, _ = io.WriteString(w, "package policy\n")
						w.(http.Flusher).Flush()
						// lets the client start on the body; one that has not is cancelled all the same
						time.Sleep(50 * time.Millisecond)
					}
					cancel()
					select {
					case <-r.Context().Done():
					case <-time.After(2 * time.Second):
						t.Error("the fetch was not ended by the cancellation")
					}
				}))
				t.Cleanup(policies.Close)
				kosli := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodGet {
						evaluations.Add(1)
					}
					_, _ = io.WriteString(w, "{}")
				}))
				t.Cleanup(kosli.Close)

				saved := global
				t.Cleanup(func() { global = saved })
				args := append(append([]string{}, command...), "--policy", policies.URL+"/policy.rego",
					"--host", kosli.URL, "--org", "acme", "--api-token", "secret-token", "--max-api-retries", "0")
				cmd, err := newRootCmd(io.Discard, io.Discard, args)
				require.NoError(t, err)
				cmd.SetOut(io.Discard)

				err = innerMain(ctx, cmd, append([]string{"kosli"}, args...))

				require.ErrorIs(t, err, context.Canceled)
				require.ErrorContains(t, err, policies.URL+"/policy.rego")
				require.EqualValues(t, 1, fetches.Load())
				require.Zero(t, evaluations.Load())
			})
		}
	}
}

// endsOnCancel is an answer that ends cleanly, though cut short, when the fetch
// is cancelled.
type endsOnCancel struct{ cancel func() }

func (e endsOnCancel) Read([]byte) (int, error) {
	e.cancel()
	return 0, io.EOF
}

func TestAPolicyThatEndedWithTheCancellationIsRefused(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cutShort := io.MultiReader(strings.NewReader("package policy\n\nallow = true\n"), endsOnCancel{cancel})

	body, err := readRemotePolicy(ctx, "https://example.com/policy.rego", cutShort)

	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "https://example.com/policy.rego")
	require.Empty(t, body)
}
