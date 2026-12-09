package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/evaluations"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// This repository's test environment has no evaluator, so every test drives
// the stub the server-side suite stands up.
type EvaluatePolicyCommandTestSuite struct {
	suite.Suite
}

func (suite *EvaluatePolicyCommandTestSuite) cmd(host, extra string) string {
	return fmt.Sprintf(
		"evaluate policy --context trail=my-flow/my-trail "+
			"--path testdata/policies/allow-all.rego "+
			"--host %s --org test-org --api-token test-token --max-api-retries 0 %s",
		host, extra)
}

func (suite *EvaluatePolicyCommandTestSuite) TestTheCommandIsListed() {
	_, listed, _, _, err := executeCommandC("evaluate --help")

	require.NoError(suite.T(), err)
	require.Contains(suite.T(), listed, evaluatePolicyShortDesc)
}

// The flags that only make sense on this machine are absent rather than
// hidden, because a hidden flag is still reachable.
func (suite *EvaluatePolicyCommandTestSuite) TestItOffersOnlyItsOwnFlags() {
	_, combined, _, _, err := executeCommandC("evaluate policy --help")

	require.NoError(suite.T(), err)
	for _, flag := range []string{"--context", "--path", "--params", "--output", "--assert"} {
		require.Contains(suite.T(), combined, flag)
	}
	for _, flag := range []string{"--server-side", "--attestations", "--show-input", "--no-assert", "--sync", "--policy"} {
		require.NotContains(suite.T(), combined, flag)
	}
	require.Contains(suite.T(), combined, "-p, --path")
}

func (suite *EvaluatePolicyCommandTestSuite) TestTheShorthandSendsThePath() {
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(fmt.Sprintf(
		"evaluate policy --context trail=my-flow/my-trail -p testdata/policies/allow-all.rego "+
			"--host %s --org test-org --api-token test-token --max-api-retries 0", server.URL))

	require.NoError(suite.T(), err)
	files := fake.created[0]["policy"].(map[string]any)["files"].(map[string]any)
	require.Equal(suite.T(), []string{"allow-all.rego"}, sortedKeys(files))
}

// --policy stays one release, because sdlc-policies runs the latest CLI and passes it.
func (suite *EvaluatePolicyCommandTestSuite) TestTheOldPolicyFlagStillSendsTheBundleAndWarns() {
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, combined, _, _, err := executeCommandC(fmt.Sprintf(
		"evaluate policy --context trail=my-flow/my-trail --policy testdata/policies/allow-all.rego "+
			"--host %s --org test-org --api-token test-token --max-api-retries 0", server.URL))

	require.NoError(suite.T(), err)
	files := fake.created[0]["policy"].(map[string]any)["files"].(map[string]any)
	require.Equal(suite.T(), []string{"allow-all.rego"}, sortedKeys(files))
	require.Contains(suite.T(), combined, "Flag --policy has been deprecated, use --path instead")
}

func (suite *EvaluatePolicyCommandTestSuite) TestThePathAndTheOldPolicyFlagJoinOneBundle() {
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(fmt.Sprintf(
		"evaluate policy --context trail=my-flow/my-trail --path testdata/policies/bundle "+
			"--policy testdata/policies/allow-all.rego "+
			"--host %s --org test-org --api-token test-token --max-api-retries 0", server.URL))

	require.NoError(suite.T(), err)
	require.Len(suite.T(), fake.created, 1)
	files := fake.created[0]["policy"].(map[string]any)["files"].(map[string]any)
	require.Contains(suite.T(), files, "allow-all.rego")
	require.Greater(suite.T(), len(files), 1)
}

// An author cannot see the evaluator, so the help is where they learn which
// of their files decide the verdict and which only travel with it.
func (suite *EvaluatePolicyCommandTestSuite) TestTheHelpSaysWhatTravelsAndWhatIsLoaded() {
	_, help, _, _, err := executeCommandC("evaluate policy --help")

	require.NoError(suite.T(), err)
	for _, says := range []string{
		"more than once", "*_test.rego", "data.json", "data.yaml", "data.yml",
		"*.ergo.yaml", "*.ergo.yml", "README.md", "dot-directories", "first `--path`",
		"link that leads outside",
	} {
		require.Contains(suite.T(), help, says)
	}
}

// What comes back is decided by the policy's annotations, not by a flag, so
// the help is the only place an author can learn it.
func (suite *EvaluatePolicyCommandTestSuite) TestTheHelpSaysWhichRulesAreEvaluated() {
	_, help, _, _, err := executeCommandC("evaluate policy --help")

	require.NoError(suite.T(), err)
	for _, says := range []string{
		"`allow`", "default allow", "entrypoint: true", "policy package", "undefined",
		"`result.outputs`",
	} {
		require.Contains(suite.T(), help, says)
	}
}

func (suite *EvaluatePolicyCommandTestSuite) identifierCmd(host, extra string) string {
	return fmt.Sprintf(
		"evaluate policy --context trail=my-flow/my-trail --identifier pr-approved "+
			"--host %s --org test-org --api-token test-token --max-api-retries 0 %s",
		host, extra)
}

func (suite *EvaluatePolicyCommandTestSuite) TestAnIdentifierSendsOnlyTheIdentifier() {
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, combined, _, _, err := executeCommandC(suite.identifierCmd(server.URL, ""))

	require.NoError(suite.T(), err)
	require.Len(suite.T(), fake.created, 1)
	require.Equal(suite.T(), map[string]any{"identifier": "pr-approved"}, fake.created[0]["policy"])
	require.Contains(suite.T(), combined, "RESULT")
}

func (suite *EvaluatePolicyCommandTestSuite) TestAVersionSuffixSendsThePinnedVersion() {
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(fmt.Sprintf(
		"evaluate policy --context trail=my-flow/my-trail --identifier pr-approved@v2 "+
			"--host %s --org test-org --api-token test-token --max-api-retries 0", server.URL))

	require.NoError(suite.T(), err)
	require.Len(suite.T(), fake.created, 1)
	require.Equal(suite.T(), map[string]any{"identifier": "pr-approved", "version": float64(2)},
		fake.created[0]["policy"])
}

func (suite *EvaluatePolicyCommandTestSuite) TestAMalformedVersionSuffixIsRefusedBeforeAnyRequest() {
	for _, reference := range []string{
		"pr-approved@", "pr-approved@latest", "pr-approved@v0", "pr-approved@v1.2",
		"pr-approved@2", "pr-approved@v02", "pr-approved@v+2", "@v2",
		"pr-approved@v9223372036854775808",
	} {
		suite.Run(reference, func() {
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

			_, _, _, _, err := executeCommandC(fmt.Sprintf(
				"evaluate policy --context trail=my-flow/my-trail --identifier %s "+
					"--host %s --org test-org --api-token test-token --max-api-retries 0",
				reference, server.URL))

			require.Error(suite.T(), err)
			require.Equal(suite.T(), fmt.Sprintf(
				"invalid policy reference '%s': expected <identifier> or <identifier>@v<n>", reference),
				err.Error())
			require.Empty(suite.T(), fake.created, "nothing is sent")
		})
	}
}

func (suite *EvaluatePolicyCommandTestSuite) TestTheHelpOffersTheIdentifier() {
	_, help, _, _, err := executeCommandC("evaluate policy --help")

	require.NoError(suite.T(), err)
	require.Contains(suite.T(), help, "--identifier")
	require.Contains(suite.T(), help, "current version")
	require.Contains(suite.T(), help, "<identifier>@v<n>")
}

func (suite *EvaluatePolicyCommandTestSuite) TestAnIdentifierAndFilesAreRefusedTogether() {
	for _, files := range []string{"--path testdata/policies/allow-all.rego", "--policy testdata/policies/allow-all.rego"} {
		suite.Run(files, func() {
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

			_, _, _, _, err := executeCommandC(suite.identifierCmd(server.URL, files))

			require.Error(suite.T(), err)
			require.Contains(suite.T(), err.Error(), "only one of --identifier or --path can be given")
			require.Empty(suite.T(), fake.created, "nothing is sent")
		})
	}
}

// KOSLI_IDENTIFIER binds to --identifier, so a pipeline that exports it must
// not have a --path quietly ignored or quietly preferred.
func (suite *EvaluatePolicyCommandTestSuite) TestAnIdentifierFromTheEnvironmentIsRefusedWithAPath() {
	suite.T().Setenv("KOSLI_IDENTIFIER", "pr-approved")
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.cmd(server.URL, ""))

	require.Error(suite.T(), err)
	require.Contains(suite.T(), err.Error(), "only one of --identifier or --path can be given")
	require.Empty(suite.T(), fake.created, "nothing is sent")
}

func (suite *EvaluatePolicyCommandTestSuite) TestAnEmptyIdentifierIsRefused() {
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(fmt.Sprintf(
		"evaluate policy --context trail=my-flow/my-trail --identifier '' "+
			"--host %s --org test-org --api-token test-token --max-api-retries 0", server.URL))

	require.Error(suite.T(), err)
	require.Contains(suite.T(), err.Error(), "flag '--identifier' was given an empty value")
	require.Empty(suite.T(), fake.created, "nothing is sent")
}

func (suite *EvaluatePolicyCommandTestSuite) TestAPublishedPolicyRefusalIsReportedAsTheServerPutIt() {
	for _, test := range []struct {
		name    string
		status  int
		message string
	}{
		{"an unknown policy", 404, "Rego policy 'pr-approved' does not exist in org 'test-org'"},
		{"no valid version", 400, "Rego policy 'pr-approved' has no valid version to evaluate"},
		{"too many trails", 400, "The policy evaluates one trail, but 2 were given"},
		{"params off the schema", 400, "Params do not match the params schema of version 3: threshold: 'x' is not of type 'integer'"},
	} {
		suite.Run(test.name, func() {
			server := newRefusingServer(suite.T(), test.status,
				fmt.Sprintf(`{"message":%q}`, test.message))

			_, combined, _, _, err := executeCommandC(suite.identifierCmd(server.URL, ""))

			require.Error(suite.T(), err)
			require.Contains(suite.T(), err.Error(), test.message)
			require.NotContains(suite.T(), combined, "RESULT")
		})
	}
}

func (suite *EvaluatePolicyCommandTestSuite) TestItNamesTheRequiredFlagItWasNotGiven() {
	for _, test := range []struct {
		missing string
		cmd     string
	}{
		{"context", "evaluate policy --path testdata/policies/allow-all.rego"},
		{"one of --identifier or --path is required", "evaluate policy --context trail=my-flow/my-trail"},
	} {
		suite.Run(test.missing, func() {
			_, _, _, _, err := executeCommandC(test.cmd + " --org test-org --api-token test-token")

			require.Error(suite.T(), err)
			require.Contains(suite.T(), err.Error(), test.missing)
		})
	}
}

func (suite *EvaluatePolicyCommandTestSuite) TestItSendsThePolicyAndTheTrailAndPrintsTheVerdict() {
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, combined, _, _, err := executeCommandC(suite.cmd(server.URL, ""))

	require.NoError(suite.T(), err)
	require.Regexp(suite.T(), `RESULT:\s+ALLOWED`, combined)

	require.Len(suite.T(), fake.created, 1)
	require.Equal(suite.T(), 0, fake.trailReads, "the trail is read where the policy runs")
	require.Equal(suite.T(), 0, fake.unexpected)

	created := fake.created[0]
	context := created["context"].(map[string]any)
	require.Equal(suite.T(), []any{
		map[string]any{"flow": "my-flow", "trail": "my-trail"},
	}, context["trails"])

	files := created["policy"].(map[string]any)["files"].(map[string]any)
	require.Len(suite.T(), files, 1)
	require.Contains(suite.T(), files, "allow-all.rego", "the policy travels under its own name")
	require.Contains(suite.T(), files["allow-all.rego"], "package policy")
}

// The body forbids what it does not name, so an unasked-for decision block is
// absent rather than empty.
func (suite *EvaluatePolicyCommandTestSuite) TestItAsksForNoDecision() {
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.cmd(server.URL, ""))

	require.NoError(suite.T(), err)
	require.NotContains(suite.T(), fake.created[0], "decision")
}

func (suite *EvaluatePolicyCommandTestSuite) TestItPassesParamsOnUnchanged() {
	for _, test := range []struct {
		name string
		flag string
		want map[string]any
	}{
		{"inline json", `--params '{"min_approvers":2}'`, map[string]any{"min_approvers": float64(2)}},
		{"a file", "--params @testdata/evaluate/params-low-threshold.json", map[string]any{"threshold": float64(3)}},
	} {
		suite.Run(test.name, func() {
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

			_, _, _, _, err := executeCommandC(suite.cmd(server.URL, test.flag))

			require.NoError(suite.T(), err)
			require.Equal(suite.T(), test.want, fake.created[0]["params"])
		})
	}
}

// The API's params field rejects a null where it accepts an empty object.
func (suite *EvaluatePolicyCommandTestSuite) TestNoParamsTravelAsAnEmptyObject() {
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.cmd(server.URL, ""))

	require.NoError(suite.T(), err)
	require.Equal(suite.T(), map[string]any{}, fake.created[0]["params"])
}

// The evaluation is echoed as the server gave it, so the policy's outputs stay
// nested under result.outputs and no output name can clash with another field.
func (suite *EvaluatePolicyCommandTestSuite) TestItPrintsTheEvaluationAsTheServerGaveIt() {
	server, _ := newFakeEvaluations(suite.T(), verdictDeniedWithOutputs)

	_, combined, _, _, err := executeCommandC(suite.cmd(server.URL, "--output json"))

	require.NoError(suite.T(), err)
	require.JSONEq(suite.T(), verdictDeniedWithOutputs, combined)
}

// Asserting is opt-in: recording a decision is not a reason to fail the step
// that asked for it.
func (suite *EvaluatePolicyCommandTestSuite) TestADenialPrintsInFullAndExitsZero() {
	server, _ := newFakeEvaluations(suite.T(), verdictDenied)

	_, combined, _, _, err := executeCommandC(suite.cmd(server.URL, ""))

	require.NoError(suite.T(), err)
	require.Regexp(suite.T(), `RESULT:\s+DENIED`, combined)
	require.Contains(suite.T(), combined, "change is not approved")
}

func (suite *EvaluatePolicyCommandTestSuite) TestAssertFailsOnADenial() {
	server, _ := newFakeEvaluations(suite.T(), verdictDenied)

	_, combined, _, _, err := executeCommandC(suite.cmd(server.URL, "--assert"))

	require.Error(suite.T(), err)
	require.Contains(suite.T(), err.Error(), "policy denied")
	require.Regexp(suite.T(), `RESULT:\s+DENIED`, combined)
	require.Contains(suite.T(), combined, "change is not approved")
}

func (suite *EvaluatePolicyCommandTestSuite) TestAssertPassesOnAnAllow() {
	server, _ := newFakeEvaluations(suite.T(), verdictAllowed)

	_, combined, _, _, err := executeCommandC(suite.cmd(server.URL, "--assert"))

	require.NoError(suite.T(), err)
	require.Regexp(suite.T(), `RESULT:\s+ALLOWED`, combined)
}

// The verdict is printed before the assertion, so the page is the same
// whichever exit code follows.
func (suite *EvaluatePolicyCommandTestSuite) TestAssertStillPrintsTheVerdictInJson() {
	server, _ := newFakeEvaluations(suite.T(), verdictDenied)

	_, combined, _, _, err := executeCommandC(suite.cmd(server.URL, "--assert --output json"))

	require.Error(suite.T(), err)
	require.Contains(suite.T(), combined, `"allow": false`)
	require.Contains(suite.T(), combined, "change is not approved")
}

// An evaluation that has not answered is never a verdict, with or without
// --assert.
func (suite *EvaluatePolicyCommandTestSuite) TestAnExpiredWaitNamesTheEvaluationAndNoVerdict() {
	for _, extra := range []string{"", "--assert"} {
		suite.Run("with "+extra, func() {
			original := serverSideWaitOptions
			serverSideWaitOptions = evaluations.WaitOptions{
				Timeout: 20 * time.Millisecond,
				Initial: time.Millisecond,
				Max:     2 * time.Millisecond,
			}
			defer func() { serverSideWaitOptions = original }()

			server, _ := newFakeEvaluations(suite.T(), createdPending)

			_, combined, _, _, err := executeCommandC(suite.cmd(server.URL, extra))

			require.Error(suite.T(), err)
			require.Contains(suite.T(), err.Error(), "still pending")
			require.Contains(suite.T(), err.Error(), "01EVAL")
			require.NotContains(suite.T(), combined, "DENIED")
			require.NotContains(suite.T(), combined, "ALLOWED")
		})
	}
}

// Every trail resolves at one instant, which holds only if they travel in one
// evaluation.
func (suite *EvaluatePolicyCommandTestSuite) TestEveryContextGoesInOneEvaluation() {
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.cmd(server.URL,
		"--context trail=other-flow/second --context trail=my-flow/third"))

	require.NoError(suite.T(), err)
	require.Len(suite.T(), fake.created, 1, "one evaluation, however many trails")

	context := fake.created[0]["context"].(map[string]any)
	require.Equal(suite.T(), []any{
		map[string]any{"flow": "my-flow", "trail": "my-trail"},
		map[string]any{"flow": "other-flow", "trail": "second"},
		map[string]any{"flow": "my-flow", "trail": "third"},
	}, context["trails"], "named in the order given")
}

// The API stores a repeat once rather than refusing it, so refusing it here
// would be stricter than the thing being called.
func (suite *EvaluatePolicyCommandTestSuite) TestARepeatedContextIsSentAsGiven() {
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.cmd(server.URL, "--context trail=my-flow/my-trail"))

	require.NoError(suite.T(), err)
	context := fake.created[0]["context"].(map[string]any)
	require.Len(suite.T(), context["trails"], 2)
}

func (suite *EvaluatePolicyCommandTestSuite) TestAMalformedContextIsRefusedBeforeAnyRequest() {
	for _, test := range []struct {
		name  string
		value string
	}{
		{"no key", "my-flow/my-trail"},
		{"an unknown key", "artifact=my-flow/my-trail"},
		{"no flow and trail", "trail=my-trail"},
		{"an empty value", "trail="},
		{"an empty flow", "trail=/my-trail"},
		{"an empty trail", "trail=my-flow/"},
		{"more than a flow and a trail", "trail=my-flow/my-trail/extra"},
	} {
		suite.Run(test.name, func() {
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

			_, combined, _, _, err := executeCommandC(fmt.Sprintf(
				"evaluate policy --context %s --path testdata/policies/allow-all.rego "+
					"--host %s --org test-org --api-token test-token --max-api-retries 0",
				test.value, server.URL))

			require.Error(suite.T(), err)
			require.Contains(suite.T(), err.Error(), "trail=<flow>/<trail>",
				"the refusal names the form it expects")
			require.Empty(suite.T(), fake.created, "nothing is sent")
			require.NotContains(suite.T(), combined, "RESULT")
		})
	}
}

func (suite *EvaluatePolicyCommandTestSuite) TestTooManyContextsAreRefusedBeforeAnyRequest() {
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	contexts := ""
	for i := 0; i <= maxServerSideTrails; i++ {
		contexts += fmt.Sprintf("--context trail=my-flow/trail-%d ", i)
	}

	_, _, _, _, err := executeCommandC(fmt.Sprintf(
		"evaluate policy %s--path testdata/policies/allow-all.rego "+
			"--host %s --org test-org --api-token test-token --max-api-retries 0",
		contexts, server.URL))

	require.Error(suite.T(), err)
	require.Contains(suite.T(), err.Error(), fmt.Sprintf("%d", maxServerSideTrails))
	require.Empty(suite.T(), fake.created)
}

func (suite *EvaluatePolicyCommandTestSuite) TestControlRecordsADecisionWhereItIsTold() {
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.identifierCmd(server.URL,
		"--control SDLC-CTRL-0007 --flow release --trail my-trail "+
			"--fingerprint b5bb9d8014a0f9b1d61e21e796d78dccdf1352f23cd32812f4850b878ae4944c"))

	require.NoError(suite.T(), err)
	require.Equal(suite.T(), map[string]any{
		"control":     "SDLC-CTRL-0007",
		"name":        "SDLC-CTRL-0007-decision",
		"flow":        "release",
		"trail":       "my-trail",
		"fingerprint": "b5bb9d8014a0f9b1d61e21e796d78dccdf1352f23cd32812f4850b878ae4944c",
	}, fake.created[0]["decision"])
}

// The default is computed here and sent, so the name is one the caller can
// predict.
func (suite *EvaluatePolicyCommandTestSuite) TestTheDecisionNameDefaultsToTheControl() {
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.identifierCmd(server.URL,
		"--control SDLC-CTRL-0007 --flow release --trail my-trail"))

	require.NoError(suite.T(), err)
	decision := fake.created[0]["decision"].(map[string]any)
	require.Equal(suite.T(), "SDLC-CTRL-0007-decision", decision["name"])
	require.NotContains(suite.T(), decision, "fingerprint",
		"a decision about the trail carries no fingerprint")
}

func (suite *EvaluatePolicyCommandTestSuite) TestAGivenNameIsSentAsGiven() {
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.identifierCmd(server.URL,
		"--control SDLC-CTRL-0007 --flow release --trail my-trail --name code-review-decision"))

	require.NoError(suite.T(), err)
	decision := fake.created[0]["decision"].(map[string]any)
	require.Equal(suite.T(), "code-review-decision", decision["name"])
}

// A pipeline sets the flow and the trail for every command it runs, so
// carrying them is not a reason to refuse a run that asked for no decision.
func (suite *EvaluatePolicyCommandTestSuite) TestADestinationWithoutAControlRecordsNothing() {
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, combined, _, _, err := executeCommandC(suite.cmd(server.URL, "--flow release --trail my-trail"))

	require.NoError(suite.T(), err)
	require.Regexp(suite.T(), `RESULT:\s+ALLOWED`, combined)
	require.NotContains(suite.T(), fake.created[0], "decision")
}

func (suite *EvaluatePolicyCommandTestSuite) TestWhatCannotBeAskedForIsRefusedBeforeAnyRequest() {
	for _, test := range []struct {
		name    string
		extra   string
		says    []string
		saysNot []string
	}{
		{"a name with no control", "--name code-review-decision",
			[]string{"--name", "--control"}, []string{"--fingerprint"}},
		{"a fingerprint with no control",
			"--fingerprint b5bb9d8014a0f9b1d61e21e796d78dccdf1352f23cd32812f4850b878ae4944c",
			[]string{"--fingerprint", "--control"}, []string{"--name"}},
		{"a name and a fingerprint with no control",
			"--name code-review-decision " +
				"--fingerprint b5bb9d8014a0f9b1d61e21e796d78dccdf1352f23cd32812f4850b878ae4944c",
			[]string{"--name", "--fingerprint", "--control"}, nil},
		{"a control with no destination", "--control SDLC-CTRL-0007",
			[]string{"--flow", "--trail"}, nil},
		{"a control with no trail", "--control SDLC-CTRL-0007 --flow release",
			[]string{"--trail"}, nil},
		// A malformed fingerprint is ours to catch, as on every other command
		// that takes one.
		{"a fingerprint that is not a SHA256",
			"--control SDLC-CTRL-0007 --flow release --trail my-trail --fingerprint sha256:abc",
			[]string{"not a valid SHA256"}, nil},
		// Refused before the request, which with --control records a decision.
		{"an output format that does not exist",
			"--control SDLC-CTRL-0007 --flow release --trail my-trail --output tabel",
			[]string{"tabel", "table", "json"}, nil},
	} {
		suite.Run(test.name, func() {
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

			_, combined, _, _, err := executeCommandC(suite.identifierCmd(server.URL, test.extra))

			require.Error(suite.T(), err)
			for _, says := range test.says {
				require.Contains(suite.T(), err.Error(), says)
			}
			for _, saysNot := range test.saysNot {
				require.NotContains(suite.T(), err.Error(), saysNot,
					"the refusal names what was typed, not what was not")
			}
			require.Empty(suite.T(), fake.created, "nothing is sent")
			require.NotContains(suite.T(), combined, "RESULT")
		})
	}
}

func (suite *EvaluatePolicyCommandTestSuite) TestADecisionFromLocalFilesIsRefusedBeforeAnyRequest() {
	for _, files := range []string{"--path", "--policy"} {
		suite.Run(files, func() {
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

			_, combined, _, _, err := executeCommandC(fmt.Sprintf(
				"evaluate policy --context trail=my-flow/my-trail %s testdata/policies/allow-all.rego "+
					"--control SDLC-CTRL-0007 --flow release --trail my-trail "+
					"--host %s --org test-org --api-token test-token --max-api-retries 0",
				files, server.URL))

			require.Error(suite.T(), err)
			require.Contains(suite.T(), err.Error(), "kosli publish rego-policy")
			require.Contains(suite.T(), err.Error(), "--identifier")
			require.Empty(suite.T(), fake.created, "nothing is sent")
			require.NotContains(suite.T(), combined, "RESULT")
		})
	}
}

// KOSLI_CONTROL binds to --control, so a pipeline that exports it is refused
// with --path as a typed --control is.
func (suite *EvaluatePolicyCommandTestSuite) TestAControlFromTheEnvironmentIsRefusedWithAPath() {
	suite.T().Setenv("KOSLI_CONTROL", "SDLC-CTRL-0007")
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.cmd(server.URL, "--flow release --trail my-trail"))

	require.Error(suite.T(), err)
	require.Contains(suite.T(), err.Error(), "kosli publish rego-policy")
	require.Empty(suite.T(), fake.created, "nothing is sent")
}

// The environment satisfies the destination as the flags do.
func (suite *EvaluatePolicyCommandTestSuite) TestTheDestinationCanComeFromTheEnvironment() {
	suite.T().Setenv("KOSLI_FLOW", "release")
	suite.T().Setenv("KOSLI_TRAIL", "my-trail")
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.identifierCmd(server.URL, "--control SDLC-CTRL-0007"))

	require.NoError(suite.T(), err)
	decision := fake.created[0]["decision"].(map[string]any)
	require.Equal(suite.T(), "release", decision["flow"])
	require.Equal(suite.T(), "my-trail", decision["trail"])
}

// A denial is a decision: it is recorded whether or not the caller asked the
// command to fail.
func (suite *EvaluatePolicyCommandTestSuite) TestADenialAsksForItsDecisionToo() {
	server, fake := newFakeEvaluations(suite.T(), verdictDenied)

	_, combined, _, _, err := executeCommandC(suite.identifierCmd(server.URL,
		"--control SDLC-CTRL-0007 --flow release --trail my-trail --assert"))

	require.Error(suite.T(), err, "--assert still fails the step")
	require.Contains(suite.T(), err.Error(), "policy denied")
	require.Regexp(suite.T(), `RESULT:\s+DENIED`, combined)
	require.Contains(suite.T(), fake.created[0], "decision")
}

func (suite *EvaluatePolicyCommandTestSuite) TestTheRecordedDecisionIsReported() {
	server, _ := newFakeEvaluations(suite.T(), verdictAllowedWithDecision)

	_, combined, _, _, err := executeCommandC(suite.identifierCmd(server.URL,
		"--control SDLC-CTRL-0007 --flow release --trail my-trail"))

	require.NoError(suite.T(), err)
	require.Contains(suite.T(), combined, "01DECISION")
}

func (suite *EvaluatePolicyCommandTestSuite) TestTheRecordedDecisionIsReportedInJson() {
	server, _ := newFakeEvaluations(suite.T(), verdictAllowedWithDecision)

	_, combined, _, _, err := executeCommandC(suite.identifierCmd(server.URL,
		"--control SDLC-CTRL-0007 --flow release --trail my-trail --output json"))

	require.NoError(suite.T(), err)
	require.Contains(suite.T(), combined, `"decision_attestation_id": "01DECISION"`)
}

// The evaluation cites the version it ran, which for a published policy can be
// older than the newest one, so the caller sees what decided.
func (suite *EvaluatePolicyCommandTestSuite) TestThePublishedPolicyThatRanIsReported() {
	server, _ := newFakeEvaluations(suite.T(), verdictAllowedCitingAPublishedPolicy)

	_, combined, _, _, err := executeCommandC(suite.identifierCmd(server.URL, ""))

	require.NoError(suite.T(), err)
	require.Equal(suite.T(),
		"RESULT:  ALLOWED\n"+
			"POLICY:  pr-approved, version 3 (sha256:abc123)\n",
		combined)
}

func (suite *EvaluatePolicyCommandTestSuite) TestThePublishedPolicyThatRanIsReportedInJson() {
	server, _ := newFakeEvaluations(suite.T(), verdictAllowedCitingAPublishedPolicy)

	_, combined, _, _, err := executeCommandC(suite.identifierCmd(server.URL, "--output json"))

	require.NoError(suite.T(), err)
	require.JSONEq(suite.T(), verdictAllowedCitingAPublishedPolicy, combined)
}

func (suite *EvaluatePolicyCommandTestSuite) TestAnInlinePolicyIsReportedByItsDigest() {
	server, _ := newFakeEvaluations(suite.T(), verdictDeniedCitingAnInlinePolicy)

	_, combined, _, _, err := executeCommandC(suite.cmd(server.URL, ""))
	require.NoError(suite.T(), err)
	require.Contains(suite.T(), combined, "VIOLATIONS:  change is not approved\n")
	require.Contains(suite.T(), combined, "POLICY:      sha256:abc123\n")

	_, combined, _, _, err = executeCommandC(suite.cmd(server.URL, "--output json"))
	require.NoError(suite.T(), err)
	require.JSONEq(suite.T(), verdictDeniedCitingAnInlinePolicy, combined)
}

// A server from before the evaluation cited its policy sends none.
func (suite *EvaluatePolicyCommandTestSuite) TestNoPolicyIsReportedWhereTheServerCitesNone() {
	server, _ := newFakeEvaluations(suite.T(), verdictAllowed)

	_, combined, _, _, err := executeCommandC(suite.cmd(server.URL, ""))
	require.NoError(suite.T(), err)
	require.NotContains(suite.T(), combined, "POLICY")

	_, combined, _, _, err = executeCommandC(suite.cmd(server.URL, "--output json"))
	require.NoError(suite.T(), err)
	require.NotContains(suite.T(), combined, `"policy"`)
}

// Outputs stay under result.outputs, so a rule named policy cannot pass itself
// off as the policy that ran, and is still printed.
func (suite *EvaluatePolicyCommandTestSuite) TestAnOutputNamedPolicyStaysAnOutput() {
	server, _ := newFakeEvaluations(suite.T(), verdictAllowedWithAPolicyOutput)

	_, combined, _, _, err := executeCommandC(suite.identifierCmd(server.URL, "--output json"))
	require.NoError(suite.T(), err)
	require.JSONEq(suite.T(), verdictAllowedWithAPolicyOutput, combined)

	_, combined, _, _, err = executeCommandC(suite.identifierCmd(server.URL, ""))
	require.NoError(suite.T(), err)
	require.Contains(suite.T(), combined, "POLICY:  pr-approved, version 3 (sha256:abc123)\n")
	require.NotContains(suite.T(), combined, "forged")
}

// A refusal is reported in the API's own words, whatever it refused, so the
// command needs no opinion about each one.
func (suite *EvaluatePolicyCommandTestSuite) TestARefusalIsReportedAsTheServerPutIt() {
	for _, test := range []struct {
		name    string
		status  int
		message string
	}{
		{"an unknown control", 404, "Control 'SDLC-CTRL-0007' does not exist in org 'test-org'"},
		{"an unresolvable trail", 404, "These trails do not exist in org 'test-org': my-flow/my-trail"},
		{"an archived destination", 400, "Flow named 'release' has been archived for organization 'test-org'"},
		{"an organisation without the entitlement", 403,
			"Server-side evaluation is not enabled for this organization"},
	} {
		suite.Run(test.name, func() {
			server := newRefusingServer(suite.T(), test.status,
				fmt.Sprintf(`{"message":%q}`, test.message))

			_, combined, _, _, err := executeCommandC(suite.identifierCmd(server.URL,
				"--control SDLC-CTRL-0007 --flow release --trail my-trail"))

			require.Error(suite.T(), err)
			require.Contains(suite.T(), err.Error(), test.message)
			require.Contains(suite.T(), err.Error(), fmt.Sprintf("%d", test.status))
			require.NotContains(suite.T(), combined, "RESULT")
		})
	}
}

// A policy that could not run has decided nothing: it is never a denial, and
// nothing is recorded.
func (suite *EvaluatePolicyCommandTestSuite) TestAClassifiedFailureIsNotADenial() {
	server, _ := newFakeEvaluations(suite.T(),
		`{"id":"01EVAL","status":"failed","requested_at":1.0,"recorded_at":1.0,`+
			`"error":{"kind":"compile","message":"policy.rego:4: unexpected token"}}`)

	_, combined, _, _, err := executeCommandC(suite.identifierCmd(server.URL,
		"--control SDLC-CTRL-0007 --flow release --trail my-trail --assert"))

	require.Error(suite.T(), err)
	require.Contains(suite.T(), err.Error(), "compile")
	require.Contains(suite.T(), err.Error(), "policy.rego:4: unexpected token")
	require.NotContains(suite.T(), err.Error(), "denied")
	require.NotContains(suite.T(), combined, "DENIED")
}

func (suite *EvaluatePolicyCommandTestSuite) TestADirectoryTravelsAsOneBundle() {
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(fmt.Sprintf(
		"evaluate policy --context trail=my-flow/my-trail --path testdata/policies/bundle "+
			"--host %s --org test-org --api-token test-token --max-api-retries 0", server.URL))

	require.NoError(suite.T(), err)
	files := fake.created[0]["policy"].(map[string]any)["files"].(map[string]any)
	require.Equal(suite.T(), []string{"README.md", "lib/helpers.rego", "policy.rego"}, sortedKeys(files),
		"keyed by path relative to the directory, and nothing left out by name")
	require.Contains(suite.T(), files["policy.rego"], "package policy")
	require.Contains(suite.T(), files["lib/helpers.rego"], "package lib.helpers")
}

// A policy kept at a repository's root would otherwise send its git objects
// and CI configuration, and run into the file cap.
func (suite *EvaluatePolicyCommandTestSuite) TestADirectoryLeavesItsDotDirectoriesBehind() {
	directory := suite.T().TempDir()
	for _, name := range []string{"policy.rego", ".git/HEAD", ".github/workflows/ci.yml", "lib/.hidden/x.rego"} {
		writeFile(suite.T(), filepath.Join(directory, name), "package policy\n")
	}
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(fmt.Sprintf(
		"evaluate policy --context trail=my-flow/my-trail --path %s "+
			"--host %s --org test-org --api-token test-token --max-api-retries 0", directory, server.URL))

	require.NoError(suite.T(), err)
	files := fake.created[0]["policy"].(map[string]any)["files"].(map[string]any)
	require.Equal(suite.T(), []string{"policy.rego"}, sortedKeys(files))
}

// symlink skips the test where this machine cannot make one, as Windows cannot
// without Developer Mode or elevation.
func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
}

// A directory is sent as its own files: a link out of it would send whatever
// it points at, which whoever chose the directory never chose.
func (suite *EvaluatePolicyCommandTestSuite) TestALinkLeavingTheDirectoryIsRefused() {
	for _, test := range []struct {
		name   string
		target func(outside string) string
		link   string
	}{
		{"a relative link to a file",
			func(string) string { return filepath.Join("..", "outside", "secret.env") }, "notes.txt"},
		{"an absolute link to a file",
			func(outside string) string { return filepath.Join(outside, "secret.env") }, "notes.rego"},
		{"a link to a directory",
			func(outside string) string { return filepath.Join(outside, "lib") }, "lib"},
		{"a link in a subdirectory",
			func(outside string) string { return filepath.Join(outside, "secret.env") }, filepath.Join("docs", "notes.txt")},
	} {
		suite.Run(test.name, func() {
			parent := suite.T().TempDir()
			outside, directory := filepath.Join(parent, "outside"), filepath.Join(parent, "policy")
			writeFile(suite.T(), filepath.Join(outside, "secret.env"), "TOKEN=not-for-kosli\n")
			writeFile(suite.T(), filepath.Join(outside, "lib", "helpers.rego"), "package lib\n")
			writeFile(suite.T(), filepath.Join(directory, "policy.rego"), "package policy\n")
			require.NoError(suite.T(), os.MkdirAll(filepath.Dir(filepath.Join(directory, test.link)), 0755))
			symlink(suite.T(), test.target(outside), filepath.Join(directory, test.link))
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

			_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, directory))

			require.Error(suite.T(), err)
			require.Contains(suite.T(), err.Error(), filepath.ToSlash(test.link))
			require.Contains(suite.T(), err.Error(), "cannot be followed to a file inside --path "+directory)
			require.Empty(suite.T(), fake.created, "refused here, so nothing is sent")
		})
	}
}

// A link to nothing leaves nowhere, so it is not reported as one that does.
func (suite *EvaluatePolicyCommandTestSuite) TestADanglingLinkIsNamedAsOne() {
	directory := suite.T().TempDir()
	writeFile(suite.T(), filepath.Join(directory, "policy.rego"), "package policy\n")
	symlink(suite.T(), filepath.Join("docs", "missing.md"), filepath.Join(directory, "README.md"))
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, directory))

	require.Error(suite.T(), err)
	require.Equal(suite.T(), "policy file README.md is a link to a file that does not exist", err.Error())
	require.Empty(suite.T(), fake.created)
}

func (suite *EvaluatePolicyCommandTestSuite) TestALinkStayingInsideTheDirectoryTravels() {
	directory := suite.T().TempDir()
	writeFile(suite.T(), filepath.Join(directory, "policy.rego"), "package policy\n")
	writeFile(suite.T(), filepath.Join(directory, "docs", "notes.md"), "notes\n")
	symlink(suite.T(), filepath.Join("docs", "notes.md"), filepath.Join(directory, "README.md"))
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, directory))

	require.NoError(suite.T(), err)
	files := fake.created[0]["policy"].(map[string]any)["files"].(map[string]any)
	require.Equal(suite.T(), []string{"README.md", "docs/notes.md", "policy.rego"}, sortedKeys(files))
	require.Equal(suite.T(), "notes\n", files["README.md"])
}

// The linked directory's files already travel under their own paths, and a
// second copy under the link's name would be read as a second set of modules.
func (suite *EvaluatePolicyCommandTestSuite) TestALinkToADirectoryInsideTheDirectoryIsRefusedAsOne() {
	directory := suite.T().TempDir()
	writeFile(suite.T(), filepath.Join(directory, "policy.rego"), "package policy\n")
	writeFile(suite.T(), filepath.Join(directory, "lib", "helpers.rego"), "package lib\n")
	symlink(suite.T(), "lib", filepath.Join(directory, "shared"))
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, directory))

	require.Error(suite.T(), err)
	require.Equal(suite.T(), "policy file shared is a link to a directory, which is not followed: "+
		"the directory's files are sent under their own paths", err.Error())
	require.Empty(suite.T(), fake.created)
}

// The directory is whatever --path names, so naming it through a link is the
// author's own choice of root.
func (suite *EvaluatePolicyCommandTestSuite) TestAPathThatIsALinkToADirectoryIsReadAsThatDirectory() {
	directory := suite.T().TempDir()
	writeFile(suite.T(), filepath.Join(directory, "policy.rego"), "package policy\n")
	link := filepath.Join(suite.T().TempDir(), "current")
	symlink(suite.T(), directory, link)
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, link))

	require.NoError(suite.T(), err)
	files := fake.created[0]["policy"].(map[string]any)["files"].(map[string]any)
	require.Equal(suite.T(), []string{"policy.rego"}, sortedKeys(files))
}

// One file over the limit sinks the bundle whatever else is in it, so it is
// named before the rest is read.
func (suite *EvaluatePolicyCommandTestSuite) TestAFileOverTheBundleLimitIsNamed() {
	directory := suite.T().TempDir()
	writeFile(suite.T(), filepath.Join(directory, "policy.rego"), "package policy\n")
	writeFile(suite.T(), filepath.Join(directory, "data", "big.json"), strings.Repeat("x", 1048577))
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, directory))

	require.Error(suite.T(), err)
	require.Contains(suite.T(), err.Error(), "data/big.json")
	require.Contains(suite.T(), err.Error(), "over the 1048576 byte limit")
	require.Empty(suite.T(), fake.created)
}

func (suite *EvaluatePolicyCommandTestSuite) policyCmd(host string, roots ...string) string {
	policies := ""
	for _, root := range roots {
		policies += " --path " + root
	}
	return fmt.Sprintf("evaluate policy --context trail=my-flow/my-trail%s "+
		"--host %s --org test-org --api-token test-token --max-api-retries 0", policies, host)
}

// A library is imported by its package, not its path, so it can be kept
// wherever its own repository keeps it.
func (suite *EvaluatePolicyCommandTestSuite) TestAPolicyAndALibraryTravelAsOneBundle() {
	control := suite.T().TempDir()
	writeFile(suite.T(), filepath.Join(control, "policy.rego"), "package policy\nimport data.ergo\n")
	writeFile(suite.T(), filepath.Join(control, "README.md"), "control notes\n")
	library := suite.T().TempDir()
	writeFile(suite.T(), filepath.Join(library, "ergo.rego"), "package ergo\n")
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, control, filepath.Join(library, "ergo.rego")))

	require.NoError(suite.T(), err)
	require.Len(suite.T(), fake.created, 1, "one evaluation, not one per --path")
	files := fake.created[0]["policy"].(map[string]any)["files"].(map[string]any)
	require.Equal(suite.T(), []string{"README.md", "ergo.rego", "policy.rego"}, sortedKeys(files))
	require.Equal(suite.T(), "package ergo\n", files["ergo.rego"])
}

// The evaluator reads a data file into data at its directory's path, so each
// root keeps its own layout, as with opa eval -d one -d two.
func (suite *EvaluatePolicyCommandTestSuite) TestEachRootIsKeyedRelativeToItself() {
	control := suite.T().TempDir()
	writeFile(suite.T(), filepath.Join(control, "policy.rego"), "package policy\n")
	library := suite.T().TempDir()
	writeFile(suite.T(), filepath.Join(library, "lib", "ergo.rego"), "package ergo\n")
	writeFile(suite.T(), filepath.Join(library, "controls", "x", "data.yaml"), "a: 1\n")
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, control, library))

	require.NoError(suite.T(), err)
	files := fake.created[0]["policy"].(map[string]any)["files"].(map[string]any)
	require.Equal(suite.T(), []string{"controls/x/data.yaml", "lib/ergo.rego", "policy.rego"}, sortedKeys(files))
}

// Keeping either one would change what the policy decides.
func (suite *EvaluatePolicyCommandTestSuite) TestTwoLoadedFilesUnderOneNameAreRefused() {
	for _, name := range []string{"policy.rego", "data.yaml", "data.json", "policy.ergo.yml"} {
		suite.Run(name, func() {
			first := suite.T().TempDir()
			second := suite.T().TempDir()
			writeFile(suite.T(), filepath.Join(first, "main.rego"), "package policy\n")
			writeFile(suite.T(), filepath.Join(first, name), "x\n")
			writeFile(suite.T(), filepath.Join(second, name), "y\n")
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

			_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, first, second))

			require.Error(suite.T(), err)
			require.Contains(suite.T(), err.Error(), name)
			require.Contains(suite.T(), err.Error(), "--path "+first)
			require.Contains(suite.T(), err.Error(), "--path "+second)
			require.Empty(suite.T(), fake.created, "nothing is sent")
		})
	}
}

// Two files that are only read by people cannot change the verdict, and the
// policy named first is the one whose notes a reader expects.
func (suite *EvaluatePolicyCommandTestSuite) TestTheFirstPolicyKeepsANameOnlyPeopleRead() {
	for _, name := range []string{"README.md", "policy_test.rego"} {
		suite.Run(name, func() {
			first := suite.T().TempDir()
			second := suite.T().TempDir()
			writeFile(suite.T(), filepath.Join(first, "policy.rego"), "package policy\n")
			writeFile(suite.T(), filepath.Join(first, name), "first\n")
			writeFile(suite.T(), filepath.Join(second, "ergo.rego"), "package ergo\n")
			writeFile(suite.T(), filepath.Join(second, name), "second\n")
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

			_, _, _, stderr, err := executeCommandC(suite.policyCmd(server.URL, first, second))

			require.NoError(suite.T(), err)
			files := fake.created[0]["policy"].(map[string]any)["files"].(map[string]any)
			require.Equal(suite.T(), "first\n", files[name])
			require.Contains(suite.T(), files, "ergo.rego")
			require.Contains(suite.T(), stderr, name)
			require.Contains(suite.T(), stderr, second, "the copy left behind is named")
		})
	}
}

// A script that repeats the flag means the same policy, not a clash with itself.
func (suite *EvaluatePolicyCommandTestSuite) TestARepeatedRootIsSentOnce() {
	control := suite.T().TempDir()
	writeFile(suite.T(), filepath.Join(control, "policy.rego"), "package policy\n")
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, control, control+"/", control+"/../"+filepath.Base(control)))

	require.NoError(suite.T(), err)
	files := fake.created[0]["policy"].(map[string]any)["files"].(map[string]any)
	require.Equal(suite.T(), []string{"policy.rego"}, sortedKeys(files))
}

// A root inside another sends each of its files under two names, which the
// evaluator reads as two modules declaring the same rules.
func (suite *EvaluatePolicyCommandTestSuite) TestARootInsideAnotherIsRefused() {
	control := suite.T().TempDir()
	writeFile(suite.T(), filepath.Join(control, "policy.rego"), "package policy\n")
	writeFile(suite.T(), filepath.Join(control, "lib", "x.rego"), "package lib\n")
	inner := filepath.Join(control, "lib")
	for name, roots := range map[string][]string{
		"directory after":  {control, inner},
		"directory before": {inner, control},
		"file":             {control, filepath.Join(inner, "x.rego")},
	} {
		suite.Run(name, func() {
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

			_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, roots...))

			require.Error(suite.T(), err)
			require.Contains(suite.T(), err.Error(), "--path "+roots[0])
			require.Contains(suite.T(), err.Error(), roots[1])
			require.Empty(suite.T(), fake.created, "nothing is sent")
		})
	}
}

func (suite *EvaluatePolicyCommandTestSuite) TestTheCapsCountEveryRootTogether() {
	first := suite.T().TempDir()
	second := suite.T().TempDir()
	for i := 0; i <= maxPolicyBundleFiles/2; i++ {
		writeFile(suite.T(), filepath.Join(first, fmt.Sprintf("a-%d.rego", i)), "package a\n")
		writeFile(suite.T(), filepath.Join(second, fmt.Sprintf("b-%d.rego", i)), "package b\n")
	}
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(suite.policyCmd(server.URL, first, second))

	require.Error(suite.T(), err)
	require.Contains(suite.T(), err.Error(), fmt.Sprintf("%d", maxPolicyBundleFiles))
	require.Empty(suite.T(), fake.created)
}

// The API takes at least one file.
func (suite *EvaluatePolicyCommandTestSuite) TestAnEmptyDirectoryIsRefused() {
	directory := suite.T().TempDir()
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, _, _, _, err := executeCommandC(fmt.Sprintf(
		"evaluate policy --context trail=my-flow/my-trail --path %s "+
			"--host %s --org test-org --api-token test-token --max-api-retries 0", directory, server.URL))

	require.Error(suite.T(), err)
	require.Contains(suite.T(), err.Error(), directory)
	require.Empty(suite.T(), fake.created)
}

func (suite *EvaluatePolicyCommandTestSuite) TestABundleOverTheCapsIsRefusedWithTheCapNamed() {
	for _, test := range []struct {
		name  string
		build func(string)
		says  string
	}{
		{"too many files", func(directory string) {
			for i := 0; i <= maxPolicyBundleFiles; i++ {
				require.NoError(suite.T(), os.WriteFile(
					filepath.Join(directory, fmt.Sprintf("policy-%d.rego", i)),
					[]byte("package policy\n"), 0644))
			}
		}, fmt.Sprintf("%d", maxPolicyBundleFiles)},
		{"too many bytes", func(directory string) {
			source := make([]byte, serverPolicyMaxBytes+1)
			for i := range source {
				source[i] = 'a'
			}
			require.NoError(suite.T(), os.WriteFile(
				filepath.Join(directory, "policy.rego"), source, 0644))
		}, fmt.Sprintf("%d", serverPolicyMaxBytes)},
	} {
		suite.Run(test.name, func() {
			directory := suite.T().TempDir()
			test.build(directory)
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

			_, _, _, _, err := executeCommandC(fmt.Sprintf(
				"evaluate policy --context trail=my-flow/my-trail --path %s "+
					"--host %s --org test-org --api-token test-token --max-api-retries 0",
				directory, server.URL))

			require.Error(suite.T(), err)
			require.Contains(suite.T(), err.Error(), test.says)
			require.Empty(suite.T(), fake.created, "nothing is sent")
		})
	}
}

// A policy comes from the machine that runs the command.
func (suite *EvaluatePolicyCommandTestSuite) TestARemotePolicyIsRefused() {
	for _, ref := range []string{"http://policies.example.com/pr.rego", "https://policies.example.com/pr.rego"} {
		suite.Run(ref, func() {
			server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

			_, combined, _, _, err := executeCommandC(fmt.Sprintf(
				"evaluate policy --context trail=my-flow/my-trail --path %s "+
					"--host %s --org test-org --api-token test-token --max-api-retries 0", ref, server.URL))

			require.Error(suite.T(), err)
			require.Contains(suite.T(), err.Error(), "--path")
			require.Empty(suite.T(), fake.created, "nothing is sent")
			require.NotContains(suite.T(), combined, "RESULT")
		})
	}
}

func (suite *EvaluatePolicyCommandTestSuite) TestADryRunSendsNothing() {
	server, fake := newFakeEvaluations(suite.T(), verdictAllowed)

	_, combined, _, _, err := executeCommandC(fmt.Sprintf(
		"evaluate policy --context trail=my-flow/my-trail "+
			"--path testdata/policies/allow-all.rego "+
			"--host %s --org test-org --api-token DRY_RUN --max-api-retries 0", server.URL))

	require.NoError(suite.T(), err)
	require.Empty(suite.T(), fake.created)
	require.Equal(suite.T(), 0, fake.reads, "nothing was created, so there is no verdict to wait for")
	require.NotContains(suite.T(), combined, "RESULT")
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0644))
}

func sortedKeys(files map[string]any) []string {
	keys := make([]string, 0, len(files))
	for key := range files {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// The rule is a copy of the evaluator's loader, so each case is pinned here
// to show drift from it.
func TestEvaluatorLoads(t *testing.T) {
	for name, loads := range map[string]bool{
		"policy.rego":         true,
		"lib/helpers.rego":    true,
		"policy_test.rego":    false,
		"data.json":           true,
		"data.yaml":           true,
		"a/data.yml":          true,
		"x.ergo.yaml":         true,
		"controls/x.ergo.yml": true,
		"README.md":           false,
		"notdata.json":        false,
		"requirements.yaml":   false,
		"data.json.bak":       false,
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, loads, evaluatorLoads(name))
		})
	}
}

func TestEvaluatePolicyCommandTestSuite(t *testing.T) {
	suite.Run(t, new(EvaluatePolicyCommandTestSuite))
}
