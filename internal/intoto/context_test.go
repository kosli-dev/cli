package intoto

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

func TestGitHubRepositoryAskedWithACancelledContextListsNothing(t *testing.T) {
	fake := newFakeGitHub(t, []stored{inline("github-provenance.sigstore.json")})
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := fake.repository().Attestations(cancelled, KindProvenance, artifactDigest)

	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, fake.listQuery)
}

// cancelAfterAnswers cancels the caller's context once the last of a number
// of answers is in hand, body and all, so the cancellation cannot race the
// reading of that answer.
type cancelAfterAnswers struct {
	cancel  context.CancelFunc
	answers int
}

func (c *cancelAfterAnswers) RoundTrip(req *http.Request) (*http.Response, error) {
	response, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil {
		return nil, err
	}
	response.Body = io.NopCloser(bytes.NewReader(body))
	if c.answers--; c.answers == 0 {
		c.cancel()
	}
	return response, nil
}

// A bundle that cannot be downloaded is otherwise returned as an unreadable
// attestation, which a source that skips failures passes over.
func TestGitHubRepositoryCancelledAfterTheListingReturnsAnError(t *testing.T) {
	fake := newFakeGitHub(t, []stored{blob("github-provenance.sigstore.json")})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// One listing for each predicate type of the kind, then the download.
	listings := len(KindProvenance.predicateTypes())
	afterListing := &cancelAfterAnswers{cancel: cancel, answers: listings}
	// The oauth2 client the GitHub client is built on takes its connection
	// from the context.
	ctx = context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Transport: afterListing})

	attestations, err := fake.repository().Attestations(ctx, KindProvenance, artifactDigest)

	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, attestations)
	require.Len(t, fake.listQuery, listings)
	require.Empty(t, fake.blobAuth)
}

type contextKey struct{}

// askedSource records the context it is asked with.
type askedSource struct {
	BundleFile
	asked *context.Context
}

func (s askedSource) Attestations(ctx context.Context, kind PredicateKind, digest string) ([]*Attestation, error) {
	*s.asked = ctx
	return s.BundleFile.Attestations(ctx, kind, digest)
}

func TestFindAsksTheSourceWithTheContextItIsGiven(t *testing.T) {
	var asked context.Context
	source := askedSource{BundleFile: BundleFile{Path: "testdata/github-provenance.sigstore.json"}, asked: &asked}
	ctx := context.WithValue(context.Background(), contextKey{}, "the caller's")

	_, err := Find(ctx, source, KindProvenance, artifactDigest, NewVerifier(pinnedSigner, fixtureTrust(t)))

	require.NoError(t, err)
	require.Equal(t, "the caller's", asked.Value(contextKey{}))
}
