package main

import (
	"context"
	"fmt"
	"io"

	azUtils "github.com/kosli-dev/cli/internal/azure"
	"github.com/spf13/cobra"
)

type assertPullRequestAzureOptions struct {
	azureConfig *azUtils.AzureConfig
	commit      string
}

const assertPRAzureShortDesc = `Assert an Azure DevOps pull request for a git commit exists.  `

const assertPRAzureLongDesc = assertPRAzureShortDesc + `
The command exits with non-zero exit code 
if no pull requests were found for the commit.
` + assertPRNoRepoDesc

const assertPRAzureExample = `
kosli assert pullrequest azure \
	--azure-token yourAzureToken \
	--azure-org-url yourAzureOrgUrl \
	--commit yourGitCommit \
	--project yourAzureDevopsProject \
	--repository yourAzureDevOpsGitRepository
`

func newAssertPullRequestAzureCmd(out io.Writer) *cobra.Command {
	o := new(assertPullRequestAzureOptions)
	azureFlagsValues := new(azUtils.AzureFlagsTempValueHolder)
	cmd := &cobra.Command{
		Use:     "azure",
		Aliases: []string{"az"},
		Short:   assertPRAzureShortDesc,
		Long:    assertPRAzureLongDesc,
		Example: assertPRAzureExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			o.azureConfig = azUtils.NewAzureConfig(azureFlagsValues.Token,
				azureFlagsValues.OrgUrl, azureFlagsValues.Project, azureFlagsValues.Repository)
			return o.run(cmd.Context(), args)
		},
	}

	ci := WhichCI()
	addAzureFlags(cmd, azureFlagsValues, ci)
	cmd.Flags().StringVar(&o.commit, "commit", DefaultValueForCommit(ci, true), commitPREvidenceFlag)
	addDryRunFlag(cmd)

	err := RequireFlags(cmd, []string{"azure-token", "azure-org-url", "project", "commit", "repository"})
	if err != nil {
		logger.Error("failed to configure required flags: %v", err)
	}

	return cmd
}

func (o *assertPullRequestAzureOptions) run(ctx context.Context, args []string) error {
	pullRequestsEvidence, err := o.azureConfig.PREvidenceForCommitV1(ctx, o.commit)
	if err != nil {
		return err
	}
	if len(pullRequestsEvidence) == 0 {
		return fmt.Errorf("assert failed: found no pull request(s) in Azure DevOps for commit: %s", o.commit)
	}
	logger.Info("found [%d] pull request(s) in Azure DevOps for commit: %s", len(pullRequestsEvidence), o.commit)
	return nil
}
