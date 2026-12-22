package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/kosli-dev/cli/internal/digest"
	"github.com/kosli-dev/cli/internal/docgen"
	"github.com/kosli-dev/cli/internal/evaluations"
	"github.com/kosli-dev/cli/internal/output"
	"github.com/spf13/cobra"
)

const evaluatePolicyShortDesc = `Evaluate a policy against a trail in Kosli.`

const evaluatePolicyLongDesc = evaluatePolicyShortDesc + `
The policy is evaluated where the trail is stored, against the trail as Kosli
recorded it, and the verdict is printed here.

Name what to evaluate with ` + "`--context trail=<flow>/<trail>`" + `, repeated once per
trail. Trails named in one command are all evaluated at the same instant.

Name the policy with one of:
  - ` + "`--identifier`" + `: a rego policy published to Kosli. Its current version, the
    highest-numbered valid one, is evaluated, and the evaluation cites that version.
    Append ` + "`@v<n>`" + `, as in ` + "`pr-approved@v2`" + `, to evaluate version n instead, which
    must be valid; publishing a newer version does not change what it runs.
  - ` + "`--path`" + `: the policy's files on this machine, sent with the evaluation.

` + "`--path`" + ` takes a Rego file or a directory, and can be given more than once,
so a policy and a shared library are sent together from wherever each is kept.
Every ` + "`--path`" + ` joins one bundle. A file is keyed by its own name, and a file
in a directory by its path relative to that directory. Files in dot-directories,
such as ` + "`.git`" + `, are left out; every other file travels, so notes such as
` + "`README.md`" + ` stay with the policy. Only the directory's own files travel: a
link that leads outside it is refused, as is anything that is not a regular file.

The same holds for the ` + "`--path`" + ` itself. A ` + "`--path`" + ` inside a git repository,
or else below the directory the command runs in, is refused when a link along
it leads outside that repository or directory. A ` + "`--path`" + ` anywhere else is
refused when a link leads it outside the directory it is in. For a refused
` + "`--path`" + `, give the path the link leads to instead.

Of what travels, the evaluator loads only:
  - Rego modules: ` + "`*.rego`" + `, other than tests (` + "`*_test.rego`" + `). Modules import
    each other by package, so where each file sits does not matter.
  - Data files: ` + "`data.json`" + `, ` + "`data.yaml`" + `, ` + "`data.yml`" + `, ` + "`*.ergo.yaml`" + ` and
    ` + "`*.ergo.yml`" + `. Each is read into ` + "`data`" + ` at its directory's path in the
    bundle, so ` + "`controls/x/data.yaml`" + ` becomes ` + "`data.controls.x`" + `. A data file
    cannot write ` + "`data.params`" + `, which belongs to ` + "`--params`" + `.
Every other file is carried but not read.

Two loaded files under one name are refused, naming both. For any other file the
first ` + "`--path`" + ` given wins, and the copy left behind is named on stderr.

The policy package is the one that declares ` + "`allow`" + `; every other package is a
library. Where several packages declare ` + "`allow`" + `, annotate an entrypoint in exactly
one of them to say which is the policy. In the policy package:
  - ` + "`allow`" + ` is always evaluated, whether annotated or not. It must be a boolean
    for every input, so give it a default (` + "`default allow := false`" + `): an undefined
    ` + "`allow`" + ` fails the evaluation rather than denying.
  - Every rule annotated with ` + "`# METADATA`" + ` and ` + "`# entrypoint: true`" + ` is evaluated
    too, and returned under its rule name in ` + "`result.outputs`" + `, such as
    ` + "`violations`" + ` or ` + "`report`" + `. A rule undefined for this input is left out.
  - Every other rule is evaluated only as far as those rules need it.
An entrypoint annotated outside the policy package, or on a function, is refused.

Pass ` + "`--control`" + ` to record the outcome as a decision against that control, in the
` + "`--flow`" + ` and ` + "`--trail`" + ` given. The decision is recorded where the policy runs, so
the verdict is never asserted from here. Without ` + "`--control`" + ` nothing is recorded.
Only a published policy can record a decision, so ` + "`--control`" + ` needs ` + "`--identifier`" + `.

Use ` + "`--params`" + ` to pass values the policy reads as ` + "`data.params`" + `. For a
published policy, they must match the params schema of the version evaluated.
Pass ` + "`--assert`" + ` to exit with a non-zero status when the policy denies.
The policy that ran is printed with the verdict: a published policy by its
identifier, version and digest, and an inline one by its digest.
Use ` + "`--output json`" + ` to print the evaluation as Kosli returns it.`

const evaluatePolicyExample = `
# evaluate a policy against a trail:
kosli evaluate policy \
	--context trail=yourFlowName/yourTrailName \
	--path yourPolicyFile.rego \
	--api-token yourAPIToken \
	--org yourOrgName

# evaluate the current version of a published rego policy against a trail:
kosli evaluate policy \
	--context trail=yourFlowName/yourTrailName \
	--identifier yourPolicyIdentifier \
	--api-token yourAPIToken \
	--org yourOrgName

# evaluate version 2 of a published rego policy, whatever its current version:
kosli evaluate policy \
	--context trail=yourFlowName/yourTrailName \
	--identifier yourPolicyIdentifier@v2 \
	--api-token yourAPIToken \
	--org yourOrgName

# evaluate a policy directory with a shared library kept elsewhere:
kosli evaluate policy \
	--context trail=yourFlowName/yourTrailName \
	--path yourPolicyDirectory \
	--path path/to/ergo/ergo.rego \
	--api-token yourAPIToken \
	--org yourOrgName

# evaluate several trails at one instant:
kosli evaluate policy \
	--context trail=yourFlowName/yourTrailName \
	--context trail=anotherFlowName/anotherTrailName \
	--path yourPolicyFile.rego \
	--api-token yourAPIToken \
	--org yourOrgName

# evaluate a policy with parameters (inline JSON or @file.json):
kosli evaluate policy \
	--context trail=yourFlowName/yourTrailName \
	--path yourPolicyFile.rego \
	--params '{"protected_branch": "master"}' \
	--api-token yourAPIToken \
	--org yourOrgName

# evaluate a published policy and record the outcome as a decision:
kosli evaluate policy \
	--context trail=yourFlowName/yourTrailName \
	--identifier yourPolicyIdentifier \
	--control yourControlIdentifier \
	--flow yourFlowName \
	--trail yourTrailName \
	--fingerprint yourArtifactFingerprint \
	--api-token yourAPIToken \
	--org yourOrgName

# evaluate a policy and fail the step when it denies:
kosli evaluate policy \
	--context trail=yourFlowName/yourTrailName \
	--path yourPolicyFile.rego \
	--assert \
	--api-token yourAPIToken \
	--org yourOrgName`

type evaluatePolicyOptions struct {
	contexts    []string
	identifier  string
	paths       []string
	oldPolicies []string
	params      string
	output      string
	assert      bool
	control     string
	flowName    string
	trailName   string
	name        string
	fingerprint string
}

func newEvaluatePolicyCmd(out io.Writer) *cobra.Command {
	o := new(evaluatePolicyOptions)
	cmd := &cobra.Command{
		Annotations: map[string]string{
			docgen.JSONOutputSourceAnnotation: docgen.JSONOutputSourceCLI,
		},
		Use:     "policy",
		Short:   evaluatePolicyShortDesc,
		Long:    evaluatePolicyLongDesc,
		Example: evaluatePolicyExample,
		Args:    cobra.NoArgs,
		PreRunE: func(cmd *cobra.Command, args []string) error {
			err := RequireGlobalFlags(global, []string{"Org", "ApiToken"})
			if err != nil {
				return errorBeforePrintingUsageUnlessLogin(cmd, err)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return o.run(cmd.Context(), out)
		},
	}

	cmd.Flags().StringArrayVar(&o.contexts, "context", []string{}, policyContextFlag)
	cmd.Flags().StringVar(&o.identifier, "identifier", "", "Identifier of a rego policy published to Kosli. Its current version is evaluated, or version n given as <identifier>@v<n>.")
	cmd.Flags().StringArrayVarP(&o.paths, "path", "p", []string{}, "Path of a Rego policy file, or of a directory sent as one bundle. Repeat it to send a policy with libraries kept elsewhere.")
	// Kept one release because sdlc-policies runs the latest CLI and passes --policy.
	cmd.Flags().StringArrayVar(&o.oldPolicies, "policy", []string{}, "Deprecated alias of --path.")
	cmd.Flags().StringVar(&o.params, "params", "", policyParamsFlag)
	cmd.Flags().StringVarP(&o.output, "output", "o", "table", outputFlag)
	cmd.Flags().BoolVar(&o.assert, "assert", false, policyAssertFlag)
	cmd.Flags().StringVar(&o.control, "control", "", policyControlFlag)
	cmd.Flags().StringVarP(&o.flowName, "flow", "f", "", policyDecisionFlowFlag)
	cmd.Flags().StringVar(&o.trailName, "trail", "", policyDecisionTrailFlag)
	cmd.Flags().StringVar(&o.name, "name", "", policyDecisionNameFlag)
	cmd.Flags().StringVar(&o.fingerprint, "fingerprint", "", policyDecisionFingerprintFlag)

	err := RequireFlags(cmd, []string{"context"})
	if err != nil {
		logger.Error("failed to configure required flags: %v", err)
	}
	err = DeprecateFlags(cmd, map[string]string{"policy": "use --path instead"})
	if err != nil {
		logger.Error("failed to deprecate flags: %v", err)
	}

	return cmd
}

func (o *evaluatePolicyOptions) run(ctx context.Context, out io.Writer) error {
	// Fetching a policy from a URL is on its way out, so this command does not
	// offer it, though the older evaluate commands still do.
	policyRefs := append(append([]string{}, o.paths...), o.oldPolicies...)
	// Checked on resolved values, so a KOSLI_IDENTIFIER exported by a pipeline
	// is refused next to --path rather than quietly winning or losing.
	if o.identifier != "" && len(policyRefs) > 0 {
		return fmt.Errorf("only one of --identifier or --path can be given")
	}
	if o.identifier == "" && len(policyRefs) == 0 {
		return fmt.Errorf("one of --identifier or --path is required")
	}
	identifier, version, err := policyReference(o.identifier)
	if err != nil {
		return err
	}
	for _, ref := range policyRefs {
		if isRemotePolicyRef(ref) {
			return fmt.Errorf("--path takes a file or a directory on this machine, not a URL")
		}
	}
	// Publishing is admin-only and validated, so files from here would let
	// whoever records a decision also write the policy behind it.
	if o.control != "" && len(policyRefs) > 0 {
		return fmt.Errorf("a decision can only be recorded from a published policy: " +
			"publish it with 'kosli publish rego-policy', then evaluate it with --identifier")
	}

	// Refused before the request: a format refused where it is printed would
	// leave a decision recorded, and a rerun would record a second.
	if _, known := evaluatePolicyOutputs[o.output]; !known {
		return fmt.Errorf("unsupported output format: %s. Valid formats are: [table, json]", o.output)
	}

	trails, err := parseTrailContexts(o.contexts)
	if err != nil {
		return err
	}

	decision, err := o.decision()
	if err != nil {
		return err
	}

	evaluation, err := awaitServerEvaluation(ctx, serverEvaluation{
		identifier: identifier,
		version:    version,
		policyRefs: policyRefs,
		params:     o.params,
		trails:     trails,
		decision:   decision,
	})
	if err != nil || evaluation == nil {
		return err
	}
	return printEvaluation(out, evaluation, o.output, o.assert)
}

// policyReference splits --identifier into the policy's identifier and the
// version it pins, 0 for none. An identifier cannot contain '@', so the first
// one starts the version.
func policyReference(value string) (string, int64, error) {
	identifier, suffix, pinned := strings.Cut(value, "@")
	if !pinned {
		return value, 0, nil
	}
	digits, prefixed := strings.CutPrefix(suffix, "v")
	version, err := strconv.ParseInt(digits, 10, 64)
	// Compared back to its digits, so "+2" and "02" are refused too.
	if identifier == "" || !prefixed || err != nil || version < 1 ||
		strconv.FormatInt(version, 10) != digits {
		return "", 0, fmt.Errorf(
			"invalid policy reference '%s': expected <identifier> or <identifier>@v<n>", value)
	}
	return identifier, version, nil
}

// printEvaluation echoes the evaluation as the server gave it, so the policy's
// outputs stay under result.outputs and cannot clash with the fields beside
// them. The table is a summary of it.
func printEvaluation(out io.Writer, evaluation *evaluations.Evaluation, format string, assertOnDeny bool) error {
	if format == "json" {
		if err := output.PrintJson(evaluation.Raw, out, 0); err != nil {
			return err
		}
		if assertOnDeny && !evaluation.Result.Allow {
			return fmt.Errorf("policy denied")
		}
		return nil
	}

	verdict := serverVerdict(evaluation.Result)
	summary := map[string]any{"allow": verdict.Allow, "violations": violationsOrEmpty(verdict.Violations)}
	if violations, ok := verdict.Outputs["violations"]; ok {
		summary["violations"] = violations
	}
	if evaluation.Policy != nil {
		summary["policy"] = evaluation.Policy
	}
	if evaluation.DecisionAttestationID != "" {
		summary["decision_attestation_id"] = evaluation.DecisionAttestationID
	}
	raw, err := json.Marshal(summary)
	if err != nil {
		return err
	}
	return printEvaluateResultAsTableFn(assertOnDeny)(string(raw), out, 0)
}

// decision resolves where the outcome is recorded, or nil where none was
// asked for. The flags are read as resolved values rather than as flags the
// caller typed, so KOSLI_FLOW and KOSLI_TRAIL satisfy the destination too.
func (o *evaluatePolicyOptions) decision() (*evaluations.Decision, error) {
	if o.control == "" {
		// Accepting these silently would look like a decision was recorded.
		if given := namedDecisionFlags(o.name, o.fingerprint); given != "" {
			return nil, fmt.Errorf("%s records a decision, so it needs --control", given)
		}
		// --flow and --trail are not refused with them: a pipeline sets those
		// for every command it runs, and without a control they name nothing.
		return nil, nil
	}

	var missing []string
	if o.flowName == "" {
		missing = append(missing, "--flow")
	}
	if o.trailName == "" {
		missing = append(missing, "--trail")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf(
			"a decision is recorded in a trail, so --control needs %s "+
				"(set as flags, or as KOSLI_FLOW and KOSLI_TRAIL)",
			strings.Join(missing, " and "))
	}

	// A malformed fingerprint is ours to catch; one that names no artifact is
	// the API's.
	if o.fingerprint != "" {
		if err := digest.ValidateDigest(o.fingerprint); err != nil {
			return nil, err
		}
	}

	name := o.name
	if name == "" {
		name = o.control + "-decision"
	}

	return &evaluations.Decision{
		Control:     o.control,
		Name:        name,
		Flow:        o.flowName,
		Trail:       o.trailName,
		Fingerprint: o.fingerprint,
	}, nil
}

var evaluatePolicyOutputs = map[string]bool{"table": true, "json": true}

// namedDecisionFlags names the decision flags that were given, so a refusal
// speaks of what was typed.
func namedDecisionFlags(name, fingerprint string) string {
	var given []string
	if name != "" {
		given = append(given, "--name")
	}
	if fingerprint != "" {
		given = append(given, "--fingerprint")
	}
	return strings.Join(given, " and ")
}

// parseTrailContexts reads the --context values as trail references, keeping
// the order they were given in. `trail` is the only kind of context there is
// today; the key is spelled out so another kind can be added without a second
// flag.
func parseTrailContexts(values []string) ([]evaluations.TrailRef, error) {
	trails := make([]evaluations.TrailRef, 0, len(values))
	for _, value := range values {
		kind, reference, found := strings.Cut(value, "=")
		if !found || kind != "trail" {
			return nil, fmt.Errorf("--context %q is not a context this command knows; "+
				"expected trail=<flow>/<trail>", value)
		}
		flow, trail, found := strings.Cut(reference, "/")
		if !found || flow == "" || trail == "" || strings.Contains(trail, "/") {
			return nil, fmt.Errorf("--context %q does not name a trail; "+
				"expected trail=<flow>/<trail>", value)
		}
		trails = append(trails, evaluations.TrailRef{Flow: flow, Trail: trail})
	}
	return trails, nil
}
