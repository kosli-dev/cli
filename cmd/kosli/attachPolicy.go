package main

import (
	"context"
	"io"
	"net/http"
	"net/url"

	"github.com/kosli-dev/cli/internal/requests"
	"github.com/spf13/cobra"
)

type AttachPolicyPayload struct {
	PolicyNames []string `json:"policy_names"`
}

type attachPolicyOptions struct {
	payload      AttachPolicyPayload
	environments []string
}

const attachPolicyShortDesc = `Attach a policy to one or more Kosli environments.  `

const attachPolicyExample = `
# attach a previously created policy to multiple environment:
kosli attach-policy yourPolicyName \
	--environment yourFirstEnvironmentName \
	--environment yourSecondEnvironmentName \
	--api-token yourAPIToken \
	--org yourOrgName
`

func newAttachPolicyCmd(out io.Writer) *cobra.Command {
	o := new(attachPolicyOptions)
	cmd := &cobra.Command{
		Use:     "attach-policy POLICY-NAME",
		Short:   attachPolicyShortDesc,
		Long:    attachPolicyShortDesc,
		Example: attachPolicyExample,
		Args:    cobra.ExactArgs(1),
		PreRunE: func(cmd *cobra.Command, args []string) error {
			err := RequireGlobalFlags(global, []string{"Org", "ApiToken"})
			if err != nil {
				return errorBeforePrintingUsageUnlessLogin(cmd, err)
			}

			return nil

		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return o.run(cmd.Context(), args)
		},
	}

	cmd.Flags().StringSliceVarP(&o.environments, "environment", "e", []string{}, attachPolicyEnvFlag)
	addDryRunFlag(cmd)

	err := RequireFlags(cmd, []string{"environment"})
	if err != nil {
		logger.Error("failed to configure required flags: %v", err)
	}

	return cmd
}

func (o *attachPolicyOptions) run(ctx context.Context, args []string) error {
	var err error
	for _, env := range o.environments {
		url, err := url.JoinPath(global.Host, "api/v2/environments", global.Org, env, "policies")
		if err != nil {
			return err
		}
		o.payload.PolicyNames = []string{args[0]}
		reqParams := &requests.RequestParams{
			Context: ctx,
			Method:  http.MethodPost,
			URL:     url,
			Payload: o.payload,
			DryRun:  global.DryRun,
			Token:   global.ApiToken,
		}
		_, err = kosliClient.Do(reqParams)
		if err != nil {
			break
		}
	}
	if err == nil && !global.DryRun {
		logger.Info("policy '%s' is attached to environments: %s", args[0], o.environments)
	}
	return err
}
