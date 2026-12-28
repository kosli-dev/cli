package main

import (
	"context"
	"io"

	"github.com/kosli-dev/cli/internal/docgen"
	"github.com/kosli-dev/cli/internal/evaluations"
	"github.com/spf13/cobra"
)

const evaluateTrailsShortDesc = `Evaluate multiple trails against a policy.`

const evaluateTrailsLongDesc = evaluateTrailsShortDesc + `
Fetch multiple trails from Kosli and evaluate them together against a Rego policy.
The trail data is passed to the policy as ` + "`input.trails`" + ` (an array), unlike
` + "`evaluate trail`" + ` which passes ` + "`input.trail`" + ` (a single object).

Use ` + "`--attestations`" + ` to enrich the input with detailed attestation data
(e.g. pull request approvers, scan results). Use ` + "`--show-input`" + ` to inspect the
full data structure available to the policy. Use ` + "`--output json`" + ` for structured output,
and ` + "`--output-rule`" + ` to add other rules of the policy, like a report, to it.` + localPolicyNetworkNote

const evaluateTrailsExample = `
# evaluate multiple trails against a policy:
kosli evaluate trails yourTrailName1 yourTrailName2 \
	--policy yourPolicyFile.rego \
	--flow yourFlowName \
	--api-token yourAPIToken \
	--org yourOrgName

# evaluate trails with attestation enrichment:
kosli evaluate trails yourTrailName1 yourTrailName2 \
	--policy yourPolicyFile.rego \
	--flow yourFlowName \
	--attestations pull-request \
	--api-token yourAPIToken \
	--org yourOrgName

# evaluate trails with JSON output and show the policy input:
kosli evaluate trails yourTrailName1 yourTrailName2 \
	--policy yourPolicyFile.rego \
	--flow yourFlowName \
	--show-input \
	--output json \
	--api-token yourAPIToken \
	--org yourOrgName

# evaluate trails with policy parameters:
kosli evaluate trails yourTrailName1 yourTrailName2 \
	--policy yourPolicyFile.rego \
	--flow yourFlowName \
	--params '{"min_approvers": 2}' \
	--api-token yourAPIToken \
	--org yourOrgName

# evaluate trails using a policy fetched from a remote URL:
kosli evaluate trails yourTrailName1 yourTrailName2 \
	--policy https://policies.example.com/trails.rego \
	--flow yourFlowName \
	--api-token yourAPIToken \
	--org yourOrgName

# evaluate trails as a decision point (print verdict, never fail the step):
kosli evaluate trails yourTrailName1 yourTrailName2 \
	--policy yourPolicyFile.rego \
	--flow yourFlowName \
	--no-assert \
	--api-token yourAPIToken \
	--org yourOrgName

# add the policy's report rule to the JSON output:
kosli evaluate trails yourTrailName1 yourTrailName2 \
	--policy yourPolicyFile.rego \
	--flow yourFlowName \
	--output-rule report \
	--output json \
	--api-token yourAPIToken \
	--org yourOrgName`

type evaluateTrailsOptions struct {
	commonEvaluateOptions
}

func newEvaluateTrailsCmd(out io.Writer) *cobra.Command {
	o := new(evaluateTrailsOptions)
	cmd := &cobra.Command{
		Annotations: map[string]string{
			betaCLIAnnotation:                 "",
			docgen.JSONOutputSourceAnnotation: docgen.JSONOutputSourceCLI,
		},
		Use:        "trails TRAIL-NAME [TRAIL-NAME...]",
		Short:      evaluateTrailsShortDesc,
		Long:       evaluateTrailsLongDesc,
		Deprecated: evaluateTrailDeprecation,
		Example:    evaluateTrailsExample,
		Args:       cobra.MinimumNArgs(1),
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

	o.addFlags(cmd, "Path or http(s):// URL of a Rego policy to evaluate against the trails.")
	o.addServerSideFlag(cmd)

	err := RequireFlags(cmd, []string{"flow", "policy"})
	if err != nil {
		logger.Error("failed to configure required flags: %v", err)
	}

	return cmd
}

func (o *evaluateTrailsOptions) run(ctx context.Context, out io.Writer, args []string) error {
	if o.serverSide {
		refs := make([]evaluations.TrailRef, 0, len(args))
		for _, trailName := range args {
			refs = append(refs, evaluations.TrailRef{Flow: o.flowName, Trail: trailName})
		}
		return evaluateServerSide(ctx, out, &o.commonEvaluateOptions, refs)
	}

	var trails []any
	for _, trailName := range args {
		trailData, err := fetchAndEnrichTrail(ctx, o.flowName, trailName, o.attestations)
		if err != nil {
			return err
		}
		trails = append(trails, trailData)
	}

	params, err := parseParams(o.params)
	if err != nil {
		return err
	}

	input := map[string]any{
		"trails": trails,
	}

	return evaluateAndPrintResult(ctx, out, o.policyRef, input, o.output, o.showInput, params, o.assertOnDeny(), o.outputRules)
}
