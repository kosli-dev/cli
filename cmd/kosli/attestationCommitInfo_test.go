package main

import (
	"context"
	"os"
	"testing"

	"github.com/go-git/go-git/v5"
	"github.com/stretchr/testify/suite"
)

// AttestationCommitInfoTestSuite covers how a failed commit lookup is reported
// (kosli-dev/server#6094, kosli-dev/server#5615). The CI default exists only
// while KOSLI_TESTS is unset, because DefaultValue returns "" under it, so inCI
// unsets it around the command run.
type AttestationCommitInfoTestSuite struct {
	suite.Suite
	headHash              string
	defaultKosliArguments string
}

const (
	commitInfoTestFingerprint = "7509e5bda0c762d2bac7f90d758b5b2263fa01ccbc542ab5e3df163be08e6ca9"
	// A well-formed SHA that is not in this repository, as in a shallow clone.
	absentSHA = "0d4c1e1b7f5c2a9e8b3d6f0a1c4e7b2d5a8f3c60"
)

func (suite *AttestationCommitInfoTestSuite) SetupTest() {
	repo, err := git.PlainOpen("../..")
	suite.Require().NoError(err)
	head, err := repo.Head()
	suite.Require().NoError(err)
	suite.headHash = head.Hash().String()

	global = &GlobalOpts{
		ApiToken: "DRY_RUN",
		Org:      "test-org",
		Host:     "http://localhost:8001",
		DryRun:   true,
	}
	suite.defaultKosliArguments = " --dry-run --host http://localhost:8001 --org test-org --api-token DRY_RUN"
}

// inCI runs f with the CI defaults live, as in a GitHub Actions job whose
// GITHUB_SHA is sha.
func (suite *AttestationCommitInfoTestSuite) inCI(sha string, f func()) {
	if value, set := os.LookupEnv("KOSLI_TESTS"); set {
		suite.Require().NoError(os.Unsetenv("KOSLI_TESTS"))
		defer func() { suite.Require().NoError(os.Setenv("KOSLI_TESTS", value)) }()
	}
	suite.T().Setenv("GITHUB_RUN_NUMBER", "1")
	suite.T().Setenv("GITHUB_SHA", sha)
	f()
}

func (suite *AttestationCommitInfoTestSuite) attestGeneric(extraFlags string) string {
	return "attest generic --fingerprint " + commitInfoTestFingerprint + " --name foo --flow f --trail t " + extraFlags + suite.defaultKosliArguments
}

func (suite *AttestationCommitInfoTestSuite) beginTrail(extraFlags string) string {
	return "begin trail t --flow f " + extraFlags + suite.defaultKosliArguments
}

func (suite *AttestationCommitInfoTestSuite) TestCIDefaultedCommitWithoutRepositoryWarns() {
	// --repo-root defaults to ".", so run where there is no repository at all.
	suite.T().Chdir(suite.T().TempDir())
	suite.inCI(suite.headHash, func() {
		for _, cmd := range []string{suite.attestGeneric(""), suite.beginTrail("")} {
			_, out, _, _, err := executeCommandC(cmd)
			suite.Require().NoError(err, cmd)
			suite.Contains(out, "[warning] proceeding without commit info", cmd)
			suite.Contains(out, "--commit "+suite.headHash+" (defaulted from the CI environment)", cmd)
			suite.Contains(out, "repository does not exist", cmd)
			suite.Contains(out, "THIS IS A DRY-RUN", cmd)
			suite.NotContains(out, "git_commit_info", cmd)
		}
	})
}

func (suite *AttestationCommitInfoTestSuite) TestCIDefaultedCommitNotInRepositoryWarns() {
	suite.T().Chdir("../..")
	suite.inCI(absentSHA, func() {
		_, out, _, _, err := executeCommandC(suite.attestGeneric(""))
		suite.Require().NoError(err)
		suite.Contains(out, "[warning] proceeding without commit info")
		suite.Contains(out, "--commit "+absentSHA+" (defaulted from the CI environment)")
		suite.NotContains(out, "git_commit_info")
	})
}

func (suite *AttestationCommitInfoTestSuite) TestCommitFromEnvVarIsExplicit() {
	suite.T().Chdir(suite.T().TempDir())
	suite.T().Setenv("KOSLI_COMMIT", suite.headHash)
	_, out, _, _, err := executeCommandC(suite.attestGeneric(""))
	suite.Require().Error(err)
	suite.Contains(err.Error(), "failed to get commit info for --commit "+suite.headHash+":")
	suite.NotContains(err.Error(), "defaulted from the CI environment")
	suite.NotContains(out, "[warning] proceeding without commit info")
}

// A --repo-root set via the environment or config to its own "." default
// must not count as explicit: bindFlags marks the flag Changed regardless of
// whether the applied value differs from the default.
func (suite *AttestationCommitInfoTestSuite) TestRepoRootFromEnvVarAtDefaultValueStillWarns() {
	suite.T().Chdir(suite.T().TempDir())
	suite.T().Setenv("KOSLI_REPO_ROOT", ".")
	suite.inCI(suite.headHash, func() {
		_, out, _, _, err := executeCommandC(suite.attestGeneric(""))
		suite.Require().NoError(err)
		suite.Contains(out, "[warning] proceeding without commit info")
	})
}

func (suite *AttestationCommitInfoTestSuite) TestCIDefaultedCommitWithExplicitRepoRootFails() {
	suite.inCI(suite.headHash, func() {
		for _, cmd := range []string{suite.attestGeneric("--repo-root testdata"), suite.beginTrail("--repo-root testdata")} {
			_, out, _, _, err := executeCommandC(cmd)
			suite.Require().Error(err, cmd)
			suite.Contains(err.Error(), "failed to get commit info for --commit "+suite.headHash+" (defaulted from the CI environment)", cmd)
			suite.Contains(err.Error(), "repository does not exist", cmd)
			suite.Contains(err.Error(), "Point --repo-root at a repository containing it", cmd)
			suite.NotContains(out, "[warning] proceeding without commit info", cmd)
		}
	})
}

func (suite *AttestationCommitInfoTestSuite) TestExplicitCommitWithoutRepositoryFails() {
	tests := []cmdTestCase{
		{
			wantError:   true,
			name:        "attest generic: an explicit --commit fails when --repo-root has no repository",
			cmd:         suite.attestGeneric("--commit " + suite.headHash + " --repo-root testdata"),
			goldenRegex: "Error: failed to get commit info for --commit " + suite.headHash + ": .*repository does not exist\\. Point --repo-root at a repository containing it\n",
		},
		{
			wantError:   true,
			name:        "begin trail: an explicit --commit fails when --repo-root has no repository",
			cmd:         suite.beginTrail("--commit " + suite.headHash + " --repo-root testdata"),
			goldenRegex: "Error: failed to get commit info for --commit " + suite.headHash + ": .*repository does not exist\\. Point --repo-root at a repository containing it\n",
		},
	}
	runTestCmd(suite.T(), tests)
}

func (suite *AttestationCommitInfoTestSuite) TestExplicitCommitIsAttached() {
	tests := []cmdTestCase{
		{
			name:        "attest generic: an explicit --commit is resolved and sent",
			cmd:         suite.attestGeneric("--commit " + suite.headHash + " --repo-root ../.."),
			goldenRegex: `(?s)"git_commit_info": \{.*"sha1": "` + suite.headHash + `"`,
		},
		{
			name:        "begin trail: an explicit --commit is resolved and sent",
			cmd:         suite.beginTrail("--commit " + suite.headHash + " --repo-root ../.."),
			goldenRegex: `(?s)"git_commit_info": \{.*"sha1": "` + suite.headHash + `"`,
		},
	}
	runTestCmd(suite.T(), tests)
}

func (suite *AttestationCommitInfoTestSuite) TestCommandsNeedingTheCommitFail() {
	suite.T().Chdir(suite.T().TempDir())
	suite.inCI(suite.headHash, func() {
		for _, tc := range []struct{ cmd, need string }{
			{"attest pullrequest github --name foo --flow f --trail t --github-token tok --github-org o --repository r" + suite.defaultKosliArguments, "find pull requests"},
			{"attest jira --name foo --flow f --trail t --jira-base-url https://x.atlassian.net --jira-username u --jira-api-token tok" + suite.defaultKosliArguments, "search for Jira issue keys"},
		} {
			_, out, _, _, err := executeCommandC(tc.cmd)
			suite.Require().Error(err, tc.cmd)
			suite.Contains(err.Error(), "failed to get commit info for --commit "+suite.headHash+" (defaulted from the CI environment)", tc.cmd)
			suite.Contains(err.Error(), "The commit is required to "+tc.need, tc.cmd)
			suite.NotContains(out, "[warning] proceeding without commit info", tc.cmd)
		}
	})
}

// Unreachable from the CLI while RequireFlags keeps --commit non-empty; guards
// the nil dereference that would follow if that changed.
func (suite *AttestationCommitInfoTestSuite) TestCommandsNeedingTheCommitFailWithoutOne() {
	o := &CommonAttestationOptions{
		fingerprintOptions:      &fingerprintOptions{},
		attestationNameTemplate: "foo",
		commitRequiredFor:       "find pull requests",
	}
	err := o.run(context.Background(), []string{}, &CommonAttestationPayload{})
	suite.Require().Error(err)
	suite.Contains(err.Error(), "the commit is required to find pull requests")
}

// inRepoB runs f as in a GitHub Actions job of a repository other than the
// one the trail belongs to, checked out at the working directory.
func (suite *AttestationCommitInfoTestSuite) inRepoB(f func()) {
	suite.T().Chdir("../..")
	suite.T().Setenv("GITHUB_SERVER_URL", "https://github.com")
	suite.T().Setenv("GITHUB_REPOSITORY", "acme/repo-b")
	suite.T().Setenv("GITHUB_REPOSITORY_ID", "222")
	suite.T().Setenv("GITHUB_RUN_ID", "9")
	suite.inCI(suite.headHash, f)
}

func (suite *AttestationCommitInfoTestSuite) TestCIDefaultsAreSentWithoutNoCommitInfo() {
	suite.inRepoB(func() {
		_, out, _, _, err := executeCommandC(suite.attestGeneric(""))
		suite.Require().NoError(err)
		suite.Contains(out, `"sha1": "`+suite.headHash+`"`)
		suite.Contains(out, `"name": "acme/repo-b"`)
	})
}

func (suite *AttestationCommitInfoTestSuite) TestNoCommitInfoDropsCommitAndCIRepoInfo() {
	suite.inRepoB(func() {
		_, out, _, _, err := executeCommandC(suite.attestGeneric("--no-commit-info"))
		suite.Require().NoError(err)
		suite.Contains(out, "THIS IS A DRY-RUN")
		suite.NotContains(out, "git_commit_info")
		suite.NotContains(out, "repo_info")
		suite.NotContains(out, "[warning]")
		// Where the attestation was sent from stays true, whichever repository it is about.
		suite.Contains(out, `"origin_url": "https://github.com/acme/repo-b/actions/runs/9"`)
	})
}

func (suite *AttestationCommitInfoTestSuite) TestNoCommitInfoWithoutRepositoryDoesNotWarn() {
	suite.inRepoB(func() {
		suite.T().Chdir(suite.T().TempDir())
		_, out, _, _, err := executeCommandC(suite.attestGeneric("--no-commit-info"))
		suite.Require().NoError(err)
		suite.NotContains(out, "git_commit_info")
		suite.NotContains(out, "[warning]")
	})
}

func (suite *AttestationCommitInfoTestSuite) TestNoCommitInfoKeepsExplicitRepoFlags() {
	suite.inRepoB(func() {
		_, out, _, _, err := executeCommandC(suite.attestGeneric(
			"--no-commit-info --repository acme/repo-a --repo-url https://github.com/acme/repo-a --repo-id 111 --repo-provider github"))
		suite.Require().NoError(err)
		suite.NotContains(out, "git_commit_info")
		suite.Contains(out, `"name": "acme/repo-a"`)
		suite.Contains(out, `"url": "https://github.com/acme/repo-a"`)
		suite.Contains(out, `"id": "111"`)
		suite.NotContains(out, `"222"`)
	})
}

// One explicit repo flag must not be completed from the CI's values for the
// repository the attestation is being kept apart from.
func (suite *AttestationCommitInfoTestSuite) TestNoCommitInfoDoesNotMixExplicitAndCIRepoInfo() {
	suite.inRepoB(func() {
		_, out, _, _, err := executeCommandC(suite.attestGeneric("--no-commit-info --repository acme/repo-a"))
		suite.Require().NoError(err)
		suite.NotContains(out, "repo_info")
		suite.NotContains(out, `"222"`)
	})
}

func (suite *AttestationCommitInfoTestSuite) TestNoCommitInfoWithExplicitCommitFails() {
	suite.inRepoB(func() {
		_, _, _, _, err := executeCommandC(suite.attestGeneric("--no-commit-info --commit " + suite.headHash))
		suite.Require().Error(err)
		suite.Equal("--no-commit-info cannot be combined with --commit, whether passed as a flag or set through KOSLI_COMMIT or the config file", err.Error())
	})
}

func (suite *AttestationCommitInfoTestSuite) TestNoCommitInfoWithCommitFromEnvVarFails() {
	suite.inRepoB(func() {
		suite.T().Setenv("KOSLI_COMMIT", suite.headHash)
		_, _, _, _, err := executeCommandC(suite.attestGeneric("--no-commit-info"))
		suite.Require().Error(err)
		suite.Contains(err.Error(), "set through KOSLI_COMMIT or the config file")
	})
}

func (suite *AttestationCommitInfoTestSuite) TestNoCommitInfoFailsOnCommandsNeedingTheCommit() {
	suite.inRepoB(func() {
		for _, tc := range []struct{ cmd, need string }{
			{"attest pullrequest github --no-commit-info --name foo --flow f --trail t --github-token tok --github-org o --repository r" + suite.defaultKosliArguments, "find pull requests"},
			{"attest jira --no-commit-info --name foo --flow f --trail t --jira-base-url https://x.atlassian.net --jira-username u --jira-api-token tok" + suite.defaultKosliArguments, "search for Jira issue keys"},
		} {
			_, _, _, _, err := executeCommandC(tc.cmd)
			suite.Require().Error(err, tc.cmd)
			suite.Equal("--no-commit-info cannot be used: the commit is required to "+tc.need, err.Error(), tc.cmd)
		}
	})
}

func TestAttestationCommitInfoTestSuite(t *testing.T) {
	suite.Run(t, new(AttestationCommitInfoTestSuite))
}
