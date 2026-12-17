package azure

import (
	"bytes"
	"io"
	"os"
	"testing"

	armappservice "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/appservice/armappservice/v2"
	"github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/require"
)

// The archive names each file by date, machine and what wrote it: the platform
// writes "_docker.log" and the container's own output goes to
// "_default_docker.log".
const (
	platformLogName  = "2023_09_28_lw0sdlwk000001_docker.log"
	containerLogName = "2023_09_28_lw0sdlwk000001_default_docker.log"
)

// fingerprintFromStandinLogs reads testSite's docker log from the stand-in, as
// an archive when asZip is set, and fingerprints testImage from it.
func fingerprintFromStandinLogs(t *testing.T, standin *azureStandin, asZip bool) (AppData, string, error) {
	t.Helper()
	creds := standinCredentials("public")
	creds.DigestsSource = "logs"
	creds.DownloadLogsAsZip = asZip
	client, err := creds.newAzureClient(standin.redirectingTransport())
	require.NoError(t, err)
	appName, appKind := testSite, "app,linux,container"
	var errOut bytes.Buffer

	appData, err := client.fingerprintDockerService(
		&armappservice.Site{Name: &appName, Kind: &appKind}, logger.NewLogger(io.Discard, &errOut, false), testImage)

	return appData, errOut.String(), err
}

func TestFingerprintDockerServiceReadsTheSameLogAsTextAndAsAZip(t *testing.T) {
	minute := "2023-09-28T12:27"
	platformLog := join(deployment(minute, genuineDigest, testSite))
	standin := newAzureStandin(t)
	standin.dockerLogs[testSite] = platformLog
	standin.dockerLogZips[testSite] = zipOf(t, map[string]string{platformLogName: string(platformLog)})
	want := AppData{
		AppName:       testSite,
		AppKind:       "app,linux,container",
		DigestsSource: "logs",
		Digests:       map[string]string{testImage: genuineDigest},
		StartedAt:     readyAt(t, minute),
	}

	for name, asZip := range map[string]bool{"text": false, "zip": true} {
		t.Run(name, func(t *testing.T) {
			appData, warnings, err := fingerprintFromStandinLogs(t, standin, asZip)

			require.NoError(t, err)
			require.Equal(t, want, appData)
			require.Empty(t, warnings)
		})
	}
}

func TestFingerprintDockerServiceReadsEveryFileOfTheLogZip(t *testing.T) {
	minute := "2023-09-28T12:27"

	t.Run("the platform log beside the container's own", func(t *testing.T) {
		standin := newAzureStandin(t)
		standin.dockerLogZips[testSite] = zipOf(t, map[string]string{
			platformLogName:  string(join(deployment(minute, genuineDigest, testSite))),
			containerLogName: containerLine(minute, "listening on 3000") + "\n",
		})

		appData, _, err := fingerprintFromStandinLogs(t, standin, true)

		require.NoError(t, err)
		require.Equal(t, map[string]string{testImage: genuineDigest}, appData.Digests)
		require.Equal(t, readyAt(t, minute), appData.StartedAt)
	})

	t.Run("a machine's days oldest first, so the latest start wins", func(t *testing.T) {
		nextDay := "2023-09-29T08:15"
		standin := newAzureStandin(t)
		standin.dockerLogZips[testSite] = zipOf(t, map[string]string{
			"2023_09_29_lw0sdlwk000001_docker.log": string(join(deployment(nextDay, genuineDigest, testSite))),
			platformLogName:                        string(join(deployment(minute, spoofedDigest, testSite))),
		})

		appData, _, err := fingerprintFromStandinLogs(t, standin, true)

		require.NoError(t, err)
		require.Equal(t, map[string]string{testImage: genuineDigest}, appData.Digests)
		require.Equal(t, readyAt(t, nextDay), appData.StartedAt)
	})

	// The digest of a start by tag is on the first line of the second file.
	t.Run("a file with no final newline, then another", func(t *testing.T) {
		standin := newAzureStandin(t)
		standin.dockerLogZips[testSite] = zipOf(t, map[string]string{
			"2023_09_27_lw0sdlwk000001_docker.log": "2023-09-27T23:59:59.000Z INFO  - Stopping site",
			platformLogName: string(join(
				upToDatePullBlock(minute, genuineDigest)[1:], startBlockByTag(minute, testSite), readyBlock(minute, testSite))),
		})

		appData, _, err := fingerprintFromStandinLogs(t, standin, true)

		require.NoError(t, err)
		require.Equal(t, map[string]string{testImage: genuineDigest}, appData.Digests)
	})
}

func TestFingerprintDockerServiceRefusesALogZipItCannotRead(t *testing.T) {
	standin := newAzureStandin(t)
	standin.dockerLogZips[testSite] = []byte("not an archive")

	_, _, err := fingerprintFromStandinLogs(t, standin, true)

	require.ErrorContains(t, err, "failed to read the docker log archive of app ["+testSite+"]")
}

func TestFingerprintDockerServiceKeepsTheLogZipOffDisk(t *testing.T) {
	workDir := t.TempDir()
	t.Chdir(workDir)
	standin := newAzureStandin(t)
	standin.dockerLogZips[testSite] = zipOf(t, map[string]string{
		platformLogName: string(join(deployment("2023-09-28T12:27", genuineDigest, testSite))),
	})

	_, _, err := fingerprintFromStandinLogs(t, standin, true)

	require.NoError(t, err)
	written, err := os.ReadDir(workDir)
	require.NoError(t, err)
	require.Empty(t, written)
}
