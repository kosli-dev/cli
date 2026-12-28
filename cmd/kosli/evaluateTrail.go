package main

import (
	"context"
	"io"

	"github.com/kosli-dev/cli/internal/docgen"
	"github.com/kosli-dev/cli/internal/evaluations"
	"github.com/spf13/cobra"
)

const evaluateTrailShortDesc = `Evaluate a trail against a policy.`

const evaluateTrailLongDesc = evaluateTrailShortDesc + `
Fetch a single trail from Kosli and evaluate it against a Rego policy.
The trail data is passed to the policy as ` + "`input.trail`" + `.

Use ` + "`--attestations`" + ` to enrich the input with detailed attestation data
(e.g. pull request approvers, scan results). Use ` + "`--show-input`" + ` to inspect the
full data structure available to the policy. Use ` + "`--output json`" + ` for structured output,
and ` + "`--output-rule`" + ` to add other rules of the policy, like a report, to it.` + localPolicyNetworkNote

const evaluateTrailExample = `
# evaluate a trail against a policy:
kosli evaluate trail yourTrailName \
	--policy yourPolicyFile.rego \
	--flow yourFlowName \
	--api-token yourAPIToken \
	--org yourOrgName

# evaluate a trail with attestation enrichment:
kosli evaluate trail yourTrailName \
	--policy yourPolicyFile.rego \
	--flow yourFlowName \
	--attestations pull-request \
	--api-token yourAPIToken \
	--org yourOrgName

# evaluate a trail and show the policy input data:
kosli evaluate trail yourTrailName \
	--policy yourPolicyFile.rego \
	--flow yourFlowName \
	--show-input \
	--output json \
	--api-token yourAPIToken \
	--org yourOrgName

# evaluate a trail with policy parameters (inline JSON):
kosli evaluate trail yourTrailName \
	--policy yourPolicyFile.rego \
	--flow yourFlowName \
	--params '{"min_approvers": 2}' \
	--api-token yourAPIToken \
	--org yourOrgName

# evaluate a trail with policy parameters from a file:
kosli evaluate trail yourTrailName \
	--policy yourPolicyFile.rego \
	--flow yourFlowName \
	--params @params.json \
	--api-token yourAPIToken \
	--org yourOrgName

# evaluate a trail using a policy fetched from a remote URL:
kosli evaluate trail yourTrailName \
	--policy https://policies.example.com/trail.rego \
	--flow yourFlowName \
	--api-token yourAPIToken \
	--org yourOrgName

# evaluate a trail as a decision point (print verdict, never fail the step):
kosli evaluate trail yourTrailName \
	--policy yourPolicyFile.rego \
	--flow yourFlowName \
	--no-assert \
	--api-token yourAPIToken \
	--org yourOrgName

# add the policy's report rule to the JSON output:
kosli evaluate trail yourTrailName \
	--policy yourPolicyFile.rego \
	--flow yourFlowName \
	--output-rule report \
	--output json \
	--api-token yourAPIToken \
	--org yourOrgName`

type evaluateTrailOptions struct {
	commonEvaluateOptions
}

func newEvaluateTrailCmd(out io.Writer) *cobra.Command {
	o := new(evaluateTrailOptions)
	cmd := &cobra.Command{
		Annotations: map[string]string{
			betaCLIAnnotation:                 "",
			docgen.JSONOutputSourceAnnotation: docgen.JSONOutputSourceCLI,
		},
		Use:        "trail TRAIL-NAME",
		Short:      evaluateTrailShortDesc,
		Long:       evaluateTrailLongDesc,
		Deprecated: evaluateTrailDeprecation,
		Example:    evaluateTrailExample,
		Args:       cobra.ExactArgs(1),
		PreRunE: func(cmd *cobra.Command, args []string) error {
			err := RequireGlobalFlags(global, []string{"Org", "ApiToken"})
			if err != nil {
				return errorBeforePrintingUsageUnlessLogin(cmd, err)
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return o.run(cmd.Context(), out, args)
		},
	}

	o.addFlags(cmd, "Path or http(s):// URL of a Rego policy to evaluate against the trail.")
	o.addServerSideFlag(cmd)

	err := RequireFlags(cmd, []string{"flow", "policy"})
	if err != nil {
		logger.Error("failed to configure required flags: %v", err)
	}

	return cmd
}

func (o *evaluateTrailOptions) run(ctx context.Context, out io.Writer, args []string) error {
	if o.serverSide {
		return evaluateServerSide(ctx, out, &o.commonEvaluateOptions,
			[]evaluations.TrailRef{{Flow: o.flowName, Trail: args[0]}})
	}

	trailData, err := fetchAndEnrichTrail(ctx, o.flowName, args[0], o.attestations)
	if err != nil {
		return err
	}

	params, err := parseParams(o.params)
	if err != nil {
		return err
	}

	input := map[string]any{
		"trail": trailData,
	}

	return evaluateAndPrintResult(ctx, out, o.policyRef, input, o.output, o.showInput, params, o.assertOnDeny(), o.outputRules)
}
