package azure

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	armappservice "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/appservice/armappservice/v2"
	"github.com/kosli-dev/cli/internal/logger"
	"github.com/kosli-dev/cli/internal/testHelpers"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// All methods that begin with "Test" are run as tests within a
// suite.
type AzureAppsTestSuite struct {
	suite.Suite
	staticCreds   AzureStaticCredentials
	defaultClient *AzureClient
}

func (suite *AzureAppsTestSuite) SetupTest() {
	testHelpers.SkipIfEnvVarUnset(suite.T(), []string{
		"INTEGRATION_TEST_AZURE_CLIENT_SECRET",
		"INTEGRATION_TEST_AZURE_CLIENT_ID",
	})
	suite.staticCreds = AzureStaticCredentials{
		TenantId:          "e52b5fba-43c2-4eaf-91c1-579dc6fae771",
		ClientId:          os.Getenv("INTEGRATION_TEST_AZURE_CLIENT_ID"),
		ClientSecret:      os.Getenv("INTEGRATION_TEST_AZURE_CLIENT_SECRET"),
		SubscriptionId:    "96cdee58-1fa8-419d-a65a-7233b3465632",
		ResourceGroupName: "EnvironmentReportingExperiment",
	}
	var err error
	suite.defaultClient, err = suite.staticCreds.NewAzureClient()
	require.NoError(suite.T(), err)
}

func waveAppSite() *armappservice.Site {
	return siteWithHostNames("kosli-dev-WaveApp", map[string]armappservice.HostType{
		"kosli-dev-waveapp.scm.azurewebsites.net": armappservice.HostTypeRepository,
	})
}

func (suite *AzureAppsTestSuite) TestCanDownloadAppZip() {
	token, err := suite.defaultClient.kuduToken(context.Background())
	require.NoError(suite.T(), err)
	require.NotEmpty(suite.T(), token)

	appName := "kosli-dev-WaveApp"
	tmpDir, err := os.MkdirTemp("", "*")
	require.NoError(suite.T(), err)
	defer func() {
		if err := os.RemoveAll(tmpDir); err != nil {
			require.NoError(suite.T(), err, "failed to remove temp dir %s", tmpDir)
		}
	}()
	dest := filepath.Join(tmpDir, appName+".zip")
	host, err := suite.defaultClient.trustedKuduHost(waveAppSite())
	require.NoError(suite.T(), err)
	err = suite.defaultClient.downloadAppPackage(context.Background(), appName, host, token, dest)
	require.NoError(suite.T(), err)

	// check download file exists
	_, err = os.Stat(dest)
	require.False(suite.T(), os.IsNotExist(err))

	// check downloaded file is a valid zip
	r, err := zip.OpenReader(dest)
	require.NoError(suite.T(), err)
	defer func() {
		if err := r.Close(); err != nil {
			suite.T().Logf("warning: failed to close zip reader: %v", err)
		}
	}()

}

func (suite *AzureAppsTestSuite) TestFingerprintZipService() {
	appName := "kosli-dev-WaveApp"
	appKind := "app"
	appData, err := suite.defaultClient.fingerprintZipService(context.Background(), waveAppSite(), logger.NewStandardLogger())
	require.NoError(suite.T(), err)

	digest := appData.Digests[appName]
	sha256Regex := regexp.MustCompile(`^[a-f0-9]{64}$`)
	require.True(suite.T(), sha256Regex.MatchString(digest))

	require.EqualValues(suite.T(), appData, AppData{AppName: appName,
		AppKind:       appKind,
		DigestsSource: "kosli-cli",
		StartedAt:     0,
		Digests: map[string]string{
			appName: digest,
		},
	})

	// A missing app is not looked up on Kudu: that would send the token to
	// whoever owns the name.
	siteWithoutKuduHost := "unknown"
	_, err = suite.defaultClient.fingerprintZipService(context.Background(), &armappservice.Site{Name: &siteWithoutKuduHost}, logger.NewStandardLogger())
	require.ErrorContains(suite.T(), err, "lists no Repository host name")
}

// In order for 'go test' to run this suite, we need to create
// a normal test function and pass our suite to suite.Run
func TestAzureAppsTestSuite(t *testing.T) {
	suite.Run(t, new(AzureAppsTestSuite))
}
