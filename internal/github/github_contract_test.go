package github

import (
	"context"
	"os"
	"testing"

	"github.com/kosli-dev/cli/internal/testHelpers"
	"github.com/kosli-dev/cli/internal/types"
	"github.com/stretchr/testify/require"
)

// runGitHubContractTests exercises the types.PRRetriever contract against any
// implementation. commitWithPR must be a commit SHA that has at least one
// associated pull request. commitUnknown must be a validly-formatted SHA that
// does not exist in the repository.
//
// Any implementation that passes this suite is a valid stand-in for the real
// GitHub API as far as this codebase is concerned.
func runGitHubContractTests(t *testing.T, provider types.PRRetriever, commitWithPR, commitUnknown string) {
	t.Helper()

	t.Run("returns PRs for commit with PRs", func(t *testing.T) {
		prs, err := provider.PREvidenceForCommit(context.Background(), commitWithPR)
		require.NoError(t, err)
		require.NotEmpty(t, prs)
		require.NotEmpty(t, prs[0].URL, "URL should be present")
		require.NotEmpty(t, prs[0].State, "State should be present")
		require.NotEmpty(t, prs[0].MergeCommit, "MergeCommit should be present")
	})

	t.Run("returns error for unknown commit", func(t *testing.T) {
		_, err := provider.PREvidenceForCommit(context.Background(), commitUnknown)
		require.Error(t, err)
	})

	t.Run("ProviderAndLabel returns github and pull request", func(t *testing.T) {
		providerName, label := provider.ProviderAndLabel()
		require.Equal(t, "github", providerName)
		require.Equal(t, "pull request", label)
	})
}

// prByNumberRetriever is a local interface used to test PREvidenceByPRNumber
// independently of the PRRetriever contract.
type prByNumberRetriever interface {
	PREvidenceByPRNumber(context.Context, int) (*types.PREvidence, error)
}

func runPRByNumberContractTests(t *testing.T, provider prByNumberRetriever, knownPRNumber int) {
	t.Helper()

	t.Run("returns evidence for known PR number", func(t *testing.T) {
		pr, err := provider.PREvidenceByPRNumber(context.Background(), knownPRNumber)
		require.NoError(t, err)
		require.NotNil(t, pr)
		require.NotEmpty(t, pr.URL, "URL should be present")
		require.NotEmpty(t, pr.State, "State should be present")
		require.NotEmpty(t, pr.MergeCommit, "MergeCommit should be present")
	})

	t.Run("returns error for unknown PR number", func(t *testing.T) {
		pr, err := provider.PREvidenceByPRNumber(context.Background(), 999999999)
		require.Error(t, err)
		require.Nil(t, pr)
	})
}

func TestGitHubContract_Fake(t *testing.T) {
	commitWithPR := "abc123"

	pr := &types.PREvidence{
		URL:         "https://github.com/kosli-dev/cli/pull/1",
		State:       "MERGED",
		MergeCommit: commitWithPR,
	}

	client := &FakeGitHubClient{
		PRsByCommit: map[string][]*types.PREvidence{
			commitWithPR: {pr},
		},
	}

	runGitHubContractTests(t, client, commitWithPR, "0000000000000000000000000000000000000000")

	// Error injection is a fake-specific mechanism with no real-API equivalent.
	// These tests verify the fake itself, not the contract.
	t.Run("returns error when Err is injected", func(t *testing.T) {
		client.Err = errInjected
		defer func() { client.Err = nil }()
		_, err := client.PREvidenceForCommit(context.Background(), commitWithPR)
		require.Error(t, err)
	})

	// PRsByCommit is not seeded for this commit, so the fake falls back through
	// PRNumbersByCommit + PRsByNumber.
	commitFallback := "fallback-commit"
	commitWithNoPR := "commit-with-no-prs"
	prNumber := testHelpers.GithubPRNumber()
	fallbackPR := &types.PREvidence{
		URL:         "https://github.com/kosli-dev/cli/pull/6",
		State:       "MERGED",
		MergeCommit: commitFallback,
	}
	fallbackClient := &FakeGitHubClient{
		PRNumbersByCommit: map[string][]int{
			commitFallback: {prNumber},
			commitWithNoPR: {},
		},
		PRsByNumber: map[int]*types.PREvidence{
			prNumber: fallbackPR,
		},
	}

	t.Run("returns PRs via the fallback when PRsByCommit has none", func(t *testing.T) {
		prs, err := fallbackClient.PREvidenceForCommit(context.Background(), commitFallback)
		require.NoError(t, err)
		require.NotEmpty(t, prs)
		require.Equal(t, fallbackPR.URL, prs[0].URL)
	})

	t.Run("returns empty when a known commit has no PRs", func(t *testing.T) {
		prs, err := fallbackClient.PREvidenceForCommit(context.Background(), commitWithNoPR)
		require.NoError(t, err)
		require.NotNil(t, prs, "must be an empty slice, not nil")
		require.Empty(t, prs)
	})
}

func TestGitHubContract_RealGitHub(t *testing.T) {
	testHelpers.SkipIfEnvVarUnset(t, []string{"KOSLI_GITHUB_TOKEN"})

	config := NewGithubConfig(
		os.Getenv("KOSLI_GITHUB_TOKEN"),
		"",
		"kosli-dev",
		"cli",
		false,
	)

	// A validly-formatted SHA that does not exist in kosli-dev/cli.
	commitUnknown := "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
	runGitHubContractTests(t, config, testHelpers.GithubCommitWithPR(), commitUnknown)
}

// The GraphQL and REST lookups behind PREvidenceForCommit treat an unknown
// commit differently: GraphQL answers null, REST answers 422.
func TestGitHubContract_RealGitHub_Lookups(t *testing.T) {
	testHelpers.SkipIfEnvVarUnset(t, []string{"KOSLI_GITHUB_TOKEN"})

	config := NewGithubConfig(
		os.Getenv("KOSLI_GITHUB_TOKEN"),
		"",
		"kosli-dev",
		"cli",
		false,
	)
	commitWithPR := testHelpers.GithubCommitWithPR()
	// A validly-formatted SHA that does not exist in kosli-dev/cli.
	commitUnknown := "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"

	t.Run("GraphQL returns PRs for commit with PRs", func(t *testing.T) {
		prs, err := config.evidenceFromGraphQL(context.Background(), commitWithPR)
		require.NoError(t, err)
		require.NotEmpty(t, prs)
		require.NotEmpty(t, prs[0].URL, "URL should be present")
		require.NotEmpty(t, prs[0].State, "State should be present")
		require.Equal(t, commitWithPR, prs[0].MergeCommit, "MergeCommit is the queried commit SHA")
	})

	t.Run("GraphQL returns empty with no error for unknown commit", func(t *testing.T) {
		prs, err := config.evidenceFromGraphQL(context.Background(), commitUnknown)
		require.NoError(t, err)
		require.Empty(t, prs)
	})

	t.Run("V1 returns PRs for commit with PRs", func(t *testing.T) {
		prs, err := config.PREvidenceForCommitV1(context.Background(), commitWithPR)
		require.NoError(t, err)
		require.NotEmpty(t, prs)
		require.NotEmpty(t, prs[0].URL, "URL should be present")
		require.NotEmpty(t, prs[0].State, "State should be present")
		require.NotEmpty(t, prs[0].MergeCommit, "MergeCommit should be present")
	})

	t.Run("V1 returns error for unknown commit", func(t *testing.T) {
		_, err := config.PREvidenceForCommitV1(context.Background(), commitUnknown)
		require.Error(t, err)
	})
}

func TestGitHubContract_Fake_PRByNumber(t *testing.T) {
	knownPRNumber := testHelpers.GithubPRNumber()
	pr := &types.PREvidence{
		URL:         "https://github.com/kosli-dev/cli/pull/829",
		State:       "MERGED",
		MergeCommit: "475dd3d1fe69f0d64057defeb0504aad2e132e9d",
	}
	client := &FakeGitHubClient{
		PRsByNumber: map[int]*types.PREvidence{
			knownPRNumber: pr,
		},
	}
	runPRByNumberContractTests(t, client, knownPRNumber)

	t.Run("returns error when Err is injected", func(t *testing.T) {
		client.Err = errInjected
		defer func() { client.Err = nil }()
		_, err := client.PREvidenceByPRNumber(context.Background(), knownPRNumber)
		require.Error(t, err)
	})
}

func TestGitHubContract_RealGitHub_PRByNumber(t *testing.T) {
	testHelpers.SkipIfEnvVarUnset(t, []string{"KOSLI_GITHUB_TOKEN"})

	config := NewGithubConfig(
		os.Getenv("KOSLI_GITHUB_TOKEN"),
		"",
		"kosli-dev",
		"cli",
		false,
	)

	runPRByNumberContractTests(t, config, testHelpers.GithubPRNumber())
}
