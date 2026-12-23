package main

import (
	"context"
	"fmt"
	"io"

	"github.com/kosli-dev/cli/internal/azure"
	"github.com/kosli-dev/cli/internal/filters"
	"github.com/spf13/cobra"
)

const snapshotAzureAppsShortDesc = `Report a snapshot of running Azure web apps and function apps in an Azure resource group to Kosli.  `

const snapshotAzureAppsLongDesc = snapshotAzureAppsShortDesc + `
The reported data includes Azure app names, container image digests and creation timestamps.

For Azure Function apps or Web apps which uses zip deployment the fingerprint is calculated based on the
content of the zip file. This is the same as unzipping the file and then running ^kosli fingerprint -t dir yourDirName^.
When doing zip deployment the WEBSITE_RUN_FROM_PACKAGE must NOT be set to 1. This will cause the azure
API calls to not return the content of what is running on the server and fingerprint calculations
will not match. See
https://learn.microsoft.com/en-us/azure/azure-functions/functions-app-settings#website_run_from_package

For zip-deployed apps, the fingerprint respects a ^.kosli_ignore^ file at the root of the deployed package.
The package is extracted into a temporary directory. An entry whose name would resolve outside that directory
(for example one containing a ^..^ segment) is never written; instead the whole snapshot fails and no app in
the environment is reported until the offending app is redeployed without that entry, or left out with ^--exclude^.

Skip the filtering flags to report every running app in the resource group. Use ^--include^ and/or
^--include-regex^ to report only a subset by name, OR ^--exclude^ and/or ^--exclude-regex^ to leave apps
out; include and exclude are mutually exclusive. Filtering happens before any app is fingerprinted, so a
filtered-out app is never downloaded and cannot fail the snapshot: exclude a zip-deployed app when the
credentials cannot download its package. Filters are case-sensitive.

With ^--digests-source acr^, the registry is taken from each app's own container configuration. Azure
credentials are only ever sent to an Azure Container Registry login server. An app whose image comes
from any other registry is read without credentials, which works for a public image but not a private
one; report those apps with ^--digests-source logs^ instead.

With ^--digests-source logs^, the digest is read from each app's docker log: the image the platform records
running when it last started the container. That log also carries the container's own output, so a
compromised container could try to misreport its image. Lines the container writes are ignored, but the
registry is the stronger source; a warning is printed whenever this mode is used, and an app whose log holds
no platform-written digest is reported without a fingerprint and named in a warning.

^--azure-cloud^ selects the Azure public cloud, Azure China or Azure Government. ^--azure-authority-host^ and
^--azure-resource-manager-url^ replace that cloud's Microsoft Entra ID authority and Resource Manager endpoint, for a
private cloud or a stand-in; tokens are still requested for the chosen cloud's Resource Manager audience. Both must
be https URLs.

Each zip-deployed app's package is downloaded, with an Azure token, from the Kudu host its site lists. That host must
be the app's own SCM host in the chosen cloud, ^<app>.scm.azurewebsites.net^ or ^<app>-<hash>.scm.<region>.azurewebsites.net^
in the public cloud, unless ^--azure-resource-manager-url^ is set.

^--dry-run^ suppresses only the request to Kosli. Azure discovery and registry lookups still run.
` + kosliIgnoreDescNoExclude + azureAuthDesc

const snapshotAzureAppsExample = `
# Use Azure Container Registry to get the digests for artifacts in a snapshot
kosli snapshot azure yourEnvironmentName \
	--azure-client-id yourAzureClientID \
	--azure-client-secret yourAzureClientSecret \
	--azure-tenant-id yourAzureTenantID \
	--azure-subscription-id yourAzureSubscriptionID \
	--azure-resource-group-name yourAzureResourceGroupName \
	--digests-source acr \
	--api-token yourAPIToken \
	--org yourOrgName

# Use Docker logs of Azure apps to get the digests for artifacts in a snapshot
kosli snapshot azure yourEnvironmentName \
	--azure-client-id yourAzureClientID \
	--azure-client-secret yourAzureClientSecret \
	--azure-tenant-id yourAzureTenantID \
	--azure-subscription-id yourAzureSubscriptionID \
	--azure-resource-group-name yourAzureResourceGroupName \
	--digests-source logs \
	--api-token yourAPIToken \
	--org yourOrgName

# Report a snapshot from Azure Government
kosli snapshot azure yourEnvironmentName \
	--azure-client-id yourAzureClientID \
	--azure-client-secret yourAzureClientSecret \
	--azure-tenant-id yourAzureTenantID \
	--azure-subscription-id yourAzureSubscriptionID \
	--azure-resource-group-name yourAzureResourceGroupName \
	--azure-cloud usgov \
	--api-token yourAPIToken \
	--org yourOrgName

# Report every app except a zip-deployed function app and any app whose name starts with "staging-"
kosli snapshot azure yourEnvironmentName \
	--azure-client-id yourAzureClientID \
	--azure-client-secret yourAzureClientSecret \
	--azure-tenant-id yourAzureTenantID \
	--azure-subscription-id yourAzureSubscriptionID \
	--azure-resource-group-name yourAzureResourceGroupName \
	--exclude yourZipFunctionApp \
	--exclude-regex "^staging-" \
	--api-token yourAPIToken \
	--org yourOrgName

# Report digest of an Azure Function app
kosli snapshot azure yourEnvironmentName \
	--azure-client-id yourAzureClientID \
	--azure-client-secret yourAzureClientSecret \
	--azure-tenant-id yourAzureTenantID \
	--azure-subscription-id yourAzureSubscriptionID \
	--azure-resource-group-name yourAzureResourceGroupName \
	--api-token yourAPIToken \
	--org yourOrgName
`

// getAzureAppsData lets tests supply the apps, which otherwise need an Azure account.
// It is a method expression, so the credentials come first and the context second.
var getAzureAppsData = (*azure.AzureStaticCredentials).GetAzureAppsData

type snapshotAzureAppsOptions struct {
	azureStaticCredentials *azure.AzureStaticCredentials
	appsFilter             *filters.ResourceFilterOptions
	generic                bool
}

func newSnapshotAzureAppsCmd(out io.Writer) *cobra.Command {
	o := new(snapshotAzureAppsOptions)
	o.azureStaticCredentials = new(azure.AzureStaticCredentials)
	o.appsFilter = new(filters.ResourceFilterOptions)
	cmd := &cobra.Command{
		Use:     "azure ENVIRONMENT-NAME",
		Short:   snapshotAzureAppsShortDesc,
		Long:    snapshotAzureAppsLongDesc,
		Example: snapshotAzureAppsExample,
		Args:    cobra.ExactArgs(1),
		PreRunE: func(cmd *cobra.Command, args []string) error {
			err := RequireGlobalFlags(global, []string{"Org", "ApiToken"})
			if err != nil {
				return errorBeforePrintingUsageUnlessLogin(cmd, err)
			}

			for _, pair := range [][]string{
				{"include", "exclude"},
				{"include", "exclude-regex"},
				{"include-regex", "exclude"},
				{"include-regex", "exclude-regex"},
			} {
				if err := MuXRequiredFlags(cmd, pair, false); err != nil {
					return err
				}
			}
			if err := o.appsFilter.Validate(); err != nil {
				return err
			}

			if o.azureStaticCredentials.DigestsSource != "acr" && o.azureStaticCredentials.DigestsSource != "logs" {
				return fmt.Errorf("invalid value for --digests-source flag. Valid values are 'acr' and 'logs'")
			}

			if _, err := o.azureStaticCredentials.CloudConfiguration(); err != nil {
				return err
			}

			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return o.run(cmd.Context(), args)
		},
	}

	cmd.Flags().StringVar(&o.azureStaticCredentials.ClientId, "azure-client-id", "", azureClientIdFlag)
	cmd.Flags().StringVar(&o.azureStaticCredentials.ClientSecret, "azure-client-secret", "", azureClientSecretFlag)
	cmd.Flags().StringVar(&o.azureStaticCredentials.TenantId, "azure-tenant-id", "", azureTenantIdFlag)
	cmd.Flags().StringVar(&o.azureStaticCredentials.SubscriptionId, "azure-subscription-id", "", azureSubscriptionIdFlag)
	cmd.Flags().StringVar(&o.azureStaticCredentials.ResourceGroupName, "azure-resource-group-name", "", azureResourceGroupNameFlag)
	cmd.Flags().BoolVar(&o.azureStaticCredentials.DownloadLogsAsZip, "zip", false, "Download logs from Azure as zip files")
	cmd.Flags().StringVar(&o.azureStaticCredentials.DigestsSource, "digests-source", "acr", azureDigestsSourceFlag)
	cmd.Flags().StringVar(&o.azureStaticCredentials.Cloud, "azure-cloud", "public", azureCloudFlag)
	cmd.Flags().StringVar(&o.azureStaticCredentials.AuthorityHost, "azure-authority-host", "", azureAuthorityHostFlag)
	cmd.Flags().StringVar(&o.azureStaticCredentials.ResourceManagerURL, "azure-resource-manager-url", "", azureResourceManagerURLFlag)
	cmd.Flags().StringSliceVar(&o.appsFilter.IncludeNames, "include", []string{}, azureIncludeFlag)
	cmd.Flags().StringSliceVar(&o.appsFilter.IncludeNamesRegex, "include-regex", []string{}, azureIncludeRegexFlag)
	cmd.Flags().StringSliceVar(&o.appsFilter.ExcludeNames, "exclude", []string{}, azureExcludeFlag)
	cmd.Flags().StringSliceVar(&o.appsFilter.ExcludeNamesRegex, "exclude-regex", []string{}, azureExcludeRegexFlag)
	addGenericFlag(cmd, &o.generic)
	addDryRunFlag(cmd)

	err := RequireFlags(cmd, []string{
		"azure-client-id", "azure-client-secret",
		"azure-tenant-id", "azure-subscription-id", "azure-resource-group-name",
	})
	if err != nil {
		logger.Error("failed to configure required flags: %v", err)
	}

	return cmd
}

func (o *snapshotAzureAppsOptions) run(ctx context.Context, args []string) error {
	if o.generic {
		return o.runGeneric(ctx, args)
	}
	envName := args[0]
	return newSnapshotReporter().report(ctx, envName, "azure-apps", func() (any, string, error) {
		webAppsData, err := getAzureAppsData(o.azureStaticCredentials, ctx, o.appsFilter.Compile(), logger)
		if err != nil {
			return nil, "", err
		}
		reported := fmt.Sprintf("%d azure apps were reported to environment %s", len(webAppsData), envName)
		return &azure.AzureAppsRequest{Artifacts: webAppsData}, reported, nil
	})
}
