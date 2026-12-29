package azure

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/containers/azcontainerregistry"
	armappservice "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/appservice/armappservice/v2"
	"github.com/distribution/reference"
	"github.com/kosli-dev/cli/internal/digest"
	"github.com/kosli-dev/cli/internal/filters"
	"github.com/kosli-dev/cli/internal/logger"
	"github.com/kosli-dev/cli/internal/requests"
	"github.com/kosli-dev/cli/internal/server"
	"github.com/kosli-dev/cli/internal/utils"
)

type AzureStaticCredentials struct {
	TenantId          string
	ClientId          string
	ClientSecret      string
	SubscriptionId    string
	ResourceGroupName string
	DownloadLogsAsZip bool
	DigestsSource     string
	// Cloud is "public", "china" or "usgov"; empty means "public".
	Cloud string
	// AuthorityHost and ResourceManagerURL replace the cloud's endpoints when
	// set, for a stand-in or a private cloud.
	AuthorityHost      string
	ResourceManagerURL string
}

type AzureClient struct {
	Credentials       AzureStaticCredentials
	AppServiceFactory *armappservice.ClientFactory
	// acrClientOptions is nil in production. Tests set it so the ACR arm can be
	// driven against a fake registry without package-level state.
	acrClientOptions *azcontainerregistry.ClientOptions
	// dockerLogsForApp is a test seam; nil falls back to GetDockerLogsForApp.
	dockerLogsForApp func(ctx context.Context, appServiceName string, logger *logger.Logger) ([][]byte, error)
	credential       azcore.TokenCredential
	cloud            cloud.Configuration
	// transport carries the Kudu download as well as the SDK's requests; nil
	// means the SDK's own default client, and kuduClient's client for the
	// download.
	transport policy.Transporter
}

// AppData represents the harvested Azure service app and function app data
type AppData struct {
	AppName       string            `json:"app_name"`
	AppKind       string            `json:"app_kind"`
	DigestsSource string            `json:"digests_source"`
	Digests       map[string]string `json:"digests"`
	StartedAt     int64             `json:"creationTimestamp"`
	// SiteID is the app's Azure resource ID, which only the --generic report has a place for.
	SiteID string `json:"-"`
}

// AzureAppsRequest represents the PUT request body to be sent to Kosli from CLI
type AzureAppsRequest struct {
	Artifacts []*AppData `json:"artifacts"`
}

// These are for handling temporary 503 errors so that they do not fail the whole command
var ErrAppUnavailable = errors.New("app is unavailable (503)")

func warnAboutDigestsSource(digestsSource string, logger *logger.Logger) {
	if digestsSource != "logs" {
		return
	}
	logger.Warn("--digests-source logs reads each app's image digest from its docker log, which the running container can also write to; a compromised container may misreport its image. Prefer --digests-source acr where the registry allows it")
}

// GetAzureAppsData fingerprints the running apps in the resource group that
// filter includes. A nil filter includes every app.
func (staticCreds *AzureStaticCredentials) GetAzureAppsData(ctx context.Context, filter *filters.CompiledResourceFilter, logger *logger.Logger) (appsData []*AppData, err error) {
	return staticCreds.getAzureAppsData(ctx, filter, nil, logger)
}

func (staticCreds *AzureStaticCredentials) getAzureAppsData(ctx context.Context, filter *filters.CompiledResourceFilter, transport policy.Transporter, logger *logger.Logger) (appsData []*AppData, err error) {
	warnAboutDigestsSource(staticCreds.DigestsSource, logger)

	azureClient, err := staticCreds.newAzureClient(transport)
	if err != nil {
		return nil, err
	}

	appsInfo, err := azureClient.GetAppsListForResourceGroup(ctx)
	if err != nil {
		return nil, err
	}

	logger.Debug("found %d apps in the resource group %s", len(appsInfo), staticCreds.ResourceGroupName)
	logger.Debug("Found apps:")
	for _, app := range appsInfo {
		logger.Debug("  app Name=%s", *app.Name)
	}

	// Before fingerprinting, so an excluded app cannot fail the run.
	appsInfo, err = filterApps(appsInfo, filter, logger)
	if err != nil {
		return nil, err
	}

	// run concurrently
	var wg sync.WaitGroup
	errs := make(chan error, 1) // Buffered only for the first error
	appsChan := make(chan *AppData, len(appsInfo))
	appsCtx, cancel := context.WithCancel(ctx)
	defer cancel() // Make sure it's called to release resources even if no errors

	for _, app := range appsInfo {
		wg.Add(1)
		go func(app *armappservice.Site) {
			defer wg.Done()

			select {
			case <-appsCtx.Done():
				return // Error somewhere, terminate
			default: // Default is a must to avoid blocking
			}

			if strings.ToLower(*app.Properties.State) != "running" {
				logger.Debug("app %s is not running, skipping from report", *app.Name)
				return
			}

			data, err := azureClient.NewAppData(appsCtx, app, logger)
			if err != nil {
				// One app's error cancels the run, so say which app it was. Wrapped
				// here rather than at each return so every path is covered once.
				err = fmt.Errorf("app [%s]: %w", *app.Name, err)
				select {
				case errs <- err:
				default:
				}
				cancel() // send cancel signal to goroutines
				return
			}

			if !data.IsEmpty() {
				data.SiteID = value(app.ID)
				appsChan <- &data
			}
		}(app)
	}

	wg.Wait()
	close(appsChan)

	if err := ctx.Err(); err != nil {
		return appsData, err
	}
	// Return (first) error, if any:
	select {
	case err := <-errs:
		return appsData, err
	default:
	}

	for app := range appsChan {
		appsData = append(appsData, app)
	}

	if appsData == nil {
		appsData = make([]*AppData, 0)
	}
	return appsData, nil
}

// filterApps keeps the apps whose name filter includes, reading nothing but
// the name. A nil filter keeps every app.
func filterApps(apps []*armappservice.Site, filter *filters.CompiledResourceFilter, logger *logger.Logger) ([]*armappservice.Site, error) {
	if filter == nil {
		return apps, nil
	}
	kept := make([]*armappservice.Site, 0, len(apps))
	for _, app := range apps {
		included, err := filter.ShouldInclude(*app.Name)
		if err != nil {
			return nil, err
		}
		if !included {
			logger.Debug("app %s is filtered out, skipping from report", *app.Name)
			continue
		}
		kept = append(kept, app)
	}
	filter.WarnIfLeftOutAll(len(apps), len(kept), "apps in the resource group", logger)
	return kept, nil
}

func (azureClient *AzureClient) NewAppData(ctx context.Context, app *armappservice.Site, logger *logger.Logger) (AppData, error) {
	// Construct and return AppData for the provided armappservice.Site

	// get image name from "DOCKER|tookyregistry.azurecr.io/tookyregistry/tooky/sha256:cb29a6"
	linuxFxVersion := strings.Split(*app.Properties.SiteConfig.LinuxFxVersion, "|")
	notDocker := len(linuxFxVersion) != 2 || linuxFxVersion[0] != "DOCKER"
	if notDocker {
		return azureClient.fingerprintZipService(ctx, app, logger)
	} else {
		return azureClient.fingerprintDockerService(ctx, app, logger, linuxFxVersion[1])
	}
}

// kuduToken is a token Kudu accepts in the chosen cloud.
func (azureClient *AzureClient) kuduToken(ctx context.Context) (string, error) {
	resource, ok := kuduResources[azureClient.Credentials.cloudName()]
	if !ok {
		return "", fmt.Errorf("no Kudu token resource is known for Azure cloud [%s]", azureClient.Credentials.cloudName())
	}
	// A resource's trailing slash is kept, so the token's audience is that
	// resource exactly.
	token, err := azureClient.credential.GetToken(ctx, policy.TokenRequestOptions{
		Scopes: []string{resource + "/.default"},
	})
	if err != nil {
		return "", err
	}
	return token.Token, nil
}

// kuduHost is the site's Kudu (SCM) host name, which differs per cloud.
func kuduHost(app *armappservice.Site) (string, error) {
	if app.Properties != nil {
		for _, state := range app.Properties.HostNameSSLStates {
			if state != nil && state.HostType != nil && *state.HostType == armappservice.HostTypeRepository &&
				state.Name != nil && *state.Name != "" {
				return *state.Name, nil
			}
		}
	}
	return "", fmt.Errorf("app [%s] lists no Repository host name, so its deployed package cannot be downloaded from Kudu", *app.Name)
}

// trustedKuduHost is the site's Kudu host, which the bearer token is sent to.
// The site list comes from Azure unless --azure-resource-manager-url replaces
// it, so the host must then be the app's own SCM host in the cloud.
func (azureClient *AzureClient) trustedKuduHost(app *armappservice.Site) (string, error) {
	host, err := kuduHost(app)
	if err != nil {
		return "", err
	}
	if azureClient.Credentials.ResourceManagerURL != "" {
		return host, nil
	}
	if err := checkKuduHost(azureClient.Credentials.cloudName(), *app.Name, host); err != nil {
		return "", err
	}
	return host, nil
}

// kuduClient sends the Kudu download through transport, and follows a redirect
// only on the Kudu host's origin, since the download carries the bearer token.
// A transport that is not an *http.Client is a test's, and is used as it is.
func kuduClient(transport policy.Transporter) policy.Transporter {
	client, ok := transport.(*http.Client)
	if !ok && transport != nil {
		return transport
	}
	var held http.Client
	if ok {
		held = *client
	}
	held.CheckRedirect = requests.CheckSameOriginRedirect
	return &held
}

// downloadAppPackage downloads the zip package of a non-docker web app
func (azureClient *AzureClient) downloadAppPackage(ctx context.Context, appName, host, bearerToken, destination string) error {
	kuduZipURL := (&url.URL{Scheme: "https", Host: host, Path: "/api/zip/site/wwwroot/"}).String()
	req, err := http.NewRequestWithContext(ctx, "GET", kuduZipURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+bearerToken)

	resp, err := kuduClient(azureClient.transport).Do(req)
	if err != nil {
		return err
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			// Log warning for cleanup error
			fmt.Printf("warning: failed to close response body: %v\n", err)
		}
	}()
	if resp.StatusCode == http.StatusServiceUnavailable {
		return ErrAppUnavailable
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to download package for app [%s]: %s", appName, resp.Status)
	}

	out, err := os.Create(destination)
	if err != nil {
		return err
	}
	defer func() {
		if err := out.Close(); err != nil {
			// Log warning for cleanup error
			fmt.Printf("warning: failed to close file %s: %v\n", destination, err)
		}
	}()

	_, err = io.Copy(out, resp.Body)
	if err != nil {
		return err
	}
	return nil
}

func (azureClient *AzureClient) fingerprintZipService(ctx context.Context, app *armappservice.Site, logger *logger.Logger) (AppData, error) {
	host, err := azureClient.trustedKuduHost(app)
	if err != nil {
		return AppData{}, err
	}
	token, err := azureClient.kuduToken(ctx)
	if err != nil {
		return AppData{}, err
	}
	// download package
	tmpDir, err := os.MkdirTemp("", "*")
	if err != nil {
		return AppData{}, err
	}
	defer func() {
		if err := os.RemoveAll(tmpDir); err != nil {
			logger.Warn("failed to remove temp dir %s: %v", tmpDir, err)
		}
	}()

	packagePath := filepath.Join(tmpDir, *app.Name+".zip")
	err = azureClient.downloadAppPackage(ctx, *app.Name, host, token, packagePath)
	if err != nil {
		if err == ErrAppUnavailable {
			logger.Debug("app %s is unavailable (503), skipping", *app.Name)
			return AppData{}, nil
		}
		return AppData{}, err
	}

	// unzip the downloaded package
	destDir := filepath.Join(tmpDir, "extracted")
	err = unzip(packagePath, destDir, logger)
	if err != nil {
		return AppData{}, fmt.Errorf("failed to unzip the downloaded package: %w", err)
	}

	//  fingerprint the downloaded and unzipped package
	ps := &server.PathsSpec{
		Version: 1,
		Artifacts: map[string]server.ArtifactPathSpec{
			*app.Name: {
				Path: destDir,
			},
		},
	}

	artifacts, err := server.CreatePathsArtifactsData(ps, logger)
	if err != nil {
		return AppData{}, err
	}

	// webAppsClient := azureClient.AppServiceFactory.NewWebAppsClient()
	// deploymentsPager := webAppsClient.NewListDeploymentsPager(resourceGroupName, *app.Name, &armappservice.WebAppsClientListDeploymentsOptions{})
	// var deploymentsInfo []*armappservice.Deployment
	// ctx := context.Background()
	// for deploymentsPager.More() {
	// 	response, err := deploymentsPager.NextPage(ctx)
	// 	if err != nil {
	// 		return AppData{}, err
	// 	}
	// 	deploymentsInfo = append(deploymentsInfo, response.Value...)
	// }
	// var startedAt int64
	// var deploymentTime *time.Time
	// for _, deploymentInfo := range deploymentsInfo {
	// 	if *deploymentInfo.Properties.Active {
	// 		deploymentTime = deploymentInfo.Properties.StartTime
	// 	}
	// }
	// if deploymentTime != nil {
	// 	startedAt = deploymentTime.Unix()
	// }
	return AppData{AppName: *app.Name, AppKind: *app.Kind, DigestsSource: "kosli-cli", Digests: artifacts[0].Digests, StartedAt: 0}, nil
}

// unzip extracts a zip archive to a specified destination directory.
func unzip(zipFile, destDir string, logger *logger.Logger) error {
	r, err := zip.OpenReader(zipFile)
	if err != nil {
		return err
	}
	defer func() {
		if err := r.Close(); err != nil {
			// Log warning for cleanup error
			logger.Warn("failed to close zip reader: %v", err)
		}
	}()

	// Resolved path to the entry name that produced it, so a collision can name
	// both sides.
	extracted := make(map[string]string, len(r.File))

	for _, f := range r.File {
		// The entry name comes from the deployed package, which anyone able to
		// deploy the app controls, so it must not be able to leave destDir.
		filePath, err := utils.ContainedPath(destDir, f.Name)
		if errors.Is(err, utils.ErrNamesNoFile) && f.FileInfo().IsDir() {
			// A "./" entry names destDir itself; there is nothing to create.
			continue
		}
		if err != nil {
			// One app's error cancels the whole run and .kosli_ignore is only read
			// after extraction, so the remedy is a changed package or --exclude.
			return fmt.Errorf("zip entry %w; the package cannot be extracted safely, so no app in the environment is reported until this app is redeployed without that entry or left out with --exclude", err)
		}

		if err := extractZipEntry(f, filePath, extracted, logger); err != nil {
			return fmt.Errorf("zip entry [%s]: %w", f.Name, err)
		}
	}
	return nil
}

// extractZipEntry writes one entry to filePath, which the caller has already
// checked stays inside the destination directory, and records it in extracted.
func extractZipEntry(f *zip.File, filePath string, extracted map[string]string, logger *logger.Logger) error {
	isDir := f.FileInfo().IsDir()

	// Legal in a zip, impossible on disk: one name as both a file and a
	// directory. Checked up front so the message names this entry rather than
	// whichever filesystem call happens to fail, and fails the same way on
	// every platform.
	if existing, statErr := os.Lstat(filePath); statErr == nil && existing.IsDir() != isDir {
		if existing.IsDir() {
			return errors.New("was already extracted as a directory")
		}
		return errors.New("was already extracted as a file")
	}

	dir := filePath
	if !isDir {
		dir = filepath.Dir(filePath)
	}
	err := os.MkdirAll(dir, 0o700)
	if errors.Is(err, syscall.ENOTDIR) {
		// A file "a" and an entry under "a/".
		return errors.New("one of its parent directories was already extracted as a file")
	}
	if err != nil {
		return err
	}
	if isDir {
		return nil
	}

	// The tree is deleted once fingerprinted and the fingerprint never reads a
	// mode, so a constant is safe: it keeps a zero-mode entry readable and
	// drops setuid, setgid and sticky, which os.OpenFile would honour.
	// Writing every entry through OpenFile, never os.Symlink, is what keeps a
	// symlink entry from becoming a real symlink. Name containment does not
	// survive one, since a later entry or the fingerprinter would follow it
	// out of the destination.
	// Legal in a zip, and containment collapses "x", "/x" and "./x" onto one
	// path, but overwriting would fingerprint the package without the first
	// entry. This fails the same way on every platform.
	if first, dup := extracted[filePath]; dup {
		return fmt.Errorf("resolves to the same local path as entry [%s]", first)
	}
	destFile, err := os.OpenFile(filePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		// No recorded entry resolves here, so the filesystem itself equates two
		// names: case, or Unicode form, on macOS and Windows. Moving the
		// snapshot is the operator's only remedy.
		return errors.New("collides with an earlier entry whose name this filesystem treats as the same, such as one differing only in case; run the snapshot on a case-sensitive filesystem")
	}
	if err != nil {
		return err
	}
	extracted[filePath] = f.Name

	zipFile, err := f.Open()
	if err != nil {
		if closeErr := destFile.Close(); closeErr != nil {
			logger.Warn("failed to close destination file %s: %v", filePath, closeErr)
		}
		return err
	}

	_, err = io.Copy(destFile, zipFile)

	// A write error can surface only at Close, and an entry truncated that
	// way would be fingerprinted as if it were complete.
	if closeErr := destFile.Close(); closeErr != nil {
		logger.Warn("failed to close destination file %s: %v", filePath, closeErr)
		if err == nil {
			err = closeErr
		}
	}
	if closeErr := zipFile.Close(); closeErr != nil {
		logger.Warn("failed to close zip file: %v", closeErr)
	}

	return err
}

func (azureClient *AzureClient) fingerprintDockerService(ctx context.Context, app *armappservice.Site, logger *logger.Logger, imageName string) (AppData, error) {
	var fingerprint string
	var startedAt int64
	var fingerprintSource string
	var err error

	if azureClient.Credentials.DigestsSource == "acr" {
		fingerprintSource = "acr"
		fingerprint, err = azureClient.GetImageFingerprint(ctx, imageName, logger)
		// Handle exception when image is not found in the registry but is found in the environment
		if err != nil {
			return AppData{}, err
		}
	} else {
		fingerprintSource = "logs"
		fetchLogs := azureClient.dockerLogsForApp
		if fetchLogs == nil {
			fetchLogs = azureClient.GetDockerLogsForApp
		}
		logs, err := fetchLogs(ctx, *app.Name, logger)
		if err != nil {
			return AppData{}, err
		}
		// An archive gives a log per machine, and the app is reported as the
		// machine that became ready last runs it.
		for _, log := range logs {
			logFingerprint, logStartedAt := extractImageFingerprintAndStartedTimestampFromLogs(log, *app.Name, imageName, logger)
			if logFingerprint != "" && (fingerprint == "" || logStartedAt > startedAt) {
				fingerprint, startedAt = logFingerprint, logStartedAt
			}
		}
		if fingerprint == "" {
			logger.Warn("no platform-written image digest found in the docker log for app [%s]; it is reported without a fingerprint. The container may not have started within the log window, or the platform may log its start differently for this app kind; --digests-source acr reads the digest from the registry instead", *app.Name)
		}
	}

	logger.Debug("For app %s found: image=%s, fingerprint=%s, startedAt=%d", *app.Name, imageName, fingerprint, startedAt)

	return AppData{AppName: *app.Name, AppKind: *app.Kind, DigestsSource: fingerprintSource, Digests: map[string]string{imageName: fingerprint}, StartedAt: startedAt}, nil
}

// acrLoginServerSuffixes are the Azure Container Registry login-server suffixes
// for the public, China and US Government clouds. The Azure SDK publishes only
// the token audience per cloud, not the login-server suffix.
var acrLoginServerSuffixes = []string{".azurecr.io", ".azurecr.cn", ".azurecr.us"}

// isACRLoginServer reports whether domain is an Azure Container Registry login
// server, matching on a whole label so that "azurecr.io.example.com" is not one.
func isACRLoginServer(domain string) bool {
	h := requests.LowerHost(domain)
	if hostWithoutPort, _, err := net.SplitHostPort(h); err == nil {
		h = hostWithoutPort
	}
	for _, suffix := range acrLoginServerSuffixes {
		if len(h) > len(suffix) && strings.HasSuffix(h, suffix) {
			return true
		}
	}
	return false
}

// fingerprintPlan is how one image reference will be resolved. It is decided
// before anything is contacted, so a test can assert every value that crosses
// the boundary rather than only which resolver ran.
type fingerprintPlan struct {
	// domain is the registry the reference names, as the parser reports it.
	domain string
	// reference is the canonical form handed to a resolver. Classification and
	// resolution use this same value, so they cannot disagree about the host.
	reference string
	// repoPath and tagOrDigest address the manifest on the ACR arm.
	repoPath    string
	tagOrDigest string
	// pinnedFingerprint is the sha256 hex a digest-pinned reference claims, or
	// empty when the reference is not pinned.
	pinnedFingerprint string
}

// planImageFingerprint decides how an App Service image reference is resolved.
//
// The reference is parsed with the same normalising parser the registry clients
// use rather than being split by hand, because a hand-rolled split can be talked
// into disagreeing with the client about which host it named:
// "reg.azurecr.io:443@attacker.example/repo:tag" passes a suffix check on the
// registry component but resolves to attacker.example as a URL. The parser
// rejects it.
//
// Only an Azure Container Registry login server gets the Azure credential, so
// the domain this reports is what keeps that credential away from a registry
// named in an app's own configuration.
func planImageFingerprint(imageName string) (fingerprintPlan, error) {
	named, err := reference.ParseNormalizedNamed(imageName)
	if err != nil {
		return fingerprintPlan{}, fmt.Errorf("failed to parse the image name [%s]: %w", imageName, err)
	}

	var plan fingerprintPlan

	if digested, ok := named.(reference.Digested); ok {
		// A reference pinned to an algorithm Kosli cannot fingerprint can never
		// match, so reject it here rather than after a pointless round trip.
		plan.pinnedFingerprint, err = digest.Sha256Fingerprint(digested.Digest())
		if err != nil {
			return fingerprintPlan{}, fmt.Errorf("image [%s] is pinned to a digest Kosli cannot use: %w", imageName, err)
		}
		// A digest is authoritative when a reference carries both, so drop
		// the tag.
		named, err = reference.WithDigest(reference.TrimNamed(named), digested.Digest())
		if err != nil {
			return fingerprintPlan{}, fmt.Errorf("failed to normalise the image name [%s]: %w", imageName, err)
		}
		plan.tagOrDigest = digested.Digest().String()
	} else {
		named = reference.TagNameOnly(named)
		tagged, ok := named.(reference.Tagged)
		if !ok {
			return fingerprintPlan{}, fmt.Errorf("image [%s] names neither a tag nor a digest", imageName)
		}
		plan.tagOrDigest = tagged.Tag()
	}

	plan.domain = reference.Domain(named)
	plan.repoPath = reference.Path(named)
	plan.reference = named.String()

	return plan, nil
}

// GetImageFingerprint resolves the fingerprint of a container image referenced
// by a Web App. The registry comes from the app's own configuration, which
// anyone with write access to that app controls, so the Azure credential is
// attached only for an Azure Container Registry login server.
func (azureClient *AzureClient) GetImageFingerprint(ctx context.Context, imageName string, logger *logger.Logger) (string, error) {
	plan, err := planImageFingerprint(imageName)
	if err != nil {
		return "", err
	}

	var fingerprint string
	if isACRLoginServer(plan.domain) {
		fingerprint, err = azureClient.acrImageFingerprint(ctx, plan, azureClient.acrClientOptions, logger)
	} else {
		fingerprint, err = anonymousImageFingerprint(ctx, plan, logger)
	}
	if err != nil {
		return "", err
	}

	// A pinned reference is a claim about which image is deployed, and neither
	// resolver checks the digest it is given against the one it gets back, so
	// hold the registry to it here.
	if plan.pinnedFingerprint != "" && fingerprint != plan.pinnedFingerprint {
		return "", fmt.Errorf("image [%s] is pinned to digest sha256:%s but [%s] reported sha256:%s", plan.reference, plan.pinnedFingerprint, plan.domain, fingerprint)
	}

	return fingerprint, nil
}

// acrImageFingerprint reads a fingerprint from Azure Container Registry using
// the Azure credential supplied to Kosli.
// clientOptions is nil in production; tests pass options carrying a transport
// pointed at a fake registry, so the arm is exercised without package-level state.
func (azureClient *AzureClient) acrImageFingerprint(ctx context.Context, plan fingerprintPlan, clientOptions *azcontainerregistry.ClientOptions, logger *logger.Logger) (string, error) {
	cfg, err := azureClient.Credentials.CloudConfiguration()
	if err != nil {
		return "", err
	}

	var transport policy.Transporter
	if clientOptions != nil {
		transport = clientOptions.Transport
	}
	credentials, err := azureClient.acrCredential(cfg, transport)
	if err != nil {
		return "", err
	}

	acrClient, err := azcontainerregistry.NewClient("https://"+plan.domain, credentials, acrOptionsForCloud(cfg, clientOptions))
	if err != nil {
		return "", err
	}

	manifestRes, err := acrClient.GetManifest(ctx, plan.repoPath, plan.tagOrDigest,
		&azcontainerregistry.ClientGetManifestOptions{Accept: to.Ptr("application/vnd.docker.distribution.manifest.v2+json")})
	if err != nil {
		return "", err
	}
	if manifestRes.ManifestData != nil {
		defer func() {
			if err := manifestRes.ManifestData.Close(); err != nil {
				logger.Warn("failed to close the manifest response for image %s: %v", plan.reference, err)
			}
		}()
	}
	if manifestRes.DockerContentDigest == nil {
		return "", fmt.Errorf("no digest returned for image [%s]", plan.reference)
	}

	fingerprint, err := digest.Sha256FingerprintFromDigest(*manifestRes.DockerContentDigest)
	if err != nil {
		return "", fmt.Errorf("registry reported a digest Kosli cannot use for image [%s]: %w", plan.reference, err)
	}

	logger.Debug("For image '%s' got fingerprint '%s' from ACR", plan.reference, fingerprint)

	return fingerprint, nil
}

// acrCredential is the client's own credential, so every image shares its
// token cache. A client not made by NewAzureClient has none and gets a new one.
func (azureClient *AzureClient) acrCredential(cfg cloud.Configuration, transport policy.Transporter) (azcore.TokenCredential, error) {
	if azureClient.credential != nil {
		return azureClient.credential, nil
	}
	return azureClient.Credentials.newCredential(cfg, transport)
}

// anonymousFingerprint resolves a fingerprint with no credential presented. It
// is a variable so tests can assert the reference the resolver is handed.
var anonymousFingerprint = digest.OciSha256Anonymous

// anonymousImageFingerprint reads a fingerprint from a registry outside Azure
// Container Registry, presenting no credential.
func anonymousImageFingerprint(ctx context.Context, plan fingerprintPlan, logger *logger.Logger) (string, error) {
	fingerprint, err := anonymousFingerprint(ctx, plan.reference)
	if err != nil {
		return "", fmt.Errorf("failed to get the fingerprint of image [%s] from [%s]: %w. Azure credentials are only sent to Azure Container Registry; use --digests-source logs for this app", plan.reference, plan.domain, err)
	}

	logger.Debug("For image '%s' got fingerprint '%s' from '%s' with no credentials", plan.reference, fingerprint, plan.domain)

	return fingerprint, nil
}

func (app *AppData) IsEmpty() bool {
	return app.AppName == "" && len(app.Digests) == 0 && app.StartedAt == 0
}

func (staticCreds *AzureStaticCredentials) NewAzureClient() (*AzureClient, error) {
	return staticCreds.newAzureClient(nil)
}

// newAzureClient sends every Azure request through transport, which is nil in
// production and lets a test point the client at a stand-in.
func (staticCreds *AzureStaticCredentials) newAzureClient(transport policy.Transporter) (*AzureClient, error) {
	cfg, err := staticCreds.CloudConfiguration()
	if err != nil {
		return nil, err
	}

	credentials, err := staticCreds.newCredential(cfg, transport)
	if err != nil {
		return nil, err
	}

	// Docs: https://github.com/Azure/azure-sdk-for-go/blob/main/sdk/resourcemanager/appservice/armappservice/README.md
	appserviceFactory, err := armappservice.NewClientFactory(staticCreds.SubscriptionId, credentials,
		&arm.ClientOptions{ClientOptions: clientOptions(cfg, transport)})
	if err != nil {
		return nil, err
	}

	azureClient := &AzureClient{
		Credentials:       *staticCreds,
		AppServiceFactory: appserviceFactory,
		credential:        credentials,
		cloud:             cfg,
		transport:         transport,
	}
	azureClient.dockerLogsForApp = azureClient.GetDockerLogsForApp
	return azureClient, nil
}

func (azureClient *AzureClient) GetAppsListForResourceGroup(ctx context.Context) ([]*armappservice.Site, error) {
	webAppsClient := azureClient.AppServiceFactory.NewWebAppsClient()

	appsPager := webAppsClient.NewListByResourceGroupPager(azureClient.Credentials.ResourceGroupName, nil)

	var appsInfo []*armappservice.Site
	for appsPager.More() {
		response, err := appsPager.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		appsInfo = append(appsInfo, response.Value...)
	}
	return appsInfo, nil
}

// GetDockerLogsForApp returns the app's docker log as the logs it is made of,
// each to be read on its own: one for the plain download, and one per machine
// and writer for the archive.
func (azureClient *AzureClient) GetDockerLogsForApp(ctx context.Context, appServiceName string, logger *logger.Logger) ([][]byte, error) {
	appsClient := azureClient.AppServiceFactory.NewWebAppsClient()

	if azureClient.Credentials.DownloadLogsAsZip {
		response, err := appsClient.GetContainerLogsZip(ctx, azureClient.Credentials.ResourceGroupName, appServiceName, nil)
		if err != nil {
			return nil, err
		}
		logger.Debug("Got logs for app service: %s", appServiceName)
		if response.Body != nil {
			defer func() {
				if err := response.Body.Close(); err != nil {
					logger.Warn("failed to close response body: %v", err)
				}
			}()
		}
		logger.Debug("Reading logs for app service: %s", appServiceName)
		body, err := io.ReadAll(response.Body)
		if err != nil {
			return nil, err
		}
		logs, err := dockerLogsFromZip(body, maxDockerLogZipBytes)
		if err != nil {
			return nil, fmt.Errorf("failed to read the docker log archive of app [%s]: %w", appServiceName, err)
		}
		return logs, nil
	} else {
		response, err := appsClient.GetWebSiteContainerLogs(ctx, azureClient.Credentials.ResourceGroupName, appServiceName, nil)
		if err != nil {
			return nil, err
		}
		defer func() {
			if err := response.Body.Close(); err != nil {
				logger.Warn("failed to close response body: %v", err)
			}
		}()

		body, err := io.ReadAll(response.Body)
		if err != nil {
			return nil, err
		}
		return [][]byte{body}, nil
	}
}

// maxDockerLogZipBytes caps what the files of one docker log archive unpack to,
// as they are held in memory and an archive's own size says little about that.
const maxDockerLogZipBytes = 1 << 30 // 1 GiB

// dockerLogDay opens the name of each file in a docker log archive, which is
// "<YYYY_MM_DD>_<machine>[_<writer>]_docker.log".
var dockerLogDay = regexp.MustCompile(`^\d{4}_\d{2}_\d{2}_`)

// dockerLogsFromZip returns one log per machine and writer in a docker log
// archive, its days joined oldest first. They are kept apart because each
// machine starts its own containers: read as one log, a start on one machine
// would be credited with a digest another machine pulled. Each file ends its
// own last line, so that the first line of the next is still read as a line.
func dockerLogsFromZip(archive []byte, maxBytes int64) ([][]byte, error) {
	reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, err
	}
	files := slices.Clone(reader.File)
	slices.SortStableFunc(files, func(a, b *zip.File) int { return strings.Compare(a.Name, b.Name) })

	logs := map[string]*bytes.Buffer{}
	remaining := maxBytes
	for _, file := range files {
		if file.FileInfo().IsDir() {
			continue
		}
		source := dockerLogDay.ReplaceAllString(file.Name, "")
		log, known := logs[source]
		if !known {
			log = &bytes.Buffer{}
			logs[source] = log
		}
		read, err := appendZipFile(log, file, remaining)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file.Name, err)
		}
		if remaining -= read; remaining < 0 {
			return nil, fmt.Errorf("its files hold more than %d bytes of logs", maxBytes)
		}
		if log.Len() > 0 && log.Bytes()[log.Len()-1] != '\n' {
			log.WriteByte('\n')
		}
	}

	var bySource [][]byte
	for _, source := range slices.Sorted(maps.Keys(logs)) {
		bySource = append(bySource, logs[source].Bytes())
	}
	return bySource, nil
}

// appendZipFile appends at most limit+1 bytes of file to log, so that a caller
// can tell a file over the limit without unpacking the rest of it.
func appendZipFile(log *bytes.Buffer, file *zip.File, limit int64) (int64, error) {
	content, err := file.Open()
	if err != nil {
		return 0, err
	}
	read, err := log.ReadFrom(io.LimitReader(content, limit+1))
	if closeErr := content.Close(); err == nil {
		err = closeErr
	}
	return read, err
}

// platformLinePrefix opens every line the App Service platform writes to the
// docker log. Container stdout shares the stream but is timestamped by Docker
// at nanosecond precision with no level or dash, so this shape is what tells a
// platform line from a container line written to look like one.
//
// Submatches are read by name (see group), so the prefix may gain groups.
const platformLinePrefix = `^(?P<ts>\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z) [A-Z]+\s+-\s+`

var (
	platformDigestLine = regexp.MustCompile(platformLinePrefix + `Digest: sha256:(?P<digest>[0-9a-f]{64})\s*$`)
	// The "docker run" line is the start marker: the container's output can only
	// appear after it, and unlike "Starting container for site" it names the
	// site and the image.
	platformRunLine   = regexp.MustCompile(platformLinePrefix + `docker run (?P<args>.*)$`)
	platformReadyLine = regexp.MustCompile(platformLinePrefix +
		`Container \S+ for site (?P<site>\S+) initialized successfully and is ready to serve requests\.\s*$`)
)

// group is the named submatch of m, or "" for a name re lacks; a bad name must
// not panic the snapshot.
func group(re *regexp.Regexp, m [][]byte, name string) string {
	i := re.SubexpIndex(name)
	if i < 0 || i >= len(m) {
		return ""
	}
	return string(m[i])
}

// runLineIsForSite reports whether a "docker run" argument list is the site's,
// by WEBSITE_SITE_NAME or by the container name. App names are hostnames, so
// case is ignored.
func runLineIsForSite(args []string, appName string) bool {
	for i, arg := range args {
		if strings.EqualFold(arg, "WEBSITE_SITE_NAME="+appName) {
			return true
		}
		name, ok := strings.CutPrefix(arg, "--name=")
		if !ok && arg == "--name" && i+1 < len(args) {
			name, ok = args[i+1], true
		}
		if ok && containerNameIsForSite(name, appName) {
			return true
		}
	}
	return false
}

// containerNameIsForSite matches "<site>_<instance>_<hash>". The instance digit
// is required so a slot's "<site>__<slot>_..." does not pass.
func containerNameIsForSite(name, appName string) bool {
	rest, ok := strings.CutPrefix(strings.ToLower(name), strings.ToLower(appName)+"_")
	return ok && rest != "" && rest[0] >= '0' && rest[0] <= '9'
}

// runLineDigest is the digest a "docker run" argument list pins the configured
// repository to, or "" when it ran a tag or is ambiguous. The line is logged
// unquoted and split on whitespace, so an app setting value or startup command
// can also yield a token naming the repository. Every such token is a claim
// about which image ran, a tag as much as a digest, and they must all agree.
func runLineDigest(args []string, repository string) string {
	var found string
	for _, arg := range args {
		named, err := reference.ParseNormalizedNamed(arg)
		if err != nil || canonicalRepository(named) != repository {
			continue
		}
		var hex string
		if digested, ok := named.(reference.Digested); ok {
			if hex, err = digest.Sha256Fingerprint(digested.Digest()); err != nil {
				hex = ""
			}
		}
		if hex == "" || (found != "" && found != hex) {
			return ""
		}
		found = hex
	}
	return found
}

// canonicalRepository is a reference's repository with the Docker Hub short form
// expanded, tag and digest dropped, and the host lowercased, so the app's
// configuration and the platform's "docker run" line compare equal.
func canonicalRepository(named reference.Named) string {
	named = reference.TrimNamed(named)
	return strings.ToLower(reference.Domain(named)) + "/" + reference.Path(named)
}

// extractImageFingerprintAndStartedTimestampFromLogs reads the digest of the
// container running for appName from the app's docker log. imageName is the
// reference the app's configuration names.
//
// The digest is the platform's own record of the site's last start, its
// "docker run" line: the digest it pins the configured image to or, when it ran
// a tag, the last platform "Digest:" line before it. Anything after the start
// is the container's own output and cannot name the fingerprint
// (kosli-dev/server#6881). The latest start wins because one log window can
// hold several deployments.
//
// startedAt is when the platform reported that container ready, 0 if it has not
// yet. A start after a ready report is reported only when it names the digest
// that was ready, since that is a scale-out or restart and keeps the earlier
// ready time. A different digest is a replacement in flight, and a ready
// container whose own start precedes the window has an unknown digest; in both
// cases nothing is reported until the new container is ready.
//
// No log content can fail the snapshot: lines have no length cap, and a line of
// platform shape but invalid content is skipped.
func extractImageFingerprintAndStartedTimestampFromLogs(logs []byte, appName, imageName string, logger *logger.Logger) (fingerprint string, startedAt int64) {
	var repository string
	if named, err := reference.ParseNormalizedNamed(imageName); err == nil {
		repository = canonicalRepository(named)
	}

	var pulledDigest, startedDigest, readyDigest string
	var startSeen, initializedSeen, initializedAfterLastStart bool

	for line := range bytes.Lines(logs) {
		line = bytes.TrimRight(line, "\r\n")
		if m := platformDigestLine.FindSubmatch(line); m != nil {
			pulledDigest = group(platformDigestLine, m, "digest")
		} else if m := platformRunLine.FindSubmatch(line); m != nil {
			args := strings.Fields(group(platformRunLine, m, "args"))
			if !runLineIsForSite(args, appName) {
				logger.Debug("skipping a docker run line that does not name site %s: %s", appName, line)
				continue
			}
			startedDigest = pulledDigest
			if runDigest := runLineDigest(args, repository); runDigest != "" {
				startedDigest = runDigest
			}
			startSeen = true
			initializedAfterLastStart = false
		} else if m := platformReadyLine.FindSubmatch(line); m != nil && strings.EqualFold(group(platformReadyLine, m, "site"), appName) {
			readyAt, err := time.Parse(time.RFC3339Nano, group(platformReadyLine, m, "ts"))
			if err != nil {
				continue
			}
			initializedSeen = true
			if !startSeen {
				continue
			}
			startedAt = readyAt.Unix()
			readyDigest = startedDigest
			initializedAfterLastStart = true
		}
	}

	if !startSeen || startedDigest == "" {
		return "", 0
	}
	if initializedSeen && !initializedAfterLastStart && startedDigest != readyDigest {
		return "", 0
	}
	return startedDigest, startedAt
}
