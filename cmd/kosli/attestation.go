package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/kosli-dev/cli/internal/gitview"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const commitRepoDesc = `The commit is read from the git repository at ^--repo-root^, which must be the repository's top-level directory.`

const commitDetailsDesc = `You can optionally redact some of the git commit data sent to Kosli using ^--redact-commit-info^.
To record repository information, all three of ^--repo-id^, ^--repo-url^, and ^--repository^ must be set together.
These are automatically set in GitHub Actions, GitLab CI, Bitbucket Pipelines, and Azure DevOps.
In other CI systems, set them explicitly to capture repository metadata.`

const commitDescription = `You can optionally associate the attestation to a git commit using ^--commit^.
` + commitRepoDesc + ` Without ^--commit^, no git repository is needed.
If ^--commit^ is only defaulted from CI and ^--repo-root^ is left at ^.^, a missing repository or commit
prints a warning and the attestation is sent without commit info.
Note that when the attestation is reported for an artifact that does not yet exist in Kosli, ^--commit^ is required to facilitate
binding the attestation to the right artifact.
Use ^--no-commit-info^ when the job that attests runs in a different repository from the one the trail belongs to:
the attestation is then sent without commit info and without the repository info defaulted from the CI environment.
` + commitDetailsDesc

const commitRequiredDesc = `This command always requires ^--commit^ (defaulted in some CIs) and access to the git repository containing it.
` + commitRepoDesc

type URLInfo struct {
	Href        string `json:"href"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

type CommonAttestationPayload struct {
	ArtifactFingerprint string                   `json:"artifact_fingerprint,omitempty"`
	Commit              *gitview.BasicCommitInfo `json:"git_commit_info,omitempty"`
	GitRepoInfo         *gitview.GitRepoInfo     `json:"repo_info,omitempty"`
	AttestationName     string                   `json:"attestation_name"`
	TargetArtifacts     []string                 `json:"target_artifacts,omitempty"`
	ExternalURLs        map[string]*URLInfo      `json:"external_urls,omitempty"`
	OriginURL           string                   `json:"origin_url,omitempty"`
	UserData            any                      `json:"user_data,omitempty"`
	Description         string                   `json:"description,omitempty"`
	Annotations         map[string]string        `json:"annotations,omitempty"`
	AttachmentUploadID  string                   `json:"attachment_upload_id,omitempty"`
}

func (p *CommonAttestationPayload) attestationName() string {
	return p.AttestationName
}

func (p *CommonAttestationPayload) setAttachmentUploadID(id string) {
	p.AttachmentUploadID = id
}

type CommonAttestationOptions struct {
	fingerprintOptions      *fingerprintOptions
	attestationNameTemplate string
	flowName                string
	trailName               string
	userDataFilePath        string
	attachments             []string
	commitSHA               string
	redactedCommitInfo      []string
	srcRepoRoot             string
	externalURLs            map[string]string
	externalFingerprints    map[string]string
	annotations             map[string]string
	repoID                  string
	repoName                string
	repoURL                 string
	repoProvider            string
	noCommitInfo            bool
	// flags lets run tell a passed flag from a defaulted one.
	flags *pflag.FlagSet
	// commitRequiredFor completes "the commit is required to ..."; empty when
	// commit info is optional.
	commitRequiredFor string
}

// checkFlags refuses arguments and shared flags that no attestation accepts.
func (o *CommonAttestationOptions) checkFlags(cmd *cobra.Command, args []string, fingerprint string) error {
	if err := CustomMaximumNArgs(1, args); err != nil {
		return err
	}
	if err := RequireGlobalFlags(global, []string{"Org", "ApiToken"}); err != nil {
		return errorBeforePrintingUsageUnlessLogin(cmd, err)
	}
	if err := MuXRequiredFlags(cmd, []string{"fingerprint", "artifact-type"}, false); err != nil {
		return err
	}
	if err := ValidateSliceValues(o.redactedCommitInfo, allowedCommitRedactionValues); err != nil {
		return fmt.Errorf("%w for --redact-commit-info", err)
	}
	if err := ValidateAttestationArtifactArg(args, o.fingerprintOptions.artifactType, fingerprint); err != nil {
		return ErrorBeforePrintingUsage(cmd, err.Error())
	}
	return ValidateRegistryFlags(cmd, o.fingerprintOptions)
}

func (o *CommonAttestationOptions) run(ctx context.Context, args []string, payload *CommonAttestationPayload) error {
	var err error

	p1, p2, err := parseAttestationNameTemplate(o.attestationNameTemplate)
	if err != nil {
		return fmt.Errorf("failed to parse attestation name: %s", err)
	}
	if p1 != "" && p2 != "" {
		payload.TargetArtifacts = []string{p1}
		payload.AttestationName = p2
	} else {
		payload.AttestationName = p1
	}

	if o.fingerprintOptions.artifactType != "" {
		payload.ArtifactFingerprint, err = GetSha256Digest(ctx, args[0], o.fingerprintOptions, logger)
		if err != nil {
			return fmt.Errorf("failed to calculate artifact fingerprint: %w", err)
		}
	}

	if o.noCommitInfo {
		if o.commitRequiredFor != "" {
			return fmt.Errorf("--no-commit-info cannot be used: the commit is required to %s", o.commitRequiredFor)
		}
		if o.explicit("commit") {
			return fmt.Errorf("--no-commit-info cannot be combined with --commit, whether passed as a flag or set through KOSLI_COMMIT or the config file")
		}
		payload.GitRepoInfo, err = o.explicitGitRepoInfo()
		if err != nil {
			return err
		}
		return o.loadUserDataURLsAndAnnotations(payload)
	}

	if o.commitSHA != "" {
		payload.Commit, err = commitInfoRequest{
			repoRoot:    o.srcRepoRoot,
			sha:         o.commitSHA,
			redacted:    o.redactedCommitInfo,
			flags:       o.flags,
			requiredFor: o.commitRequiredFor,
		}.resolve()
		if err != nil {
			return err
		}
	} else if o.commitRequiredFor != "" {
		return fmt.Errorf("no commit info is available, and the commit is required to %s. Pass --commit", o.commitRequiredFor)
	}

	payload.GitRepoInfo, err = getGitRepoInfoFromEnvironment()
	if err != nil {
		logger.Warn("failed to get git repo info. %s", err.Error())
	}

	if err := validateRepoFlags(o.repoURL, o.repoProvider, o.explicit("repo-url")); err != nil {
		return err
	}
	payload.GitRepoInfo = mergeGitRepoInfo(payload.GitRepoInfo, o.repoID, o.repoName, o.repoURL, o.repoProvider, o.explicit("repository"))

	return o.loadUserDataURLsAndAnnotations(payload)
}

func (o *CommonAttestationOptions) explicit(flag string) bool {
	return o.flags != nil && o.flags.Changed(flag)
}

// explicitGitRepoInfo builds the repo info from the repo flags that were
// passed, leaving out any the CI environment only defaulted: those describe
// the repository the job runs in.
func (o *CommonAttestationOptions) explicitGitRepoInfo() (*gitview.GitRepoInfo, error) {
	passed := func(flag, value string) string {
		if o.explicit(flag) {
			return value
		}
		return ""
	}
	repoID, repoName := passed("repo-id", o.repoID), passed("repository", o.repoName)
	repoURL, repoProvider := passed("repo-url", o.repoURL), passed("repo-provider", o.repoProvider)
	if repoID == "" && repoName == "" && repoURL == "" && repoProvider == "" {
		return nil, nil
	}
	if err := validateRepoFlags(repoURL, repoProvider, true); err != nil {
		return nil, err
	}
	return mergeGitRepoInfo(nil, repoID, repoName, repoURL, repoProvider, true), nil
}

func (o *CommonAttestationOptions) loadUserDataURLsAndAnnotations(payload *CommonAttestationPayload) error {
	var err error
	payload.UserData, err = LoadJsonData(o.userDataFilePath)
	if err != nil {
		return fmt.Errorf("failed to load user data. %s", err)
	}

	// process external urls
	payload.ExternalURLs, err = processExternalURLs(o.externalURLs, o.externalFingerprints)
	if err != nil {
		return err
	}

	// process annotations
	payload.Annotations, err = processAnnotations(o.annotations)
	return err
}

type commitInfoRequest struct {
	repoRoot    string
	sha         string
	redacted    []string
	flags       *pflag.FlagSet
	requiredFor string
}

// lookup reads the commit info from the repository at repoRoot, or returns
// the error from opening it or resolving sha within it.
func (r commitInfoRequest) lookup() (*gitview.CommitInfo, error) {
	gv, err := gitview.New(r.repoRoot)
	if err != nil {
		return nil, err
	}
	return gv.GetCommitInfoFromCommitSHA(r.sha, false, r.redacted)
}

func (r commitInfoRequest) commitExplicit() bool {
	return r.flags != nil && r.flags.Changed("commit")
}

// repoRootExplicit is true only when --repo-root carries a value other than
// its "." default: bindFlags marks a config or env value as Changed even when
// it equals the default, and "." itself asks for nothing.
func (r commitInfoRequest) repoRootExplicit() bool {
	return r.flags != nil && r.flags.Changed("repo-root") && r.repoRoot != "."
}

// resolve returns nil, nil when the lookup fails but nothing was asked for
// explicitly and the command can do without the commit: a CI-defaulted
// --commit must not fail a job with no checked-out repository
// (kosli-dev/server#6094). An unresolvable commit, as in a shallow clone,
// deliberately takes the same route.
func (r commitInfoRequest) resolve() (*gitview.BasicCommitInfo, error) {
	commitInfo, err := r.lookup()
	if err == nil {
		return &commitInfo.BasicCommitInfo, nil
	}

	describedCommit := "--commit " + r.sha
	if !r.commitExplicit() {
		describedCommit += " (defaulted from the CI environment)"
	}
	switch {
	case r.requiredFor != "":
		return nil, fmt.Errorf("failed to get commit info for %s: %s. The commit is required to %s, so point --repo-root at a repository containing it", describedCommit, err, r.requiredFor)
	case r.commitExplicit() || r.repoRootExplicit():
		return nil, fmt.Errorf("failed to get commit info for %s: %s. Point --repo-root at a repository containing it", describedCommit, err)
	}
	logger.Warn("proceeding without commit info: %s could not be read: %s.", describedCommit, err)
	logger.Warn("Kosli binds an attestation reported before its artifact through this commit, so point --repo-root at a repository containing it if that binding is needed.")
	return nil, nil
}

// mergeGitRepoInfo applies flag overrides onto base (which may be nil) and
// returns nil if ID, Name, or URL is still empty after merging, so that the
// field is omitted from the JSON payload.
//
// --repository only overrides the CI-detected name when set explicitly (or when
// base has none), so its short default doesn't clobber the fuller CI value
// An explicit --repository points at a
// (possibly different) repo, so any CI-detected NamespacePath/AdditionalInfo
// is cleared along with it rather than left describing the old one.
func mergeGitRepoInfo(base *gitview.GitRepoInfo, repoID, repoName, repoURL, repoProvider string, repoNameExplicit bool) *gitview.GitRepoInfo {
	if base == nil {
		base = &gitview.GitRepoInfo{}
	}
	if repoID != "" {
		base.ID = repoID
	}
	if repoName != "" && repoNameExplicit {
		base.Name = repoName
		base.NamespacePath = nil
		base.AdditionalInfo = nil
	} else if repoName != "" && base.Name == "" {
		base.Name = repoName
	}
	if repoURL != "" {
		base.URL = repoURL
	}
	if repoProvider != "" {
		base.Provider = repoProvider
	}
	if base.ID == "" || base.Name == "" || base.URL == "" {
		logger.Warn("Repo information will not be reported as ID, Name and URL are required.")
		return nil
	}
	return base
}

// repoProviderList is the single source of truth for the --repo-provider
// allowed values
const repoProviderList = "github, gitlab, bitbucket, bitbucket_cloud, bitbucket_dc, azure-devops, azure_devops_services, azure_devops_server, git, subversion"

var allowedRepoProviders = func() map[string]struct{} {
	m := make(map[string]struct{})
	for _, provider := range strings.Split(repoProviderList, ", ") {
		m[provider] = struct{}{}
	}
	return m
}()

func validateRepoFlags(repoURL, repoProvider string, validateURL bool) error {
	if repoURL != "" && validateURL {
		parsed, err := url.Parse(repoURL)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			return fmt.Errorf("--repo-url '%s' is not a valid URL", repoURL)
		}
	}
	if repoProvider != "" {
		if _, ok := allowedRepoProviders[repoProvider]; !ok {
			return fmt.Errorf("--repo-provider '%s' is not allowed. Must be one of: %s", repoProvider, repoProviderList)
		}
	}
	return nil
}

// annotationKeyRegexp is compiled once, so processAnnotations does not re-compile a
// constant pattern for every annotation key it checks.
var annotationKeyRegexp = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

func processAnnotations(annotations map[string]string) (map[string]string, error) {
	for label := range annotations {
		if !annotationKeyRegexp.MatchString(label) {
			return nil, fmt.Errorf("--annotate flag should be in the format key=value. Invalid key: '%s'. Key can only contain [A-Za-z0-9_]", label)
		}
	}
	return annotations, nil
}

func processExternalURLs(externalURLs, externalFingerprints map[string]string) (map[string]*URLInfo, error) {
	processedExternalURLs := make(map[string]*URLInfo)
	if len(externalFingerprints) > len(externalURLs) {
		return processedExternalURLs, fmt.Errorf("--external-fingerprints have labels that don't have a URL in --external-url")
	}

	for label, url := range externalURLs {
		processedExternalURLs[label] = &URLInfo{Href: url}
	}
	for label, fingerprint := range externalFingerprints {
		if urlInfo, exists := processedExternalURLs[label]; exists {
			urlInfo.Fingerprint = fingerprint
		} else {
			return processedExternalURLs, fmt.Errorf("%s in --external-fingerprint does not match any labels in --external-url", label)
		}
	}
	return processedExternalURLs, nil
}

func parseAttestationNameTemplate(template string) (string, string, error) {
	p1, p2, found := strings.Cut(template, ".")
	// No dot: treat the whole string as the attestation name
	if !found {
		return template, "", nil
	}
	// Reject empty sides (e.g. ".foo", "foo.") or multiple dots (e.g. "foo.bar.baz")
	if p1 == "" || p2 == "" || strings.Contains(p2, ".") {
		return "", "", fmt.Errorf("invalid attestation name format: %s", template)
	}
	return p1, p2, nil
}

func getGitRepoInfoFromEnvironment() (*gitview.GitRepoInfo, error) {
	ci := WhichCI()
	switch ci {
	case github:
		return getGitRepoInfoFromGitHub(), nil
	case gitlab:
		return getGitRepoInfoFromGitLab(), nil
	case bitbucket:
		return getGitRepoInfoFromBitbucket(), nil
	case azureDevops:
		return getGitRepoInfoFromAzureDevops(), nil
	case circleci:
		return getGitRepoInfoFromCircleci(), nil
	// case codeBuild:
	// 	return getGitRepoInfoFromCodeBuild(), nil
	case unknown:
		return nil, nil
	}
	return nil, fmt.Errorf("unsupported CI: %s", ci)
}

func getGitRepoInfoFromGitHub() *gitview.GitRepoInfo {
	return &gitview.GitRepoInfo{
		URL:      fmt.Sprintf("%s/%s", os.Getenv("GITHUB_SERVER_URL"), os.Getenv("GITHUB_REPOSITORY")),
		Name:     os.Getenv("GITHUB_REPOSITORY"),
		ID:       os.Getenv("GITHUB_REPOSITORY_ID"),
		Provider: "github",
	}
}

func getGitRepoInfoFromGitLab() *gitview.GitRepoInfo {
	return &gitview.GitRepoInfo{
		URL:           os.Getenv("CI_PROJECT_URL"),
		Name:          os.Getenv("CI_PROJECT_PATH"),
		ID:            os.Getenv("CI_PROJECT_ID"),
		Description:   os.Getenv("CI_PROJECT_DESCRIPTION"),
		Provider:      "gitlab",
		NamespacePath: splitNonEmpty(os.Getenv("CI_PROJECT_NAMESPACE")),
	}
}

func getGitRepoInfoFromBitbucket() *gitview.GitRepoInfo {
	repoFullName := os.Getenv("BITBUCKET_REPO_FULL_NAME")
	workspace, _, hasWorkspace := strings.Cut(repoFullName, "/")
	if !hasWorkspace {
		workspace = ""
	}

	var additionalInfo map[string]any
	if projectKey := os.Getenv("BITBUCKET_PROJECT_KEY"); projectKey != "" {
		additionalInfo = map[string]any{"project_key": projectKey}
	}

	return &gitview.GitRepoInfo{
		URL:  os.Getenv("BITBUCKET_GIT_HTTP_ORIGIN"),
		Name: repoFullName,
		ID:   os.Getenv("BITBUCKET_REPO_UUID"),
		// Bitbucket Pipelines exists for Bitbucket Cloud only, so this is
		// a known fact rather than a heuristic. Self-hosted Data Center users
		// run a different CI and must pass --repo-provider bitbucket_dc themselves.
		Provider: "bitbucket_cloud",
		// Bitbucket's workspace is the only path segment ahead of the repo itself
		// (the project key is a separate, non-hierarchical grouping within a
		// workspace, so it goes in AdditionalInfo rather than NamespacePath).
		NamespacePath:  splitNonEmpty(workspace),
		AdditionalInfo: additionalInfo,
	}
}

func getGitRepoInfoFromAzureDevops() *gitview.GitRepoInfo {
	buildRepositoryProvider := os.Getenv("BUILD_REPOSITORY_PROVIDER")
	repoName := os.Getenv("BUILD_REPOSITORY_NAME")
	teamProject := os.Getenv("SYSTEM_TEAMPROJECT")
	collectionURI := parseAzureCollectionURI()

	info := &gitview.GitRepoInfo{
		URL:      os.Getenv("BUILD_REPOSITORY_URI"),
		Name:     repoName,
		ID:       os.Getenv("BUILD_REPOSITORY_ID"),
		Provider: azureRepoProvider(buildRepositoryProvider, collectionURI),
	}

	// Only genuine Azure Repos Git repos (TfsGit) get a composed path; other
	// sources keep the bare BUILD_REPOSITORY_NAME. Empty ⇒ older agent, assume TfsGit.
	// repoName == "" is left bare too (rather than composing a trailing-slash
	// "collection/project/" name) so mergeGitRepoInfo's empty-Name guard applies.
	switch buildRepositoryProvider {
	case "TfsGit", "":
		if repoName != "" && collectionURI.valid && collectionURI.collection != "" && teamProject != "" {
			info.NamespacePath = []string{collectionURI.collection, teamProject}
			info.Name = strings.Join(append(info.NamespacePath, repoName), "/")
		}
	}

	return info
}

// azureRepoProvider maps BUILD_REPOSITORY_PROVIDER to a Kosli repo provider.
// Anything not recognised as an external source (including TFVC and unmapped
// values) is treated as Azure DevOps-hosted and refined via collectionURI.
// Shared with the --repo-provider flag default so the two can't disagree.
func azureRepoProvider(buildRepositoryProvider string, collectionURI azureCollectionURI) string {
	switch buildRepositoryProvider {
	case "GitHub", "GitHubEnterprise":
		return "github"
	case "Bitbucket":
		return "bitbucket_cloud"
	case "Git":
		return "git"
	case "Svn":
		return "subversion"
	default:
		if !collectionURI.valid {
			return "azure-devops"
		}
		if collectionURI.isServices {
			return "azure_devops_services"
		}
		return "azure_devops_server"
	}
}

// splitNonEmpty splits s on "/", returning nil for an empty string so the
// NamespacePath field is omitted from the JSON payload rather than sent as [""].
func splitNonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "/")
}

// azureCollectionURI holds the pieces derived from parsing SYSTEM_COLLECTIONURI
// once, shared by provider refinement (services vs on-prem server) and
// namespace/name composition so the two can't classify the same URI
// differently.
type azureCollectionURI struct {
	valid      bool   // URI parsed and had a non-empty host
	isServices bool   // cloud-hosted Services host, vs on-prem Server
	collection string // org/collection name; empty if it couldn't be determined
}

// parseAzureCollectionURI classifies SYSTEM_COLLECTIONURI's host as
// cloud-hosted Services (*.dev.azure.com or the legacy
// *.visualstudio.com) vs on-prem Server, and extracts the collection/org name.
//
// On *.visualstudio.com hosts the org name is the first label of the
// subdomain, not a path segment. Everywhere else (dev.azure.com/MyOrg, on-prem Server
// collection URIs) the collection is the last path segment.
func parseAzureCollectionURI() azureCollectionURI {
	parsed, err := url.Parse(os.Getenv("SYSTEM_COLLECTIONURI"))
	if err != nil || parsed.Host == "" {
		return azureCollectionURI{}
	}

	host := strings.ToLower(parsed.Host)
	result := azureCollectionURI{valid: true}

	if strings.HasSuffix(host, ".visualstudio.com") {
		result.isServices = true
		result.collection, _, _ = strings.Cut(host, ".")
		return result
	}

	result.isServices = host == "dev.azure.com" || strings.HasSuffix(host, ".dev.azure.com")
	segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	result.collection = segments[len(segments)-1]
	return result
}

func getGitRepoInfoFromCircleci() *gitview.GitRepoInfo {
	return &gitview.GitRepoInfo{
		URL:      os.Getenv("CIRCLE_REPOSITORY_URL"),
		Name:     os.Getenv("CIRCLE_PROJECT_REPONAME"),
		Provider: "circleci",
	}
}
