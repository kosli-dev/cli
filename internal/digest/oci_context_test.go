package digest

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// endsOnCancel is an answer that ends cleanly, though cut short, when the lookup
// is cancelled.
type endsOnCancel struct{ cancel func() }

func (e endsOnCancel) Read([]byte) (int, error) {
	e.cancel()
	return 0, io.EOF
}

func TestManifestDigestRefusesAManifestThatEndedWithTheCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cutShort := io.MultiReader(strings.NewReader("{"), endsOnCancel{cancel})

	fingerprint, err := manifestDigest(ctx, cutShort)

	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, fingerprint)
}

func TestOciSha256CancelledDuringAnyRequestEndsThere(t *testing.T) {
	// The HEAD names no digest, so that the lookup goes on to read the manifest.
	requests := []string{"GET /v2/", "HEAD /v2/repo/manifests/tag", "GET /v2/repo/manifests/tag"}

	for i, held := range requests {
		for moment, midAnswer := range map[string]bool{"before the answer": false, "partway through the answer": true} {
			if midAnswer && held != "GET /v2/repo/manifests/tag" {
				continue
			}
			t.Run(held+", "+moment, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				sent := make(chan string, 10)
				srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					request := r.Method + " " + r.URL.Path
					sent <- request
					if request != held {
						return
					}
					if midAnswer {
						_, _ = io.WriteString(w, "{")
						w.(http.Flusher).Flush()
						// lets the client start on the body; one that has not is cancelled all the same
						time.Sleep(50 * time.Millisecond)
					}
					cancel()
					select {
					case <-r.Context().Done():
					case <-time.After(time.Second):
						t.Error("the request was not ended by the cancellation")
					}
				}))
				t.Cleanup(srv.Close)
				trustFakeRegistry(t, srv)

				_, err := OciSha256Anonymous(ctx, registryHost(t, srv)+"/repo:tag")

				require.ErrorIs(t, err, context.Canceled)
				require.Len(t, sent, i+1)
			})
		}
	}
}
