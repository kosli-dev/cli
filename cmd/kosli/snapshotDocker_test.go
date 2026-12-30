package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/kosli-dev/cli/internal/digest"
	"github.com/kosli-dev/cli/internal/docker"
	"github.com/kosli-dev/cli/internal/envreport"
	log "github.com/kosli-dev/cli/internal/logger"
	"github.com/moby/moby/api/types/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// Define the suite, and absorb the built-in basic suite
// functionality from testify - including a T() method which
// returns the current testing context
type SnapshotDockerTestSuite struct {
	suite.Suite
	imageName             string
	createdContainerIDs   []string
	defaultKosliArguments string
}

func (suite *SnapshotDockerTestSuite) SetupTest() {
	global = &GlobalOpts{
		ApiToken: "eyJ0eXAiOiJKV1QiLCJhbGciOiJIUzI1NiJ9.eyJpZCI6ImNkNzg4OTg5In0.e8i_lA_QrEhFncb05Xw6E_tkCHU9QfcY4OLTVUCHffY",
		Org:      "docs-cmd-test-user",
		Host:     "http://localhost:8001",
	}
	suite.defaultKosliArguments = fmt.Sprintf(" --host %s --org %s --api-token %s", global.Host, global.Org, global.ApiToken)
}

func (suite *SnapshotDockerTestSuite) SetupSuite() {
	suite.imageName = "library/alpine@sha256:e15947432b813e8ffa90165da919953e2ce850bef511a0ad1287d7cb86de84b5"
	err := docker.PullDockerImage(context.Background(), suite.imageName)
	require.NoError(suite.T(), err)
}

func (suite *SnapshotDockerTestSuite) TearDownSuite() {
	for _, id := range suite.createdContainerIDs {
		err := docker.RemoveDockerContainer(context.Background(), id)
		require.NoError(suite.T(), err, fmt.Sprintf("RemoveDockerContainer: %s", id))
	}
}

func (suite *SnapshotDockerTestSuite) TestRunningDockerContainers() {
	for _, t := range []struct {
		name           string
		imageName      string
		expectedSha256 string
	}{
		{
			name:           "the running containers have the right image digest",
			imageName:      suite.imageName,
			expectedSha256: "e15947432b813e8ffa90165da919953e2ce850bef511a0ad1287d7cb86de84b5",
		},
	} {
		suite.Run(t.name, func() {
			suite.withRunningContainer(t.imageName)

			assert.Contains(suite.T(), suite.containerDigests(), t.expectedSha256)
		})
	}
}

// The host can be running other containers, so the check does not count them.
func (suite *SnapshotDockerTestSuite) TestSnapshotDockerGenericReport() {
	envName := "snapshot-docker-generic-only-env"
	CreateEnv(global.Org, envName, "docker", suite.T())
	suite.withRunningContainer(suite.imageName)
	sendGenericReport(suite.T(), envName, "docker", envreport.FullReport(dockerWorkloads(suite.runningContainers())))

	tests := []cmdTestCase{
		{
			name:        "the snapshot holds the container's image",
			cmd:         fmt.Sprintf(`get snapshot %s --output json %s`, envName, suite.defaultKosliArguments),
			goldenRegex: `"fingerprint":\s*"e15947432b813e8ffa90165da919953e2ce850bef511a0ad1287d7cb86de84b5"`,
		},
	}

	for _, t := range tests {
		runTestCmd(suite.T(), []cmdTestCase{t})
	}
}

func (suite *SnapshotDockerTestSuite) withRunningContainer(imageName string) {
	containerID, err := docker.RunDockerContainer(context.Background(), imageName)
	require.NoError(suite.T(), err, fmt.Sprintf("RunDockerContainer for %s", imageName))
	suite.createdContainerIDs = append(suite.createdContainerIDs, containerID)
}

// runningContainers is what the command finds on the docker host.
func (suite *SnapshotDockerTestSuite) runningContainers() []fingerprintedContainer {
	containers, err := runningDockerContainers(context.Background())
	require.NoError(suite.T(), err, "runningDockerContainers")
	return containers
}

func (suite *SnapshotDockerTestSuite) containerDigests() []string {
	var actualDigests []string
	for _, item := range dockerArtifacts(suite.runningContainers()) {
		for _, digest := range item.Digests {
			actualDigests = append(actualDigests, digest)
		}
	}
	return actualDigests
}

// In order for 'go test' to run this suite, we need to create
// a normal test function and pass our suite to suite.Run
func TestEnvironmentReportDockerTestSuite(t *testing.T) {
	suite.Run(t, new(SnapshotDockerTestSuite))
}

func TestDockerArtifactsFromContainers(t *testing.T) {
	t.Run("returns digest for a single container when inspect succeeds", func(t *testing.T) {
		containers := []container.Summary{
			{Names: []string{"/c1"}, Image: "alpine", Created: 100},
		}
		getDigest := func(imageID string) (string, error) {
			return "deadbeef", nil
		}

		result, err := dockerArtifactsFromContainers(containers, getDigest, newTestLogger())

		require.NoError(t, err)
		require.Len(t, result, 1)
		assert.Equal(t, "deadbeef", result[0].Digests["alpine"])
		assert.Equal(t, int64(100), result[0].CreationTimestamp)
	})

	t.Run("skips container when inspect returns errdefs.NotFound, returns the rest", func(t *testing.T) {
		containers := []container.Summary{
			{Names: []string{"/good"}, Image: "alpine", Created: 100},
			{Names: []string{"/orphan"}, Image: "ghost", Created: 200},
		}
		getDigest := func(imageID string) (string, error) {
			if imageID == "ghost" {
				return "", fmt.Errorf("No such image: sha256:abc: %w", cerrdefs.ErrNotFound)
			}
			return "deadbeef", nil
		}
		logBuf := &bytes.Buffer{}

		result, err := dockerArtifactsFromContainers(containers, getDigest, newTestLoggerWithErr(logBuf))

		require.NoError(t, err)
		require.Len(t, result, 1)
		assert.Equal(t, "deadbeef", result[0].Digests["alpine"])
		assert.Contains(t, logBuf.String(), "orphan")
	})

	t.Run("skips container when inspect returns ErrRepoDigestUnavailable (preserved)", func(t *testing.T) {
		containers := []container.Summary{
			{Names: []string{"/good"}, Image: "alpine", Created: 100},
			{Names: []string{"/local-only"}, Image: "scratch-built", Created: 200},
		}
		getDigest := func(imageID string) (string, error) {
			if imageID == "scratch-built" {
				return "", digest.ErrRepoDigestUnavailable
			}
			return "deadbeef", nil
		}
		logBuf := &bytes.Buffer{}

		result, err := dockerArtifactsFromContainers(containers, getDigest, newTestLoggerWithInfo(logBuf))

		require.NoError(t, err)
		require.Len(t, result, 1)
		assert.Contains(t, logBuf.String(), "local-only")
	})

	t.Run("returns error for any other inspect error (preserved)", func(t *testing.T) {
		containers := []container.Summary{
			{Names: []string{"/c1"}, Image: "alpine", Created: 100},
		}
		boom := errors.New("daemon connection broken")
		getDigest := func(imageID string) (string, error) {
			return "", boom
		}

		result, err := dockerArtifactsFromContainers(containers, getDigest, newTestLogger())

		require.ErrorIs(t, err, boom)
		assert.Empty(t, result)
	})

	t.Run("mixed: skips middle NotFound, returns first and third in order", func(t *testing.T) {
		containers := []container.Summary{
			{Names: []string{"/first"}, Image: "alpine", Created: 100},
			{Names: []string{"/middle"}, Image: "ghost", Created: 200},
			{Names: []string{"/third"}, Image: "busybox", Created: 300},
		}
		getDigest := func(imageID string) (string, error) {
			switch imageID {
			case "alpine":
				return "aaaa", nil
			case "busybox":
				return "bbbb", nil
			default:
				return "", fmt.Errorf("No such image: %w", cerrdefs.ErrNotFound)
			}
		}

		result, err := dockerArtifactsFromContainers(containers, getDigest, newTestLogger())

		require.NoError(t, err)
		require.Len(t, result, 2)
		assert.Equal(t, "aaaa", result[0].Digests["alpine"])
		assert.Equal(t, int64(100), result[0].CreationTimestamp)
		assert.Equal(t, "bbbb", result[1].Digests["busybox"])
		assert.Equal(t, int64(300), result[1].CreationTimestamp)
	})
}

func newTestLogger() *log.Logger {
	return log.NewLogger(&bytes.Buffer{}, &bytes.Buffer{}, false)
}

func newTestLoggerWithErr(errBuf *bytes.Buffer) *log.Logger {
	return log.NewLogger(&bytes.Buffer{}, errBuf, false)
}

func newTestLoggerWithInfo(infoBuf *bytes.Buffer) *log.Logger {
	return log.NewLogger(infoBuf, &bytes.Buffer{}, false)
}
