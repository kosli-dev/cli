package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/kosli-dev/cli/internal/digest"
	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/server"
	"github.com/moby/moby/api/types/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	schedulerID  = "f3a9c2e1b7d54a6f8c0e2b4d6f8a0c2e4b6d8f0a2c4e6b8d0f2a4c6e8b0d2f4a"
	standbyID    = "0b7d1e5c9a3f48d2b6e0c4a8f2d6b0e4c8a2f6d0b4e8c2a6f0d4b8e2c6a0f4d8"
	schedulerSha = "34b8788644712298469df102da499cf66b2f576e2801b992b5dcfc4c3b0a7ac9"
)

// The generic report of the container a typed report has just recorded has the same
// fingerprint, so the server records no second snapshot. sendGenericReport never falls
// back, so its success shows that the server takes the generic route. The fake daemon
// keeps other tests' containers, which come and go, from changing the host in between.
func (suite *SnapshotDockerTestSuite) TestSnapshotDockerCmdAfterTypedAddsNoSnapshot() {
	envName := "snapshot-docker-after-typed-env"
	CreateEnv(global.Org, envName, "docker", suite.T())
	useFakeDockerDaemon(suite.T())
	containers := suite.runningContainers()
	sendTypedReport(suite.T(), envName, "docker", &server.ServerEnvRequest{Artifacts: dockerArtifacts(containers)})
	sendGenericReport(suite.T(), envName, "docker", envreport.FullReport(dockerWorkloads(containers)))

	tests := []cmdTestCase{
		{
			name:   "snapshot docker reports the same container",
			cmd:    fmt.Sprintf(`snapshot docker %s %s`, envName, suite.defaultKosliArguments),
			golden: "[1] containers were reported to environment " + envName + "\n",
		},
		{
			name:       "the typed report's snapshot holds the container",
			cmd:        fmt.Sprintf(`get snapshot %s#1 --output json %s`, envName, suite.defaultKosliArguments),
			goldenJson: []jsonCheck{{"artifacts", "length:1"}},
		},
		{
			wantError: true,
			name:      "the environment has only the typed report's snapshot",
			cmd:       fmt.Sprintf(`get snapshot %s#2 %s`, envName, suite.defaultKosliArguments),
			golden: "Error: Org: 'docs-cmd-test-user'. Snapshot '" + envName + "#2' resolves to '" +
				envName + "#2'. len(snapshots) == 1. Indexes are 1-based\n",
		},
	}

	for _, t := range tests {
		runTestCmd(suite.T(), []cmdTestCase{t})
	}
}

// useFakeDockerDaemon makes docker clients created during the test talk to a
// daemon whose only running container is the scheduler.
func useFakeDockerDaemon(t *testing.T) {
	t.Helper()
	respond := func(w http.ResponseWriter, body string) {
		w.Header().Set("Content-Type", "application/json")
		_, err := io.WriteString(w, body)
		assert.NoError(t, err)
	}
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/_ping":
			w.Header().Set("Api-Version", "1.51")
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			respond(w, `[{"Id": "`+schedulerID+`", "Names": ["/scheduler"], "Image": "acme/scheduler:0.9.2", "Created": 1764000000}]`)
		case strings.HasSuffix(r.URL.Path, "/images/acme/scheduler:0.9.2/json"):
			respond(w, `{"RepoDigests": ["acme/scheduler@sha256:`+schedulerSha+`"]}`)
		default:
			t.Errorf("unexpected docker request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotImplemented)
		}
	}))
	t.Cleanup(daemon.Close)
	t.Setenv("DOCKER_HOST", "tcp://"+daemon.Listener.Addr().String())
}

// schedulerArtifact is the typed artifact of a container of the scheduler's image.
func schedulerArtifact(created int64) *server.ServerData {
	return &server.ServerData{
		Digests:           map[string]string{"acme/scheduler:0.9.2": schedulerSha},
		CreationTimestamp: created,
	}
}

func TestFingerprintContainers(t *testing.T) {
	t.Run("keeps each container the typed report keeps, whole, with its typed artifact", func(t *testing.T) {
		scheduler := container.Summary{ID: schedulerID, Names: []string{"/scheduler"}, Image: "acme/scheduler:0.9.2", Created: 1764000000}
		builtLocally := container.Summary{ID: "5c1f", Names: []string{"/ledger-dev"}, Image: "ledger:dev", Created: 1764000010}
		imageRemoved := container.Summary{ID: "9e2a", Names: []string{"/reports"}, Image: "acme/reports:1.4.0", Created: 1764000020}
		standby := container.Summary{ID: standbyID, Names: []string{"/scheduler-standby"}, Image: "acme/scheduler:0.9.2", Created: 1764000060}
		getDigest := func(image string) (string, error) {
			switch image {
			case "ledger:dev":
				return "", digest.ErrRepoDigestUnavailable
			case "acme/reports:1.4.0":
				return "", fmt.Errorf("No such image: %w", cerrdefs.ErrNotFound)
			default:
				return schedulerSha, nil
			}
		}

		actual, err := fingerprintContainers([]container.Summary{scheduler, builtLocally, imageRemoved, standby}, getDigest, newTestLogger())

		require.NoError(t, err)
		require.Equal(t, []fingerprintedContainer{
			{summary: scheduler, artifact: schedulerArtifact(1764000000)},
			{summary: standby, artifact: schedulerArtifact(1764000060)},
		}, actual)
	})

	t.Run("any other digest error fails, so a partial report is never sent", func(t *testing.T) {
		scheduler := container.Summary{ID: schedulerID, Names: []string{"/scheduler"}, Image: "acme/scheduler:0.9.2", Created: 1764000000}
		daemonGone := errors.New("daemon connection broken")
		getDigest := func(string) (string, error) { return "", daemonGone }

		actual, err := fingerprintContainers([]container.Summary{scheduler}, getDigest, newTestLogger())

		require.ErrorIs(t, err, daemonGone)
		require.Nil(t, actual)
	})
}

// The values and the report are the docker case the server's tests hold.
func TestDockerWorkloads(t *testing.T) {
	t.Run("a container is a workload running its image, and that workload's one instance", func(t *testing.T) {
		containers := []fingerprintedContainer{{
			summary: container.Summary{
				ID:      schedulerID,
				Names:   []string{"/scheduler"},
				Image:   "acme/scheduler:0.9.2",
				Created: 1764000000,
			},
			artifact: schedulerArtifact(1764000000),
		}}

		actual, err := json.Marshal(dockerWorkloads(containers))

		require.NoError(t, err)
		require.JSONEq(t, `[{
			"id": "`+schedulerID+`",
			"name": "scheduler",
			"kind": "container",
			"components": [{
				"name": "scheduler",
				"artifact": {"name": "acme/scheduler:0.9.2", "fingerprint": "`+schedulerSha+`"}
			}],
			"instances": [{"id": "`+schedulerID+`", "started_at": "2025-11-24T16:00:00Z"}]
		}]`, string(actual))
	})

	t.Run("two containers of one image are two workloads with their own ids", func(t *testing.T) {
		containers := []fingerprintedContainer{
			{summary: container.Summary{ID: schedulerID, Names: []string{"/scheduler"}, Image: "acme/scheduler:0.9.2", Created: 1764000000}, artifact: schedulerArtifact(1764000000)},
			{summary: container.Summary{ID: standbyID, Names: []string{"/scheduler-standby"}, Image: "acme/scheduler:0.9.2", Created: 1764000060}, artifact: schedulerArtifact(1764000060)},
		}

		workloads := dockerWorkloads(containers)

		ids := []string{}
		for _, workload := range workloads {
			ids = append(ids, workload.ID)
		}
		require.Equal(t, []string{schedulerID, standbyID}, ids)
	})

	t.Run("a host running nothing has an empty list in both reports", func(t *testing.T) {
		workloads, err := json.Marshal(dockerWorkloads([]fingerprintedContainer{}))
		require.NoError(t, err)
		artifacts, err := json.Marshal(dockerArtifacts([]fingerprintedContainer{}))
		require.NoError(t, err)

		require.Equal(t, "[]", string(workloads))
		require.Equal(t, "[]", string(artifacts))
	})
}
