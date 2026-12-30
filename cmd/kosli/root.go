package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kosli-dev/cli/internal/docgen"
	"github.com/kosli-dev/cli/internal/requests"
	"github.com/kosli-dev/cli/internal/security"
	"github.com/kosli-dev/cli/internal/version"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

const betaCLIAnnotation = "betaCLI"

const deprecatedCommandMsg = "this command is deprecated and will be removed in a future release."

var globalUsage = `The Kosli CLI.

Environment variables:
You can set any flag from an environment variable by capitalizing it in snake case and adding the KOSLI_ prefix.
For example, to set --api-token from an environment variable, you can export KOSLI_API_TOKEN=YOUR_API_TOKEN.

Setting the API token to DRY_RUN sets the --dry-run flag.
`

const (
	defaultMaxAPIRetries = 3
	// The name of our config file, without the file extension because viper supports many different config file languages.
	defaultConfigFilename = ".kosli.yml"

	// The default Kosli app host URL.
	defaultHost = "https://app.kosli.com"

	// The environment variable prefix of all environment variables bound to our command line flags.
	// For example, --namespace is bound to KOSLI_NAMESPACE.
	envPrefix = "KOSLI"

	// the name of the credentials store secret holding the encryption key for api token storage
	credentialsStoreKeySecretName = "kosli-encryption-key"

	// the following constants are used in the docs/help
	fingerprintDesc = `
The artifact fingerprint can be provided directly with the ^--fingerprint^ flag, or
calculated based on ^--artifact-type^ flag.

Artifact type can be one of: "file" for files, "dir" for directories, "oci" for container
images in registries or "docker" for local docker images.

Note: ^--artifact-type=docker^ reads the image's repo digest via the local Docker daemon.
The image must have been pushed to or pulled from a registry for a repo digest to exist;
a freshly built image (just ^docker build^) will not have one. If the image is already in
a registry, prefer ^--artifact-type=oci^, which fetches the digest directly from the
registry without needing a local Docker daemon.

For ^--artifact-type=oci^ (and for ^--artifact-type=docker^ when ^--registry-username^
is set), registry credentials are resolved as follows:
  1) If ^--registry-username^ and ^--registry-password^ are both set, they are used directly (setting only one is an error).
  2) Otherwise, credentials are discovered automatically from:
     - the Docker config file (^~/.docker/config.json^, populated by ^docker login^)
     - the Podman/containers auth file (^~/.config/containers/auth.json^, or ^$REGISTRY_AUTH_FILE^)
     - any Docker credential helper configured in that config (e.g. ^docker-credential-ecr-login^
       for AWS ECR, ^docker-credential-gcloud^ for GCR/Artifact Registry, an ACR helper for Azure,
       or a local keychain helper), invoked as an external binary on ^$PATH^
     - if none of the above yield credentials, the registry is accessed anonymously, which works
       for public images
  ^--registry-provider^ is deprecated and no longer used.

`

	attestationBindingDesc = `

The attestation can be bound to a *trail* using the trail name.
The attestation can be bound to an *artifact* in two ways:
- using the artifact's SHA256 fingerprint which is calculated (based on the ^--artifact-type^ flag and the artifact name/path argument) or can be provided directly (with the ^--fingerprint^ flag).
- using the artifact's name in the flow yaml template and the git commit from which the artifact is/will be created. Useful when reporting an attestation before creating/reporting the artifact.`
	awsAuthDesc = `

To authenticate to AWS, you can either:
  1) provide the AWS static credentials via flags or by exporting the equivalent KOSLI env vars (e.g. KOSLI_AWS_KEY_ID)
  2) export the AWS env vars (e.g. AWS_ACCESS_KEY_ID).
  3) Use a shared config/credentials file under the $HOME/.aws

Option 1 takes highest precedence, while option 3 is the lowest.
More details can be found here: https://aws.github.io/aws-sdk-go-v2/docs/configuring-sdk/#specifying-credentials
	`
	azureAuthDesc = `

To authenticate to Azure, you need to create Azure service principal with a secret
and provide these Azure credentials via flags or by exporting the equivalent KOSLI env vars (e.g. KOSLI_AZURE_CLIENT_ID).
The service principal needs to have the following permissions:
  1) Microsoft.Web/sites/Read
  2) Microsoft.ContainerRegistry/registries/pull/read

	`
	kosliIgnoreDesc = `To specify paths in a directory artifact that should always be excluded from the SHA256 calculation, you can add a ^.kosli_ignore^ file to the root of the artifact.
Each line should specify a relative path or path glob to be ignored. You can include comments in this file, using ^#^.
The ^.kosli_ignore^ file is always treated as part of the artifact: its own entries cannot exclude it, so the exclusion list cannot be changed without changing the fingerprint.
Paths the list already matches stay excluded whatever is later added there, so keep its entries as narrow as possible.
Excluding the file with ^--exclude^ keeps it out of the fingerprint but still applies the paths it lists, which lets a writable directory change the list again.
To drop the file from the fingerprint safely, move its entries to ^--exclude^ and delete it.`

	// snapshot s3 and snapshot azure-apps fingerprint a directory but have no
	// --exclude that feeds it: s3's filters bucket paths at download time, and
	// azure-apps registers none.
	kosliIgnoreDescNoExclude = `To specify paths in a directory artifact that should always be excluded from the SHA256 calculation, you can add a ^.kosli_ignore^ file to the root of the artifact.
Each line should specify a relative path or path glob to be ignored. You can include comments in this file, using ^#^.
The ^.kosli_ignore^ file is always treated as part of the artifact: its own entries cannot exclude it, so the exclusion list cannot be changed without changing the fingerprint.
Paths the list already matches stay excluded whatever is later added there, so keep its entries as narrow as possible.`

	// single source of truth for the env type lists shown in flag help texts;
	// the server is the authority on which types are actually accepted
	validEnvTypesList = "K8S, ECS, S3, lambda, server, docker, azure-apps, cloud-run, logical"

	validS3FingerprintSources = "content, metadata"

	// single source of truth for the service account privilege list shown in
	// flag help texts; the server is the authority on which privileges are
	// actually accepted
	validServiceAccountPrivilegesList = "admin, member, snapshotter, reader"

	// flags
	apiTokenFlag                    = "The Kosli API token."
	artifactName                    = "[optional] Artifact display name, if different from file, image or directory name."
	artifactDisplayName             = "[optional] Artifact display name, if different from file, image or directory name."
	orgFlag                         = "The Kosli organization."
	hostFlag                        = "[defaulted] The Kosli endpoint. Must start with https://, unless it is localhost or a loopback address such as 127.0.0.1."
	httpProxyFlag                   = "[optional] The HTTP proxy URL including protocol and port number. e.g. 'http://proxy-server-ip:proxy-port'"
	dryRunFlag                      = "[optional] Run in dry-run mode. When enabled, no data is sent to Kosli and the CLI exits with 0 exit code regardless of any errors."
	maxAPIRetryFlag                 = "[defaulted] How many times should API calls be retried when the API host is not reachable."
	configFileFlag                  = "[optional] The Kosli config file path. Config is read from this path or the default only, never implicitly from the current directory."
	debugFlag                       = "[optional] Print debug logs to stdout."
	quietFlag                       = "[optional] Suppress non-critical warning messages. Errors and normal output are not affected. If both --quiet and --debug are set, --debug wins."
	artifactTypeFlag                = "The type of the artifact to calculate its SHA256 fingerprint. One of: [oci, docker, file, dir]. Only required if you want Kosli to calculate the fingerprint for you (i.e. when you don't specify '--fingerprint' on commands that allow it)."
	flowNameFlag                    = "The Kosli flow name."
	flowNameFlagOptional            = "[optional] The Kosli flow name."
	fingerprintInTrailsFlag         = "[optional] The SHA256 fingerprint of the artifact to filter trails by."
	flowTagFlag                     = "[optional] A key=value flow tag to filter trails by."
	trailEventsSortFlag             = "[defaulted] The order of the events: newest or oldest first. Valid values are: [newest, oldest]."
	trailEventsPageLimitFlag        = "[defaulted] The number of events per page, from 1 to 100."
	trailEventsAfterFlag            = "[optional] The cursor of the next page, as printed after the previous page of events. Repeat the --sort and --page-limit that page was listed with. Cannot be combined with --before."
	trailEventsBeforeFlag           = "[optional] The cursor of the previous page, as printed after the following page of events. Repeat the --sort and --page-limit that page was listed with. Cannot be combined with --after."
	trailNameFlag                   = "The Kosli trail name."
	trailNameFlagOptional           = "[optional] The Kosli trail name."
	templateArtifactName            = "The name of the artifact in the yml template file."
	flowNamesFlag                   = "[defaulted] The comma separated list of Kosli flows. Defaults to all flows of the org."
	outputFlag                      = "[defaulted] The format of the output. Valid formats are: [table, json]."
	serverSideFlag                  = "[optional] Evaluate the policy on the Kosli server rather than on this machine. Cannot be combined with --attestations, --show-input or --output-rule."
	policyParamsFlag                = "[optional] Policy parameters as inline JSON or @file.json. Available in policies as data.params."
	policyOutputRuleFlag            = "[optional] [experimental] Name of a policy rule to add to the JSON output, next to allow and violations. Can be repeated, or given as a comma-separated list. Subject to change."
	policyAssertFlag                = "[optional] Exit with a non-zero status when the policy denies. Without it the verdict is printed and the command exits 0."
	policyContextFlag               = "What to evaluate, as trail=<flow>/<trail>. Repeat it to evaluate several trails at one instant."
	policyControlFlag               = "[optional] Record the outcome as a decision against this control. Only a published policy (--identifier) can record one. Without it nothing is recorded."
	policyDecisionFlowFlag          = "[conditional] The Kosli flow the decision is recorded in. Only required with --control."
	policyDecisionTrailFlag         = "[conditional] The Kosli trail the decision is recorded in. Only required with --control."
	policyDecisionNameFlag          = "[defaulted] The attestation name the decision is recorded under. Defaults to <control>-decision."
	policyDecisionFingerprintFlag   = "[optional] The SHA256 fingerprint of the artifact the decision is about. Without it the decision is about the trail."
	regoPolicyPathFlag              = "Path of a Rego policy file, or of a directory sent as one bundle. Repeat it to publish a policy with libraries kept elsewhere."
	regoPolicyInputSchemaFlag       = "The shape of the input the policy is written against: trail (one trail) or trails (a set of trails)."
	regoPolicyNameFlag              = "[conditional] The display name of the rego policy. Only required when the identifier is new; without it the current name is kept."
	regoPolicyDescriptionFlag       = "[optional] The description of the rego policy. Without it the current description is kept."
	regoPolicyCommentFlag           = "[optional] Why this version is published. It is kept with the version."
	regoPolicyVersionFlag           = "[optional] The version of the rego policy to get. Without it, the policy and its current version are shown."
	regoPolicyDownloadFlag          = "[optional] The file to write the bundle of the version given by --policy-version to, as a gzipped tar. An existing file is not overwritten."
	evaluationShowInputFlag         = "[optional] Add the document the policy read as input under .input. Needs --output json."
	evaluationFixtureFlag           = "[optional] Write the evaluation's input, params and policy files to --dir, to replay it with OPA."
	evaluationFixtureDirFlag        = "[conditional] The directory --fixture writes to. It must be empty or not exist yet. Only needed with --fixture."
	productUpdatesLimitFlag         = "[defaulted] The maximum number of product updates to list. 0 means no limit."
	productUpdatesAllFlag           = "[optional] List the product updates you have seen too, not only the unread ones."
	productUpdatesDismissFlag       = "[optional] Mark the unread product updates listed as seen."
	dismissAllProductUpdatesFlag    = "[optional] Dismiss every unread product update, instead of giving their ids."
	regoPolicySearchFlag            = "[optional] Only list rego policies whose name or identifier contains this substring (case-insensitive)."
	regoPolicySortFlag              = "[optional] The field to sort rego policies by. Valid values are: [updated_at, identifier]. (defaults to updated_at)"
	regoPolicySortDirectionFlag     = "[optional] The direction to sort rego policies in. Valid values are: [asc, desc]. (defaults to desc)"
	regoPolicyArchivedFlag          = "[optional] List archived rego policies instead of active ones."
	outputFlagWithMarkdown          = "[defaulted] The format of the output. Valid formats are: [table, json, markdown]."
	searchByNameFlag                = "[optional] Only list flows whose name contains this substring. The Kosli API supports alphanumeric characters and '-'."
	ignoreCaseFlag                  = "[optional] Perform case-insensitive matching for --name. By default matching is case sensitive."
	serviceAccountNameFlag          = "The name of the service account whose API keys are managed. Either this or --personal is required."
	personalApiKeyFlag              = "Manage your own personal API keys instead of a service account's. --org is not needed. Either this or --service-account is required."
	serviceAccountDescriptionFlag   = "[optional] A description for the service account."
	serviceAccountPrivilegeFlag     = "The privilege granted to the service account. One of: [" + validServiceAccountPrivilegesList + "]."
	serviceAccountAssumeYesFlag     = "[optional] Skip the confirmation prompt and delete the service account without asking. (alias: --yes)"
	apiKeyDescriptionFlag           = "A description for the API key."
	createApiKeyExpiresAtFlag       = "[optional] When the API key expires. Accepts an epoch timestamp or a date like '2026-06-04', '2026-06-04 15:04:05', or an RFC3339 timestamp. Keys always expire: when not set, the key gets the maximum allowed lifetime, which also caps later dates."
	rotateApiKeyExpiresAtFlag       = "[optional] When the new API key expires. Accepts an epoch timestamp or a date like '2026-06-04', '2026-06-04 15:04:05', or an RFC3339 timestamp. Defaults to the rotated key's current expiry, and is capped by the maximum allowed key lifetime."
	apiKeyGracePeriodHoursFlag      = "[optional] How many hours the old API key remains valid after rotation, to allow time to update dependent systems. Defaults to the standard grace period when not set."
	apiKeyAssumeYesFlag             = "[optional] Skip the confirmation prompt and delete the API key without asking. (alias: --yes)"
	loginDeviceCodeFlag             = "[optional] Log in with a one-time code that you type into a page on the Kosli host, in a browser on any device, instead of in the browser on this computer."
	loginDurationFlag               = "[defaulted] How long the login lasts before you have to log in again, from 1h to 12h: for example 2h, 90m or 1h30m."
	loginNoBrowserFlag              = "[optional] Open no browser, and do not offer to. Log in with a one-time code, and only print it and the address to open."
	environmentNameFlag             = "The environment name."
	pageNumberFlag                  = "[defaulted] The page number of a response."
	pageLimitFlag                   = "[defaulted] The number of elements per page."
	newEnvTypeFlag                  = "The type of environment. Valid types are: [" + validEnvTypesList + "]."
	envSearchNameFlag               = "[optional] Only list environments whose name contains this substring (case-insensitive)."
	envTypeFilterFlag               = "[optional] Only list environments of this type. Valid types are: [" + validEnvTypesList + "]. Can be repeated to match more than one type."
	envSpaceIDFilterFlag            = "[optional] Only list environments in the space with this ID. Can be repeated to match more than one space."
	envTagFilterFlag                = "[optional] Only list environments that have this tag, given as 'key' or 'key:value'. Can be repeated to match more than one tag."
	envSortFlag                     = "[optional] The field to sort environments by. Valid values are: [name, last_modified_at, last_changed_at]. (defaults to name)"
	envSortDirectionFlag            = "[optional] The direction to sort environments in. Valid values are: [asc, desc]. (defaults to asc)"
	envAllowListFlag                = "The environment name for which the artifact is allowlisted."
	reasonFlag                      = "The reason why this artifact is allowlisted."
	oldestCommitFlag                = "[conditional] The source commit sha for the oldest change in the deployment. Can be any commit-ish. Only required if you don't specify '--environment'."
	newestCommitFlag                = "[defaulted] The source commit sha for the newest change in the deployment. Can be any commit-ish."
	repoRootFlag                    = "[defaulted] The directory where the source git repository is available. It must be the repository's top-level directory."
	jiraBaseUrlFlag                 = "The base url for the jira project, e.g. 'https://kosli.atlassian.net'"
	jiraUsernameFlag                = "Jira username (for Jira Cloud)"
	jiraAPITokenFlag                = "Jira API token (for Jira Cloud)"
	jiraPATFlag                     = "Jira personal access token (for self-hosted Jira)"
	jiraProjectKeyFlag              = "[optional] Jira project key to match against. Can be repeated, or given as a comma-separated list. Defaults to matching any jira project key."
	jiraIssueFieldFlag              = "[optional] The comma separated list of fields to include from the Jira issue. Default no fields are included. '*all' will give all fields."
	jiraSecondarySourceFlag         = "[optional] An optional string to search for Jira ticket reference, e.g. '--jira-secondary-source ${{ github.head_ref }}'. Mutually exclusive with --jira-trailer."
	ignoreBranchMatchFlag           = "Ignore branch name when searching for Jira ticket reference."
	jiraTrailerFlag                 = "[optional] The git trailer key to use as the sole source of Jira issue references (e.g. '--jira-trailer Jira' extracts the value of 'Jira: <issue-key>' lines from the final paragraph of the commit message). When set, the rest of the commit message and branch name are not scanned. Mutually exclusive with --jira-secondary-source."
	envDescriptionFlag              = "[optional] The environment description."
	flowDescriptionFlag             = "[optional] The Kosli flow description."
	trailDescriptionFlag            = "[optional] The Kosli trail description."
	visibilityFlag                  = "[deprecated] The visibility of the Kosli flow. This flag is deprecated and will be removed in a future version."
	templateFlag                    = "[defaulted] The comma-separated list of required compliance controls names."
	templateFileFlag                = "[optional] The path to a yaml template file. Cannot be used together with --use-empty-template"
	templateFileSimpleFlag          = "[optional] The path to a yaml template file."
	useEmptyTemplateFlag            = "Use an empty template for the flow creation without specifying a file. Cannot be used together with --template or --template-file"
	attestationUserDataFlag         = "[optional] The path to a JSON file containing additional data you would like to attach to the attestation. The maximum JSON payload size is 1MB."
	trailUserDataFlag               = "[optional] The path to a JSON file containing additional data you would like to attach to the flow trail. The maximum JSON payload size is 1MB."
	gitCommitFlag                   = "[defaulted] The git commit from which the artifact was created. (defaulted in some CIs: https://docs.kosli.com/integrations/ci_cd, otherwise defaults to HEAD ). The commit is read from the git repository at --repo-root."
	reportArtifactGitCommitFlag     = "[defaulted] The git commit from which the artifact was created. (defaulted in some CIs: https://docs.kosli.com/integrations/ci_cd, otherwise required ). The commit is read from the git repository at --repo-root."
	buildUrlFlag                    = "The url of CI pipeline that built the artifact. (defaulted in some CIs: https://docs.kosli.com/integrations/ci_cd )."
	commitUrlFlag                   = "The url for the git commit that created the artifact. (defaulted in some CIs: https://docs.kosli.com/integrations/ci_cd )."
	repoIDFlag                      = "[conditional] The stable, unique identifier for the repository in your VCS provider (e.g. a numeric ID). Do not use the repository name as it can change if the repo is renamed. All three of --repo-id, --repo-url and --repository must be set to record repository information (defaulted in some CIs: https://docs.kosli.com/integrations/ci_cd )."
	repoURLFlag                     = "[conditional] The URL of the repository. Must be a valid URL. All three of --repo-id, --repo-url and --repository must be set to record repository information (defaulted in some CIs: https://docs.kosli.com/integrations/ci_cd )."
	repoProviderFlag                = "[optional] The source code hosting provider. One of: " + repoProviderList + " (defaulted in some CIs: https://docs.kosli.com/integrations/ci_cd )."
	bbUsernameFlag                  = "Bitbucket username (your Atlassian account email when using an API token). Only needed if you use --bitbucket-password"
	bbPasswordFlag                  = "Bitbucket API token. Bitbucket app passwords are no longer supported as of 28 July 2026. See [Bitbucket authentication](https://developer.atlassian.com/cloud/bitbucket/rest/intro/#authentication) for more details."
	bbAccessTokenFlag               = "Bitbucket repo/project/workspace access token. See [Bitbucket access tokens](https://developer.atlassian.com/cloud/bitbucket/rest/intro/#access-tokens) for more details."
	bbWorkspaceFlag                 = "Bitbucket workspace ID."
	commitPREvidenceFlag            = "Git commit for which to find pull request evidence. (defaulted in some CIs: https://docs.kosli.com/integrations/ci_cd )."
	repositoryFlag                  = "Git repository. (defaulted in some CIs: https://docs.kosli.com/integrations/ci_cd )."
	assertPREvidenceFlag            = "[optional] Exit with non-zero code if no pull requests found for the given commit."
	assertJiraEvidenceFlag          = "[optional] Exit with non-zero code if no jira issue reference found, or jira issue does not exist, for the given commit or branch."
	assertStatusFlag                = "[optional] Exit with non-zero code if Kosli server is not responding."
	azureTokenFlag                  = "Azure Personal Access token."
	azureProjectFlag                = "Azure project.(defaulted if you are running in Azure Devops pipelines: https://docs.kosli.com/integrations/ci_cd )."
	azureOrgUrlFlag                 = "Azure organization url. E.g. 'https://dev.azure.com/myOrg' (defaulted if you are running in Azure Devops pipelines: https://docs.kosli.com/integrations/ci_cd )."
	azureClientIdFlag               = "Azure client ID."
	azureClientSecretFlag           = "Azure client secret."
	azureTenantIdFlag               = "Azure tenant ID."
	azureSubscriptionIdFlag         = "Azure subscription ID."
	azureResourceGroupNameFlag      = "Azure resource group name."
	azureCloudFlag                  = "[defaulted] The Azure cloud to authenticate against and read apps from. Valid values are 'public', 'china' and 'usgov'."
	azureAuthorityHostFlag          = "[optional] The Microsoft Entra ID authority host to authenticate against, replacing the one of --azure-cloud. E.g. 'https://login.example.com/'."
	azureResourceManagerURLFlag     = "[optional] The Azure Resource Manager endpoint to read apps from, replacing the one of --azure-cloud. E.g. 'https://management.example.com'."
	azureDigestsSourceFlag          = "[defaulted] Where to get the digests from. Valid values are 'acr' and 'logs'. With 'acr', Azure credentials are only sent to Azure Container Registry login servers; an app whose image comes from any other registry is read without credentials, so a private third-party registry needs 'logs'. 'logs' reads the digest from the app's docker log, which the running container can also write to, and is the weaker source."
	azureIncludeFlag                = "[optional] The comma-separated list of Azure web app or function app names to snapshot. Can't be used together with --exclude or --exclude-regex."
	azureIncludeRegexFlag           = "[optional] The comma-separated list of Azure web app or function app name regex patterns to snapshot. Can't be used together with --exclude or --exclude-regex. Allowed regex patterns are described in [RE2 syntax](https://github.com/google/re2/wiki/Syntax)"
	azureExcludeFlag                = "[optional] The comma-separated list of Azure web app or function app names to exclude. Can't be used together with --include or --include-regex."
	azureExcludeRegexFlag           = "[optional] The comma-separated list of Azure web app or function app name regex patterns to exclude. Can't be used together with --include or --include-regex. Allowed regex patterns are described in [RE2 syntax](https://github.com/google/re2/wiki/Syntax)"
	githubTokenFlag                 = "Github token."
	githubOrgFlag                   = "Github organization. (defaulted if you are running in GitHub Actions: https://docs.kosli.com/integrations/ci_cd )."
	githubBaseURLFlag               = "[optional] GitHub base URL (only needed for GitHub Enterprise installations)."
	gitlabTokenFlag                 = "Gitlab token. Needs the read_api scope."
	gitlabOrgFlag                   = "Gitlab organization. (defaulted if you are running in Gitlab Pipelines: https://docs.kosli.com/integrations/ci_cd )."
	gitlabBaseURLFlag               = "[optional] Gitlab base URL (only needed for on-prem Gitlab installations)."
	registryProviderFlag            = "[deprecated] The docker registry provider or url. Only required if you want to read docker image SHA256 digest from a remote docker registry."
	registryUsernameFlag            = "[conditional] The container registry username. Only required if you want to read container image SHA256 digest from a remote container registry and it is not already accessible via Docker/Podman auth files or a credential helper."
	registryPasswordFlag            = "[conditional] The container registry password or access token. Only required if you want to read container image SHA256 digest from a remote container registry and it is not already accessible via Docker/Podman auth files or a credential helper."
	resultsDirFlag                  = "[defaulted] The path to a directory with JUnit test results. By default, the directory will be uploaded to Kosli's evidence vault."
	snykJsonResultsFileFlag         = "The path to Snyk SARIF or JSON scan results file from 'snyk test' and 'snyk container test'. By default, the Snyk results will be uploaded to Kosli's evidence vault."
	snykSarifResultsFileFlag        = "The path to Snyk scan SARIF results file from 'snyk test' and 'snyk container test'. By default, the Snyk results will be uploaded to Kosli's evidence vault."
	ecsClusterFlag                  = "The name of the ECS cluster."
	ecsClustersFlag                 = "[optional] The comma-separated list of ECS cluster names to snapshot. Can't be used together with --exclude or --exclude-regex."
	ecsClustersRegexFlag            = "[optional] The comma-separated list of ECS cluster name regex patterns to snapshot. Can't be used together with --exclude or --exclude-regex."
	ecsExcludeClustersFlag          = "[optional] The comma-separated list of ECS cluster names to exclude. Can't be used together with --clusters or --clusters-regex."
	ecsExcludeClustersRegexFlag     = "[optional] The comma-separated list of ECS cluster name regex patterns to exclude. Can't be used together with --clusters or --clusters-regex."
	ecsServiceFlag                  = "[no longer supported] The name of the ECS service. Use --services instead."
	ecsServicesFlag                 = "[optional] The comma-separated list of ECS service names to snapshot. Can't be used together with --exclude-services or --exclude-services-regex."
	ecsServicesRegexFlag            = "[optional] The comma-separated list of ECS service name regex patterns to snapshot. Can't be used together with --exclude-services or --exclude-services-regex."
	ecsExcludeServicesFlag          = "[optional] The comma-separated list of ECS service names to exclude. Can't be used together with --services or --services-regex."
	ecsExcludeServicesRegexFlag     = "[optional] The comma-separated list of ECS service name regex patterns to exclude. Can't be used together with --services or --services-regex."
	cloudRunResolveNamesFlag        = "[optional] When set, resolve digest-pinned artifact names back to their deploy-time tags (commit SHA / version) via an Artifact Registry reverse-lookup. Requires the artifactregistry.dockerimages.get permission. Default: artifacts keep whatever name the Cloud Run API returned (digest-pinned for Services, deploy-time form for Jobs)."
	cloudRunIncludeFlag             = "[optional] The comma-separated list of Cloud Run service or job names to snapshot. Can't be used together with --exclude or --exclude-regex."
	cloudRunIncludeRegexFlag        = "[optional] The comma-separated list of Cloud Run service or job name regex patterns to snapshot. Can't be used together with --exclude or --exclude-regex."
	cloudRunExcludeFlag             = "[optional] The comma-separated list of Cloud Run service or job names to exclude. Can't be used together with --include or --include-regex."
	cloudRunExcludeRegexFlag        = "[optional] The comma-separated list of Cloud Run service or job name regex patterns to exclude. Can't be used together with --include or --include-regex."
	gkeProjectFlag                  = "[conditional] The Google Cloud project ID to snapshot GKE pods from. Exactly one of --project, --folder or --organization is required."
	gkeFolderFlag                   = "[conditional] The Google Cloud folder ID to snapshot GKE pods from, covering every project under it. Exactly one of --project, --folder or --organization is required."
	gkeOrganizationFlag             = "[conditional] The Google Cloud organization ID to snapshot GKE pods from, covering every project under it. Exactly one of --project, --folder or --organization is required."
	gkeClustersFlag                 = "[optional] The comma-separated list of GKE cluster names to snapshot. Defaults to every cluster in scope."
	gkeClustersRegexFlag            = "[optional] The comma-separated list of GKE cluster name regex patterns to snapshot. Defaults to every cluster in scope."
	gkeLocationsFlag                = "[optional] The comma-separated list of GKE cluster locations (regions or zones, e.g. europe-west1,us-central1-a) to snapshot. A region also matches the zonal clusters in it. Defaults to every location."
	gkeExcludeNamespacesFlag        = "[optional] The comma separated list of namespaces names to exclude from reporting artifacts info from. Can't be used together with --namespaces or --namespaces-regex."
	gkeNamespacesRegexFlag          = "[optional] The comma separated list of namespaces regex patterns to report artifacts info from. Can't be used together with --exclude-namespaces or --exclude-namespaces-regex."
	gkeExcludeNamespacesRegexFlag   = "[optional] The comma separated list of namespaces regex patterns to exclude from reporting artifacts info from. Can't be used together with --namespaces or --namespaces-regex."
	kubeconfigFlag                  = "[defaulted] The kubeconfig path for the target cluster."
	namespacesFlag                  = "[optional] The comma separated list of namespaces names to report artifacts info from. Can't be used together with --exclude-namespaces or --exclude-namespaces-regex."
	excludeNamespacesFlag           = "[optional] The comma separated list of namespaces names to exclude from reporting artifacts info from. Requires cluster-wide read permissions for pods and namespaces. Can't be used together with --namespaces or --namespaces-regex."
	namespacesRegexFlag             = "[optional] The comma separated list of namespaces regex patterns to report artifacts info from. Requires cluster-wide read permissions for pods and namespaces. Can't be used together with --exclude-namespaces --exclude-namespaces-regex."
	excludeNamespacesRegexFlag      = "[optional] The comma separated list of namespaces regex patterns to exclude from reporting artifacts info from. Requires cluster-wide read permissions for pods and namespaces. Can't be used together with --namespaces or --namespaces-regex."
	functionNameFlag                = "[optional] The name of the AWS Lambda function."
	functionNamesFlag               = "[optional] The comma-separated list of AWS Lambda function names to be reported. Cannot be used together with --exclude or --exclude-regex."
	functionNamesRegexFlag          = "[optional] The comma-separated list of AWS Lambda function names regex patterns to be reported. Cannot be used together with --exclude or --exclude-regex."
	excludeFlag                     = "[optional] The comma-separated list of AWS Lambda function names to be excluded. Cannot be used together with --function-names or --function-names-regex."
	excludeRegexFlag                = "[optional] The comma-separated list of name regex patterns for AWS Lambda functions to be excluded. Cannot be used together with --function-names or --function-names-regex. Allowed regex patterns are described in [RE2 syntax](https://github.com/google/re2/wiki/Syntax)"
	functionVersionFlag             = "[optional] The version of the AWS Lambda function."
	awsKeyIdFlag                    = "The AWS access key ID."
	awsSecretKeyFlag                = "The AWS secret access key."
	awsRegionFlag                   = "The AWS region."
	bucketNameFlag                  = "The name of the S3 bucket."
	downloadConcurrencyFlag         = "[optional] The number of S3 objects to fetch at the same time when fingerprinting the bucket. When downloading, the default, each object in flight may hold up to 40 MB of download buffers in memory, on top of the disk the --download-budget allows. With --fingerprint-source metadata it bounds the checksum reads instead, which hold neither, and defaults to 32."
	downloadBudgetFlag              = "[optional] The maximum total size of the S3 objects downloading at the same time, which caps the temporary disk the snapshot uses. A bare number is megabytes; add K, M, G or T (optionally followed by B) to choose the unit, e.g. 512M or 8G. An object larger than the budget still downloads, on its own. Objects are downloaded to the OS temporary directory. Has no effect with --fingerprint-source metadata, which reads stored checksums and uses no temporary disk."
	s3FingerprintSourceFlag         = "[defaulted] Where each object's SHA256 comes from when fingerprinting the bucket. Valid sources are: [" + validS3FingerprintSources + "]. 'content' downloads every contributing object and hashes it. 'metadata' reads the SHA256 checksum S3 stores for each object instead, which skips the download but requires every contributing object to have been uploaded with a full-object SHA256 checksum, unless --skip-unusable-checksums is set. Both produce the same fingerprint and need the same permissions."
	s3SkipUnusableChecksumsFlag     = "[optional] With --fingerprint-source metadata, leave out every object whose SHA256 checksum is missing, multipart (composite) or undecodable instead of failing the snapshot. The skipped objects are named in a warning. The fingerprint then covers the remaining objects only, so it does not match an artifact attested from the full bucket content. When no object is left, the bucket is reported as an empty bucket, with the fingerprint of an empty directory."
	bucketPathsFlag                 = "[optional] The comma separated list of file and/or directory paths in the S3 bucket to include when fingerprinting. Paths match by literal prefix. Cannot be used together with --exclude or --exclude-regex."
	bucketPathsRegexFlag            = "[optional] The comma separated list of Go regular expressions matched against object keys in the S3 bucket to include when fingerprinting. Cannot be used together with --exclude or --exclude-regex."
	excludeBucketPathsFlag          = "[optional] The comma separated list of file and/or directory paths in the S3 bucket to exclude when fingerprinting. Paths match by literal prefix. Cannot be used together with --include or --include-regex."
	excludeBucketPathsRegexFlag     = "[optional] The comma separated list of Go regular expressions matched against object keys in the S3 bucket to exclude when fingerprinting. Cannot be used together with --include or --include-regex."
	pathsFlag                       = "The comma separated list of absolute or relative paths of artifact directories or files. Can take glob patterns, but be aware that each matching path will be reported as an artifact."
	excludePathsFlag                = "[optional] The comma separated list of directories and files to exclude from fingerprinting. Can take glob patterns. Only applicable for --artifact-type dir."
	serverExcludePathsFlag          = "[optional] The comma separated list of directories and files to exclude from fingerprinting. Can take glob patterns."
	shortFlag                       = "[optional] Print only the Kosli CLI version number."
	reverseFlag                     = "[optional] Reverse the order of output list."
	fingerprintFlag                 = "[conditional] The SHA256 fingerprint of the artifact. Only required if you don't specify '--artifact-type'."
	intervalFlag                    = "[optional] Expression to define specified snapshots range."
	showUnchangedArtifactsFlag      = "[defaulted] Show the unchanged artifacts present in both snapshots within the diff output."
	attestationFingerprintFlag      = "[conditional] The SHA256 fingerprint of the artifact to attach the attestation to. Only required if the attestation is for an artifact and --artifact-type and artifact name/path are not used."
	attestationCommitFlag           = "[conditional] The git commit for which the attestation is associated to. Becomes required when reporting an attestation for an artifact before reporting it to Kosli. (defaulted in some CIs: https://docs.kosli.com/integrations/ci_cd ). If both --commit and --repo-root are left at their defaults and the commit cannot be read from the repository, a warning is printed and the attestation is sent without commit info."
	attestationNoCommitInfoFlag     = "[optional] Send the attestation without git commit info and without the repository info defaulted from the CI environment. Use it when the job that attests runs in a different repository from the one the trail belongs to. Repository flags that are passed explicitly are still sent. Cannot be combined with --commit."
	attestationRedactCommitInfoFlag = "[optional] The list of commit info to be redacted before sending to Kosli. Allowed values are one or more of [author, message, branch]."
	attestationOriginUrlFlag        = "[optional] The url pointing to where the attestation came from or is related. (defaulted to the CI url in some CIs: https://docs.kosli.com/integrations/ci_cd/#defaulted-kosli-command-flags-from-ci-variables )."
	attestationNameFlag             = "The name of the attestation as declared in the flow or trail yaml template."
	attestationCompliantFlag        = "[defaulted] Whether the attestation is compliant or not."
	attestationRepoRootFlag         = "[defaulted] The directory where the source git repository is available. It must be the repository's top-level directory. Only used if --commit is used or defaulted in CI, see https://docs.kosli.com/integrations/ci_cd/#defaulted-kosli-command-flags-from-ci-variables ."
	attestationCustomTypeNameFlag   = "The name of the custom attestation type."
	attestationCustomDataFileFlag   = "The filepath of a JSON or YAML file containing the custom attestation data. The file extension picks the format: .yaml and .yml files are converted to JSON, any other file is read as JSON. In YAML, a number with a leading zero is read as octal (0644 becomes 420), so quote version-like values and codes (\"1.10\", \"0123\") to keep them as written. The maximum JSON payload size is 1MB, measured after conversion."
	attestationCustomDataAsListFlag = "[optional] Send the custom attestation data as a list with one item per document in the file. A YAML file with several documents (separated by ---) needs this flag; empty documents are skipped. A JSON file is one document, so its value is wrapped in a list of one."
	uploadJunitResultsFlag          = "[defaulted] Whether to upload the provided Junit results directory as an attachment to Kosli or not."
	uploadSnykResultsFlag           = "[defaulted] Whether to upload the provided Snyk results file as an attachment to Kosli or not."
	attestationAssertFlag           = "[optional] Exit with non-zero code if the attestation is non-compliant"
	beginTrailCommitFlag            = "[defaulted] The git commit from which the trail is begun. (defaulted in some CIs: https://docs.kosli.com/integrations/ci_cd, otherwise unset ). If both --commit and --repo-root are left at their defaults and the commit cannot be read from the repository, a warning is printed and the trail is begun without commit info."
	attachmentsFlag                 = "[optional] The comma-separated list of paths of attachments for the reported attestation. Attachments can be files or directories. All attachments are compressed and uploaded to Kosli's evidence vault."
	externalFingerprintFlag         = "[optional] A SHA256 fingerprint of an external attachment represented by --external-url. The format is label=fingerprint (labels cannot contain '.' or '='). This flag can be set multiple times. There must be an external url with a matching label for each external fingerprint."
	externalURLFlag                 = "[optional] Add labeled reference URL for an external resource. The format is label=url (labels cannot contain '.' or '='). This flag can be set multiple times. If the resource is a file or dir, you can optionally add its fingerprint via --external-fingerprint"
	annotationFlag                  = "[optional] Annotate the attestation with data using key=value."
	recordBuildCommandFlag          = "[defaulted] [experimental] Record the build command given after -- in the build_command annotation, with secret values masked. Subject to change."
	failOnAttestErrorFlag           = "[defaulted] [experimental] With a build command, fail when the request to Kosli fails. Set to false to print a warning and exit 0 after a successful build, so a Kosli outage does not fail the build. Only a network error, or a 5xx, 429 or 409 (lock conflict) response after the client's retries, is softened; any other 4xx response, such as an invalid token (401) or an unknown flow (404), still fails. Subject to change."
	attestationDescription          = "[optional] attestation description"
	attestationOverrideReasonFlag   = "The reason for overriding the attestation."
	newComplianceStatusFlag         = "The new compliance status to set on the attestation."
	originalAttestationTypeFlag     = "The original attestation type being overridden (e.g. generic, snyk, junit, sonar, jira, pull_request, custom:<name>, system:decision)."
	attestationOverrideControlFlag  = "[conditional] The identifier of the control that the overridden decision is for (e.g. RCTL-043). Only allowed with --original-attestation-type system:decision. Needed when that decision was never reported, as there is then no decision to take the control from."
	attestationDecisionControlFlag  = "The control identifier being evaluated (e.g. RCTL-043)."
	attestationSbomFileFlag         = "The path to the SBOM file. CycloneDX (JSON, XML) and SPDX (JSON, tag-value) are supported, also inside an in-toto attestation in a Sigstore bundle or DSSE envelope."
	intotoSourceFlag                = "[defaulted] Where to read the attestation from: 'github', the attestations GitHub holds for the artifact in the repository given with --github-org and --repository, or 'bundle', the file given with --bundle. Defaults to 'bundle' when --bundle is given, otherwise to 'github' when running in GitHub Actions and to 'bundle' elsewhere."
	intotoBundleFlag                = "[conditional] The file holding the attestation, with --source bundle: a Sigstore bundle (.sigstore.json), a DSSE envelope, an in-toto statement, or an .intoto.jsonl file with one of these per line."
	intotoPredicateTypeFlag         = "The kind of attestation to record: provenance (SLSA provenance v1 or v0.2) or sbom (SPDX or CycloneDX)."
	intotoNameFlag                  = "The name of the record as declared in the flow or trail yaml template: the artifact's name for provenance, the attestation's name for sbom."
	certificateIdentityFlag         = "[conditional] The identity a signed attestation's certificate must name, such as a GitHub workflow URL. Use with --certificate-oidc-issuer."
	certificateIdentityRegexpFlag   = "[conditional] A regular expression the identity in a signed attestation's certificate must match. Use instead of --certificate-identity, with --certificate-oidc-issuer."
	certificateOIDCIssuerFlag       = "[conditional] The OIDC issuer a signed attestation's certificate must name, such as https://token.actions.githubusercontent.com."
	signerKeyFlag                   = "[conditional] The path to a PEM public key, to verify an attestation signed with a key rather than a certificate."
	allowUnsignedFlag               = "[optional] Record an unsigned attestation, marked as unverified. Without it, an unsigned attestation is refused."
	intotoBuildURLFlag              = "[optional] The build URL to record when the provenance does not say. Provenance only."
	intotoCommitURLFlag             = "[optional] The commit URL to record when the provenance does not say. Provenance only."
	intotoRepoProviderFlag          = "[optional] The provider of the repository the provenance names, when its host is not github.com, gitlab.com or bitbucket.org. One of: " + repoProviderList + ". For a GitHub Enterprise host, also give --github-base-url to look the commit up there."
	intotoRepoRootFlag              = "[defaulted] The git checkout to read the commit's details from when they cannot be looked up. Provenance only."
	intotoGithubTokenFlag           = "[conditional] A GitHub token. Required with --source github, to read the repository's attestations, which needs the 'attestations: read' permission. Also used to look up the commit's message, author and time when the provenance names a GitHub repository."
	intotoGithubBaseURLFlag         = "[optional] The GitHub Enterprise Server to read attestations from with --source github, and to look the commit up on when the provenance names a repository there, such as https://github.example.com. Without it github.com is used, never a host taken from the provenance. With --source github the signer has no default on such a server and must be pinned."
	intotoGithubOrgFlag             = "[conditional] The GitHub organization or user owning the repository to read attestations from, with --source github. Not needed when --repository names the owner; when both do, they must name the same one. (defaulted if you are running in GitHub Actions: https://docs.kosli.com/integrations/ci_cd )."
	intotoRepositoryFlag            = "[conditional] The GitHub repository to read attestations from, with --source github: its name, or its owner and name as owner/name. (defaulted if you are running in GitHub Actions: https://docs.kosli.com/integrations/ci_cd )."
	excludeScalingFlag              = "[optional] Exclude scaling events for snapshots. Snapshots with scaling changes will not result in new environment records."
	includeScalingFlag              = "[optional] Include scaling events for snapshots. Snapshots with scaling changes will result in new environment records."
	includedEnvironments            = "[optional] Comma separated list of environments to include in logical environment"
	autoEnvironmentFlag             = "[optional] Create the environment (with the type inferred from the snapshot subcommand) if it does not already exist, before reporting the snapshot."
	requireProvenanceFlag           = "[defaulted] Require provenance for all artifacts running in environment snapshots."
	setTagsFlag                     = "[optional] The key-value pairs to tag the resource with. The format is: key=value"
	unsetTagsFlag                   = "[optional] The list of tag keys to remove from the resource."
	setConfigKeysFlag               = "[optional] The key-value pairs to store in the config file. The format is: key=value"
	unsetConfigKeysFlag             = "[optional] The list of keys to remove from the config file."
	pathsSpecFileFlag               = "The path to a paths file in YAML/JSON/TOML format. Cannot be used together with --path ."
	snapshotPathPathFlag            = "The base path for the artifact to snapshot."
	snapshotPathExcludeFlag         = "[optional] The comma-separated list of literal paths or glob patterns to exclude when fingerprinting the artifact."
	snapshotPathArtifactNameFlag    = "The reported name of the artifact."
	policyDescriptionFlag           = "[optional] policy description."
	policyCommentFlag               = "[optional] comment about the change made in a policy file when updating a policy."
	policyTypeFlag                  = "[defaulted] the type of policy. One of: [env]"
	policyName                      = "[optional] policy name (can be specified multiple times)"
	attachPolicyEnvFlag             = "the list of environment names to attach the policy to"
	detachPolicyEnvFlag             = "the list of environment names to detach the policy from"
	sonarAPITokenFlag               = "[required] SonarQube API token."
	sonarWorkingDirFlag             = "[conditional] The base directory of the repo scanned by SonarQube. Only required if you have overridden the default in the Sonar scanner or you are running the CLI locally in a separate folder from the repo."
	sonarProjectKeyFlag             = "[conditional] The project key of the SonarQube project. Only required if you want to use the project key/revision/pull-request to get the scan results rather than using Sonar's metadata file."
	sonarServerURLFlag              = "[conditional] The URL of your SonarQube server. Only required if you are using SonarQube Server and not using SonarQube's metadata file to get scan results."
	sonarRevisionFlag               = "[conditional] The revision of the SonarQube project. Only required if you want to use the project key/revision to get the scan results rather than using Sonar's metadata file and you have overridden the default revision, or you aren't using a CI. Defaults to the value of the git commit flag. With --pull-request, optional: when given, the pull request's analysis must be of this revision or the command fails."
	sonarPRFlag                     = "[conditional] The ID of the pull-request. Only required if you want to use the project key/pull-request to get the scan results rather than using Sonar's metadata file. Cannot be used with --sonar-branch."
	sonarBranchFlag                 = "[conditional] The name of the branch the SonarQube scan ran on. Only required if you are using the project key/revision to get the scan results and the scan ran on a branch other than the project's main branch in SonarQube. Cannot be used with --pull-request."
	sonarMaxWaitFlag                = "[optional] Allow the command to wait and retry fetching the scan results from SonarQube, up to the maximum number of seconds provided, with exponential backoff. Useful when using SonarQube's metadata file to retrieve and attest scans that take a long time to process . Defaults to 30 seconds."
	sonarCETaskURLFlag              = "[conditional] The URL of the SonarQube CE task. Can be used instead of --sonar-working-dir when the report-task.txt file is not accessible, e.g. due to container isolation in CI/CD pipelines."
	logicalEnvFlag                  = "[required] The logical environment."
	physicalEnvFlag                 = "[required] The physical environment."
	attestationTypeDescriptionFlag  = "[optional] The attestation type description."
	attestationTypeSchemaFlag       = "[optional] Path to the attestation type schema in JSON Schema format."
	attestationTypeJqFlag           = "[optional] The attestation type evaluation JQ rules."
	attestationTypeSummaryFlag      = "[optional] An attestation type summary entry, given as 'NAME=EXPRESSION'. Can be repeated. Cannot be used with --summary-json."
	attestationTypeSummaryJsonFlag  = "[optional] The attestation type summary, given as a JSON array of {name, expression} entries, e.g. '[{\"name\":\"Critical\",\"expression\":\".critical_count\"}]'. Cannot be used with --summary."
	controlNameFlag                 = "[required] The control name."
	updateControlNameFlag           = "[optional] The new control name."
	controlDescriptionFlag          = "[optional] The control description."
	controlLinkFlag                 = "[optional] A link for the control, given as 'name=url'. Can be repeated. Replaces all existing links."
	controlSearchFlag               = "[optional] Only list controls whose name or identifier contains this substring (case-insensitive)."
	controlTagFlag                  = "[optional] Filter by tag, given as 'key' or 'key:value'. Can be repeated to match more than one tag."
	controlArchivedFlag             = "[optional] List archived controls instead of active ones."
	controlSortDirectionFlag        = "[optional] The direction to sort controls in. Valid values are: [asc, desc]. (defaults to asc)"
	auditLogSearchFlag              = "[optional] Only list events where the affected user's or the acting user's name contains this substring (case-insensitive)."
	auditLogEventTypeFlag           = "[optional] Only list events of this type. Valid values are: [added, changed, removed]."
	auditLogRoleFlag                = "[optional] Only list events that set this role. Can be repeated to match more than one role."
	auditLogSourceFlag              = "[optional] Only list events from this source (e.g. app, scim, invitation, script). Can be repeated to match more than one source."
	auditLogSortByFlag              = "[optional] The column to sort events by. Valid values are: [when, user, role, changed_by, source]. (defaults to when)"
	auditLogSortDirectionFlag       = "[optional] The direction to sort events in. Valid values are: [asc, desc]. (defaults to desc)"
	envNameFlag                     = "The Kosli environment name to assert the artifact against."
	pathsWatchFlag                  = "[optional] Watch the filesystem for changes and report snapshots of artifacts running in specific filesystem paths to Kosli."
	pathsWatchDebounceFlag          = "[optional] With --watch, how long the watched paths must be unchanged before a change is reported, so that a burst of changes is one report. A duration such as 500ms, 2s or 1m."
	getAttestationFingerprintFlag   = "[conditional] The fingerprint of the artifact for the attestation. Cannot be used together with --trail or --attestation-id."
	getAttestationTrailNameFlag     = "[conditional] The name of the Kosli trail for the attestation. Cannot be used together with --fingerprint or --attestation-id."
	getAttestationFlowNameFlag      = "[conditional] The name of the Kosli flow for the attestation. Required if ATTESTATION-NAME provided. Cannot be used together with --attestation-id."
	attestationIDFlag               = "[conditional] The unique identifier of the attestation to retrieve. Cannot be used together with ATTESTATION-NAME."
	repoNameFlag                    = "[optional] The name of a git repo as it is registered in Kosli. e.g kosli-dev/cli"
	eventsStartFlag                 = "[optional] The start of the events range. Can be a snapshot index (integer) or a time expression (e.g. NOW, 1hour)."
	eventsEndFlag                   = "[optional] The end of the events range. Can be a snapshot index (integer) or a time expression (e.g. NOW, 1hour)."
	eventsStartTSFlag               = "[optional] The start of the events range as a Unix timestamp in seconds (integer or float)."
	eventsEndTSFlag                 = "[optional] The end of the events range as a Unix timestamp in seconds (integer or float)."
	attestationRepoNameFlag         = "[conditional] The name of the repository (e.g. owner/repo-name). All three of --repo-id, --repo-url and --repository must be set to record repository information (defaulted in some CIs: https://docs.kosli.com/integrations/ci_cd )."
)

var global *GlobalOpts

type GlobalOpts struct {
	ApiToken      string
	Org           string
	Host          string
	HttpProxy     string
	DryRun        bool
	MaxAPIRetries int
	ConfigFile    string
	Debug         bool
	Quiet         bool
	// usingStoredLogin is set when ApiToken is the stored login's access
	// token, not one that was given.
	usingStoredLogin bool
}

// ConfigGetter defines an interface for getting the default config file path
// the interface allows to mock the default config file path in tests
type ConfigGetter interface {
	defaultConfigFilePath() string
}

// RealConfigGetter is a real implementation of the ConfigGetter interface
type RealConfigGetter struct{}

// defaultConfigFilePath is a method that satisfies the ConfigGetter interface
func (r *RealConfigGetter) defaultConfigFilePath() string {
	if _, ok := os.LookupEnv("DOCS"); ok { // used for docs generation
		return fmt.Sprintf("$HOME/%s", defaultConfigFilename)
	}

	home, err := homeDir()
	if err == nil {
		return filepath.Join(home, defaultConfigFilename)

	}
	// With no resolvable home directory there is no default config file. A bare
	// name here would make viper search the current working directory, which is
	// the whole problem getConfigFileFlagDefault exists to avoid.
	return ""
}

// homeDir prefers HOME because os.UserHomeDir reads only USERPROFILE on Windows,
// and Cygwin and MSYS2 shells keep the user's config under HOME.
func homeDir() (string, error) {
	if home := os.Getenv("HOME"); home != "" {
		return home, nil
	}
	return os.UserHomeDir()
}

// defaultConfigFilePathFunc is a variable holding the implementation of defaultConfigFilePath
var defaultConfigFilePathFunc = (&RealConfigGetter{}).defaultConfigFilePath

// workingDirConfigNames are the config file names the CLI used to load
// implicitly from the current working directory, before that became
// kosli-dev/server#6778 and #6779. viper searched a "kosli" config name in
// every extension it supports and loaded the first match, so the list is
// derived from viper, in viper's own order.
var workingDirConfigNames = func() []string {
	names := make([]string, 0, len(viper.SupportedExts))
	for _, ext := range viper.SupportedExts {
		names = append(names, "kosli."+ext)
	}
	return names
}()

// isFlowTemplate reports whether a parsed file is a flow template rather than
// CLI config. A template is passed with --template-file and was never loaded as
// CLI config, so an ignored one is not a broken pipeline. The shapes tell them
// apart rather than the key names, because trail and artifacts are CLI flags
// too: a template's trail is a mapping and its artifacts a sequence, where the
// flags of those names take a string, so `trail: my-trail` is config and warns.
func isFlowTemplate(v *viper.Viper) bool {
	if _, ok := v.Get("trail").(map[string]any); ok {
		return true
	}
	_, ok := v.Get("artifacts").([]any)
	return ok
}

// maxWorkingDirConfigSize caps what the warning is willing to parse. The file is
// repository-controlled and read on every command run in that directory, and no
// real config file comes close to this.
const maxWorkingDirConfigSize = 1 << 20

// warnAboutIgnoredWorkingDirConfig reports a config file in the current working
// directory that an earlier CLI would have loaded, so that the change does not
// break a pipeline silently.
//
// Every parseable file is reported except a flow template. Reporting on the file
// rather than on a chosen set of keys is deliberate: any key set narrow enough
// to be worth writing down would let some real config break in silence, which is
// the one thing this warning exists to prevent.
func warnAboutIgnoredWorkingDirConfig(cmd *cobra.Command) {
	// snapshot k8s declares its own --config-file for namespace selectors, and
	// cobra's flag merge drops the root's, the -c shorthand with it. Neither
	// --config-file nor KOSLI_CONFIG_FILE can name the Kosli config file there,
	// so naming them would send the user into runMultiEnv with this file.
	// Tested for the shadow rather than for the root flag, so that a caller
	// reaching here before the flag merge gets the message true of every other
	// command instead of one claiming a flag this command does not declare.
	shadowed := false
	if f := cmd.Flags().Lookup("config-file"); f != nil && f != cmd.Root().PersistentFlags().Lookup("config-file") {
		shadowed = true
	}

	for _, name := range workingDirConfigNames {
		// viper loaded the first existing name in this order and stopped, so a
		// later name was never the file it read. Everything below therefore
		// decides whether to warn about this one, never whether to move on:
		// skipping ahead would warn about a file that was never loaded, and name
		// a remedy that resolves back to the file skipped over.
		info, err := os.Stat(name)
		if err != nil {
			continue
		}

		// viper's existence check is !stat.IsDir(), so a directory of this name
		// was not the file it loaded. Keep looking, as it did.
		if info.IsDir() {
			continue
		}

		// Only a regular file's Size says how much there is to read. os.Stat
		// follows symlinks, and a checkout can ship kosli.json -> /dev/zero,
		// which reports IsDir false and Size 0 with an unbounded read behind it.
		if !info.Mode().IsRegular() || info.Size() > maxWorkingDirConfigSize {
			return
		}

		v := viper.New()
		v.SetConfigFile(name)
		// An unparseable file made every command fail outright before this
		// change, so there is no behaviour to migrate.
		if err := v.ReadInConfig(); err != nil {
			return
		}
		if len(v.AllKeys()) == 0 {
			return
		}
		if isFlowTemplate(v) {
			return
		}

		if shadowed {
			logger.Warn("config file [%s] in the current directory is no longer loaded automatically. This command declares its own --config-file, so move its settings to your home config file with 'kosli config'.", name)
		} else {
			logger.Warn("config file [%s] in the current directory is no longer loaded automatically. To keep using it, pass --config-file %s or set KOSLI_CONFIG_FILE=%s. To apply its settings to every command, move them to your home config file with 'kosli config'.", name, name, name)
		}
		return
	}
}

// getConfigFileFlagDefault returns the default --config-file value, which is
// always the home config file whether or not that file exists. It used to fall
// back to the bare name "kosli", which viper resolves against the current
// working directory: a repository could then set host, http-proxy or kubeconfig
// for a command run with a real API token, redirecting the bearer token or
// executing a kubeconfig credential plugin (kosli-dev/server#6778, #6779).
// A config file in the working directory is now loaded only when the user names
// it with --config-file or KOSLI_CONFIG_FILE.
func getConfigFileFlagDefault() string {
	return defaultConfigFilePathFunc()
}

func newRootCmd(out, errOut io.Writer, args []string) (*cobra.Command, error) {
	global = new(GlobalOpts)

	cmd := &cobra.Command{
		Use:              "kosli",
		Short:            "The Kosli CLI.",
		Long:             globalUsage,
		Version:          fmt.Sprintf("%#v", version.Get()),
		SilenceUsage:     true,
		SilenceErrors:    true,
		TraverseChildren: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			// You can bind cobra and viper in a few locations, but PersistencePreRunE on the root command works well
			err := initialize(cmd, out, errOut)
			if err != nil {
				return err
			}

			if err := validateHost(global.Host, global.HttpProxy); err != nil {
				return err
			}

			if global.ApiToken == "DRY_RUN" {
				global.DryRun = true
			}

			kosliClient.SetUsageHeaders(global.Host, usageHeaders(cmd))

			// A value that starts with a dash is the next flag, swallowed as this
			// flag's value: "--description --sha256 ..." leaves --description
			// holding "--sha256". Cobra's own error for what follows describes
			// the parse rather than the mistake, so it is named here instead.
			var flagError error = nil
			cmd.Flags().VisitAll(func(f *pflag.Flag) {
				if strings.HasPrefix(f.Value.String(), "-") {
					flagError = fmt.Errorf("flag '--%s' has value '%s' which is illegal", f.Name, f.Value.String())
				}
			})

			return flagError
		},
	}
	cmd.SetVersionTemplate("{{.Version}}\n")
	cmd.PersistentFlags().StringVarP(&global.ApiToken, "api-token", "a", "", apiTokenFlag)
	cmd.PersistentFlags().StringVar(&global.Org, "org", "", orgFlag)
	cmd.PersistentFlags().StringVarP(&global.Host, "host", "H", defaultHost, hostFlag)
	cmd.PersistentFlags().StringVar(&global.HttpProxy, "http-proxy", "", httpProxyFlag)
	cmd.PersistentFlags().IntVarP(&global.MaxAPIRetries, "max-api-retries", "r", defaultMaxAPIRetries, maxAPIRetryFlag)
	cmd.PersistentFlags().StringVarP(&global.ConfigFile, "config-file", "c", getConfigFileFlagDefault(), configFileFlag)
	cmd.PersistentFlags().BoolVar(&global.Debug, "debug", false, debugFlag)
	cmd.PersistentFlags().BoolVarP(&global.Quiet, "quiet", "q", false, quietFlag)

	// Add subcommands
	cmd.AddCommand(

		newVersionCmd(out, errOut),
		newFingerprintCmd(out),
		newAssertCmd(out),
		newStatusCmd(out),
		newSearchCmd(out),
		newCompletionCmd(out),
		// Hidden documentation generator command: 'kosli docs'
		newDocsCmd(out),

		// New syntax commands
		newGetCmd(out),
		newCreateCmd(out),
		newPublishCmd(out),
		newBeginCmd(out),
		newAttestCmd(out),
		newReportCmd(out),
		newDiffCmd(out),
		newAllowCmd(out),
		newListCmd(out),
		newRenameCmd(out),
		newJoinCmd(out),
		newArchiveCmd(out),
		newUnarchiveCmd(out),
		newSnapshotCmd(out),
		newLogCmd(out),
		newDisableCmd(out),
		newEnableCmd(out),
		newTagCmd(out),
		newDismissCmd(out),
		newConfigCmd(out),
		newAuthCmd(out),
		newAttachPolicyCmd(out),
		newDetachPolicyCmd(out),
		newEvaluateCmd(out),
		newDeleteCmd(out),
		newRotateCmd(out),
		newUpdateCmd(out),
	)

	cobra.AddTemplateFunc("isBeta", isBeta)
	cobra.AddTemplateFunc("isDeprecated", isDeprecated)
	cmd.SetUsageTemplate(usageTemplate)

	// Every flag on every command refuses an empty value, wrapped here rather
	// than at each registration so no command can be added without it.
	refuseEmptyFlagValues(cmd)
	cmd.SetFlagErrorFunc(reportEmptyFlagValue)

	return cmd, nil
}

// refuseEmptyFlagValues wraps every flag of cmd and its subcommands so an empty
// value is refused as it is set, which is the only point at which an empty
// element of a multi-value flag still exists.
func refuseEmptyFlagValues(cmd *cobra.Command) {
	wrap := func(f *pflag.Flag) {
		f.Value = newNonEmptyValue(f.Value)
	}
	cmd.Flags().VisitAll(wrap)
	cmd.PersistentFlags().VisitAll(wrap)
	for _, child := range cmd.Commands() {
		refuseEmptyFlagValues(child)
	}
}

// emptyFlagValueError returns the canonical error for a flag that was given an
// empty value, used by both the flag-error hook and any manual validation that
// catches forms the hook cannot see (e.g. whitespace-only strings).
func emptyFlagValueError(name string) error {
	return fmt.Errorf("flag '--%s' was given an empty value", name)
}

// reportEmptyFlagValue gives every flag one wording for an empty value. pflag
// reports a refused value in its own words and wraps the cause, so the cause is
// what says whether this is the empty-value rule speaking.
func reportEmptyFlagValue(cmd *cobra.Command, err error) error {
	if !errors.Is(err, errEmptyFlagValue) {
		return err
	}
	var invalid *pflag.InvalidValueError
	if errors.As(err, &invalid) {
		return emptyFlagValueError(invalid.GetFlag().Name)
	}
	return err
}

func initialize(cmd *cobra.Command, out, errOut io.Writer) error {
	v := viper.New()
	logger.SetInfoOut(out) // needed to allow tests to overwrite the logger output stream
	logger.SetErrOut(errOut)
	// assign debug value early here to enable debug logs during config file and env var binding
	// if --debug is used. The value is re-assigned later after binding config file and env vars
	logger.DebugEnabled = global.Debug
	logger.QuietEnabled = global.Quiet && !global.Debug

	// If provided, extract the custom config file dir and name

	// handle passing the config file as an env variable.
	// we load the config file before we bind env vars to flags,
	// so we check for the config file env var separately here
	// Asked of the root rather than of cmd, because snapshot k8s declares a
	// local --config-file for its namespace selectors, and cobra's flag merge
	// keeps the local one. Looking it up on cmd there answers about the wrong
	// flag: it reports the Kosli config file as named when it was not, dropping
	// KOSLI_CONFIG_FILE and suppressing the working-directory warning.
	configFlag := cmd.Root().PersistentFlags().Lookup("config-file")
	namedByUser := configFlag.Changed
	if !configFlag.Changed {
		// A variable set to the empty string reports as present, but it names no
		// file. Overriding the default with it loads no config file at all,
		// silently dropping org, api-token and every other configured default.
		if path, exists := os.LookupEnv("KOSLI_CONFIG_FILE"); exists && path != "" {
			global.ConfigFile = path
			namedByUser = true
		}
	}

	if global.ConfigFile != "" {
		dir, file := filepath.Split(global.ConfigFile)
		file = strings.TrimSuffix(file, filepath.Ext(file))

		// Set the base name of the config file, without the file extension.
		v.SetConfigName(file)

		// A relative path is resolved against the current working directory,
		// which is what a user asks for by naming one. The default is absolute,
		// so it never reaches that case.
		if dir == "" {
			dir = "."
		}
		v.AddConfigPath(dir)

		// Attempt to read the config file, gracefully ignoring errors
		// caused by a config file not being found. Return an error
		// if we cannot parse the config file.
		logger.Debug("processing config file [%s]", global.ConfigFile)
		if err := v.ReadInConfig(); err != nil {
			// It's okay if there isn't a config file
			if _, ok := err.(viper.ConfigFileNotFoundError); !ok {
				return fmt.Errorf("failed to parse config file [%s] : %v", global.ConfigFile, err)
			} else {
				logger.Debug("config file [%s] not found. Skipping.", global.ConfigFile)
			}
		}
	} else {
		logger.Debug("no default config file location could be determined. Skipping.")
	}

	// The old default fell back to the working directory only while no home
	// config file existed, so only that population lost behaviour. A user whose
	// home config was loaded never loaded the working-directory file, and
	// passing --config-file would replace their home config rather than restore
	// anything. Asked of viper rather than stat'ed, because the read above
	// matches a config name: ~/.kosli.json is a home config too. Evaluated here
	// because bindFlags can overwrite global.ConfigFile from a config file of
	// its own. An unresolvable home directory reads nothing, and did fall back.
	workingDirConfigWasLoadable := !namedByUser && v.ConfigFileUsed() == ""

	// When we bind flags to environment variables expect that the
	// environment variables are prefixed, e.g. a flag like --namespace
	// binds to an environment variable KOSLI_NAMESPACE. This helps
	// avoid conflicts.
	v.SetEnvPrefix(envPrefix)

	// Bind viper config to environment variables
	// Works great for simple config names, but needs help for names
	// like --kube-config which we fix in the bindFlags function
	//
	// configValueSource derives the same variable names and the same precedence
	// when it reports which source a value came from. Anything changed here -
	// the prefix, a key replacer, AllowEmptyEnv - has to be changed there too,
	// because nothing fails if the two drift apart.
	v.AutomaticEnv()

	// bindFlags logs warnings, so the logger needs quiet and debug before it runs.
	debug := boolFlagAfterBinding(cmd, v, "debug")
	quiet := boolFlagAfterBinding(cmd, v, "quiet")
	logger.DebugEnabled = debug
	logger.QuietEnabled = quiet && !debug

	// Bind the current command's flags to viper
	if err := bindFlags(cmd, v); err != nil {
		return err
	}

	logger.DebugEnabled = global.Debug
	logger.QuietEnabled = global.Quiet && !global.Debug
	if global.Quiet && global.Debug {
		logger.Debug("--quiet is ignored because --debug is set")
	}

	// Warned after the flag binding above so that KOSLI_QUIET suppresses this
	// message exactly as --quiet does.
	if workingDirConfigWasLoadable {
		warnAboutIgnoredWorkingDirConfig(cmd)
	}

	var err error
	kosliClient, err = requests.NewKosliClient(global.HttpProxy, global.MaxAPIRetries, global.Debug, logger)
	if err != nil {
		return err
	}

	return nil
}

// boolFlagAfterBinding reports the value bindFlags will leave in a bool flag.
// Dashed flag names are unsupported: bindFlags binds their environment variables.
func boolFlagAfterBinding(cmd *cobra.Command, v *viper.Viper, name string) bool {
	f := cmd.Flags().Lookup(name)
	if f == nil {
		return false
	}
	value := f.Value.String()
	if !f.Changed && v.IsSet(name) {
		value = fmt.Sprintf("%v", v.Get(name))
	}
	enabled, err := strconv.ParseBool(value)
	return err == nil && enabled
}

// configValueSource names where a flag's value came from, so that a failure to
// apply it points at the thing the user has to edit. viper reads a value from
// the environment when the bound variable holds one, and from the config file
// otherwise, so naming the config file unconditionally sends the user hunting
// through a file that does not contain the offending value.
//
// viper exposes no query for which source a value came from - InConfig reports
// only that a key exists in the file, not that the file won - so this mirrors
// viper's precedence rather than asking it. Two things keep the mirror honest:
// an environment variable is only consulted when it holds a value, matching
// viper's default AllowEmptyEnv(false), and the caller only reaches here when
// viper supplied the value at all. Enabling AllowEmptyEnv would let an empty
// variable win over the config file and this must gain the same rule.
func configValueSource(flagName string) string {
	envVar := fmt.Sprintf("%s_%s", envPrefix, strings.ToUpper(strings.ReplaceAll(flagName, "-", "_")))
	if value, exists := os.LookupEnv(envVar); exists && value != "" {
		return "environment variable " + envVar
	}
	return fmt.Sprintf("config file [%s]", global.ConfigFile)
}

// Bind each cobra flag to its associated viper configuration
// (coming either from environment variables or config file)
// viperAppliedFlags records which flags of the command being run were filled in
// from the environment or the config file rather than typed. Cobra marks both
// as Changed, so this is the only way a command can tell them apart when it
// wants to say where a value came from. Reset on every bindFlags call.
var viperAppliedFlags = map[string]bool{}

// flagCameFromConfig reports whether the named flag's value was applied from the
// environment or the config file rather than typed on the command line.
func flagCameFromConfig(flagName string) bool {
	return viperAppliedFlags[flagName]
}

func bindFlags(cmd *cobra.Command, v *viper.Viper) error {
	viperAppliedFlags = map[string]bool{}
	// A value that cannot be applied to its flag is user input, so it is
	// returned as an error rather than reported from inside the VisitAll
	// closure. Reporting it here would reach nobody: the logger's error stream
	// is not wired up at this point, and logger.Error is Fatalf, so the process
	// would exit 1 with no output at all.
	var bindErr error

	// api token in config file is encrypted, so we have to decrypt it
	// but if it is set via env variables, it is not encrypted
	// A variable set to the empty string reports as present, but it carries no
	// token, so it must not be taken as evidence that the token came from the
	// environment. Treating it that way skips decryption and applies the config
	// file value verbatim, sending ciphertext for anyone whose token was stored
	// by `kosli config --api-token`.
	apiTokenFromEnv, apiTokenPresentInEnv := os.LookupEnv("KOSLI_API_TOKEN")
	apiTokenSetInEnv := apiTokenPresentInEnv && apiTokenFromEnv != ""

	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		// Environment variables can't have dashes in them, so bind them to their equivalent
		// keys with underscores, e.g. --kube-config to KOSLI_KUBE_CONFIG
		if strings.Contains(f.Name, "-") {
			envVarSuffix := strings.ToUpper(strings.ReplaceAll(f.Name, "-", "_"))
			if err := v.BindEnv(f.Name, fmt.Sprintf("%s_%s", envPrefix, envVarSuffix)); err != nil {
				logger.Error("failed to bind viper to env variable: %v", err)
			}
		}

		// Apply the viper config value to the flag when the flag is not set and viper has a value
		// for api token, decrypt it if it is coming from the config file
		if !f.Changed && v.IsSet(f.Name) {
			val := v.Get(f.Name)
			if !apiTokenSetInEnv && f.Name == "api-token" {
				// api token is coming from a config file (it may or may not be encrypted)
				// we try decrypting it first, if that fails, we use it as it is
				// get encryption key
				var key []byte
				stored, err := security.GetSecretFromCredentialsStore(credentialsStoreKeySecretName)
				if err == nil {
					key, err = security.DecodeAESKey(stored)
				}
				if err != nil {
					logger.Warn("failed to decrypt api token from [%s]. Failed to get api token encryption key from credentials store: %s", global.ConfigFile, err)
					logger.Warn("using api token from [%s] as plain text. It is recommended to encrypt your api token by setting it with: kosli config --api-token <token>", global.ConfigFile)
				} else {
					// decrypt token
					decryptedBytes, err := security.AESDecrypt([]byte(val.(string)), key)
					if err != nil {
						logger.Warn("failed to decrypt api token from [%s]: %s", global.ConfigFile, err)
						logger.Warn("using api token from [%s] as plain text. It is recommended to encrypt your api token by setting it with: kosli config --api-token <token>", global.ConfigFile)
					} else {
						val = string(decryptedBytes)
						logger.Debug("using api token from [%s].", global.ConfigFile)
					}
				}
			}

			if err := cmd.Flags().Set(f.Name, fmt.Sprintf("%v", val)); err != nil {
				// An empty value is refused here as it is on the command line,
				// and reads the same way. pflag wraps the refusal in its own
				// words, so the cause is what says the empty-value rule spoke,
				// and it has to be read before %v flattens it.
				if errors.Is(err, errEmptyFlagValue) {
					bindErr = errors.Join(bindErr, fmt.Errorf("flag '--%s' was given an empty value by %s", f.Name, configValueSource(f.Name)))
				} else {
					bindErr = errors.Join(bindErr, fmt.Errorf("failed to set flag '--%s' from %s: %v", f.Name, configValueSource(f.Name), err))
				}
			}
			viperAppliedFlags[f.Name] = true
		}
	})

	return bindErr
}

func isBeta(cmd *cobra.Command) bool {
	if _, ok := cmd.Annotations[betaCLIAnnotation]; ok {
		return true
	}
	var beta bool
	cmd.VisitParents(func(cmd *cobra.Command) {
		if _, ok := cmd.Annotations[betaCLIAnnotation]; ok {
			beta = true
		}
	})
	return beta
}

func isDeprecated(cmd *cobra.Command) bool {
	return cmd.Deprecated != ""
}

func isDocHidden(cmd *cobra.Command) bool {
	_, ok := cmd.Annotations[docgen.DocHiddenAnnotation]
	return ok
}

// deprecationHint returns the per-command migration hint to show on the docs
// page. The generic boilerplate is conveyed by the docs snippet, so it is
// suppressed here to avoid duplication; only custom hints are surfaced.
func deprecationHint(cmd *cobra.Command) string {
	if cmd.Deprecated == deprecatedCommandMsg {
		return ""
	}
	return cmd.Deprecated
}

const usageTemplate = `{{- if isBeta .}}Beta Feature:
  {{.CommandPath}} is a beta feature.
  Beta features provide early access to product functionality. These
  features may change between releases without warning, or can be removed in a
  future release.

{{ end }}Usage:{{- if .Runnable}}
  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}
  {{.CommandPath}} [command]{{end}}{{if gt (len .Aliases) 0}}

Aliases:
  {{.NameAndAliases}}{{end}}{{if .HasExample}}

Examples:
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}{{$cmds := .Commands}}{{if eq (len .Groups) 0}}

Available Commands:{{range $cmds}}{{if (or .IsAvailableCommand (eq .Name "help"))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{else}}{{range $group := .Groups}}

{{.Title}}{{range $cmds}}{{if (and (eq .GroupID $group.ID) (or .IsAvailableCommand (eq .Name "help")))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{if not .AllChildCommandsHaveGroup}}

Additional Commands:{{range $cmds}}{{if (and (eq .GroupID "") (or .IsAvailableCommand (eq .Name "help")))}}
 {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}

Flags:
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableInheritedFlags}}

Global Flags:
{{.InheritedFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasHelpSubCommands}}

Additional help topics:{{range .Commands}}{{if .IsAdditionalHelpTopicCommand}}
  {{rpad .CommandPath .CommandPathPadding}} {{.Short}}{{end}}{{end}}{{end}}{{if .HasAvailableSubCommands}}

Use "{{.CommandPath}} [command] --help" for more information about a command.{{end}}
`
