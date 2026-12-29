package github

import (
	"context"
	"errors"
	"fmt"

	"github.com/kosli-dev/cli/internal/types"
)

// errInjected is returned by FakeGitHubClient when Err is set.
var errInjected = errors.New("injected error")

// FakeGitHubClient is an in-memory implementation of types.PRRetriever for
// testing. Seed PRsByCommit with the commits and PR evidence you want returned.
// Seed PRsByNumber with PR numbers and their evidence for PREvidenceByPRNumber.
// Seed PRNumbersByCommit + PRsByNumber to exercise the fallback path (no
// evidence for the commit → PR numbers → evidence by number).
// Set Err to simulate a network or API failure.
type FakeGitHubClient struct {
	// PRsByCommit maps a commit SHA to the PR evidence returned for that commit.
	PRsByCommit map[string][]*types.PREvidence
	// PRsByNumber maps a PR number to the PR evidence returned for that number.
	PRsByNumber map[int]*types.PREvidence
	// PRNumbersByCommit maps a commit SHA to PR numbers for the fallback path.
	PRNumbersByCommit map[string][]int
	// Err, if set, is returned by all calls regardless of commit.
	Err error
}

func (f *FakeGitHubClient) ProviderAndLabel() (string, string) {
	return "github", "pull request"
}

// PREvidenceForCommit returns the evidence in PRsByCommit, or, when there is
// none, looks up the numbers in PRNumbersByCommit as the real client falls back
// to REST. A commit in neither map is unknown and gives an error, as GitHub's
// REST API does; seed one without pull requests with an empty list.
func (f *FakeGitHubClient) PREvidenceForCommit(ctx context.Context, commit string) ([]*types.PREvidence, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	prs, hasEvidence := f.PRsByCommit[commit]
	if len(prs) > 0 {
		return prs, nil
	}
	prNumbers, hasNumbers := f.PRNumbersByCommit[commit]
	if !hasEvidence && !hasNumbers {
		return nil, fmt.Errorf("commit not found: %s", commit)
	}
	result := []*types.PREvidence{}
	for _, n := range prNumbers {
		evidence, err := f.PREvidenceByPRNumber(ctx, n)
		if err != nil {
			return nil, err
		}
		if evidence != nil {
			result = append(result, evidence)
		}
	}
	return result, nil
}

// PREvidenceByPRNumber mirrors the GraphQL API: returns an error for PR numbers
// not present in PRsByNumber (matching the real GitHub behaviour of returning
// an error for non-existent pull requests).
func (f *FakeGitHubClient) PREvidenceByPRNumber(ctx context.Context, prNumber int) (*types.PREvidence, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	pr, ok := f.PRsByNumber[prNumber]
	if !ok {
		return nil, fmt.Errorf("could not resolve to a pull request with number %d", prNumber)
	}
	return pr, nil
}
