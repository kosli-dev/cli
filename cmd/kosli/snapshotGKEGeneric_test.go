package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/kosli-dev/cli/internal/gke"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

func TestSnapshotGKEHasAHiddenGenericFlag(t *testing.T) {
	previous := global
	global = &GlobalOpts{}
	t.Cleanup(func() { global = previous })
	cmd := newSnapshotGKECmd(io.Discard)

	flag := cmd.Flags().Lookup("generic")

	require.NotNil(t, flag)
	require.True(t, flag.Hidden)
	require.Equal(t, "false", flag.DefValue)
}

// Of the four stubbed pods, the one that succeeded is not running, so it is not sent.
func (suite *SnapshotGKETestSuite) TestSnapshotGKEGenericCmd() {
	envName := "snapshot-gke-generic-only-env"
	CreateEnv(global.Org, envName, "K8S", suite.T())
	runTestCmd(suite.T(), []cmdTestCase{
		{
			name:   "snapshot gke --generic reports a workload per running or failed pod",
			cmd:    fmt.Sprintf(`snapshot gke %s --project my-project --generic %s`, envName, suite.defaultKosliArguments),
			golden: "[3] workloads were reported to environment " + envName + "\n",
		},
		{
			name:       "the snapshot holds one artifact per workload",
			cmd:        fmt.Sprintf(`get snapshot %s --output json %s`, envName, suite.defaultKosliArguments),
			goldenJson: []jsonCheck{{"artifacts", "length:3"}},
		},
	})
}

// StatefulSet pods have fixed names, so only the cluster tells these two apart.
func (suite *SnapshotGKETestSuite) TestSnapshotGKEGenericCmdSaysWhichClusterAPodRunsIn() {
	digest := strings.Repeat("a", 64)
	newGKEClient = func(_ context.Context) (gkePodLister, error) {
		return stubGKEPodLister{pods: []gke.Pod{
			stubGKEPod("europe-west1", "prod-eu", "payments", "redis-0", corev1.PodRunning, digest),
			stubGKEPod("us-central1-a", "prod-us", "payments", "redis-0", corev1.PodRunning, digest),
		}}, nil
	}

	out := suite.runDryRun("--project my-project --generic")

	var report struct {
		Claims []struct {
			Workload struct {
				Metadata map[string]any `json:"metadata"`
			} `json:"workload"`
		} `json:"claims"`
	}
	start := strings.Index(out, "{")
	require.NotEqual(suite.T(), -1, start, "no report in: %s", out)
	require.NoError(suite.T(), json.NewDecoder(strings.NewReader(out[start:])).Decode(&report))
	clusters := [][]any{}
	for _, claim := range report.Claims {
		metadata := claim.Workload.Metadata
		clusters = append(clusters, []any{metadata["k8s.cluster.name"], metadata["gcp.gke.cluster.location"]})
	}
	require.Equal(suite.T(), [][]any{{"prod-eu", "europe-west1"}, {"prod-us", "us-central1-a"}}, clusters)
}

// The generic report of the pods a typed report has just recorded has the same
// fingerprints, so the server records no second snapshot.
func (suite *SnapshotGKETestSuite) TestSnapshotGKEGenericCmdAfterTypedAddsNoSnapshot() {
	envName := "snapshot-gke-generic-after-typed-env"
	CreateEnv(global.Org, envName, "K8S", suite.T())
	runTestCmd(suite.T(), []cmdTestCase{
		{
			name:   "snapshot gke records the pods",
			cmd:    fmt.Sprintf(`snapshot gke %s --project my-project %s`, envName, suite.defaultKosliArguments),
			golden: "[3] pods were reported to environment " + envName + "\n",
		},
		{
			name:   "snapshot gke --generic reports the same pods",
			cmd:    fmt.Sprintf(`snapshot gke %s --project my-project --generic %s`, envName, suite.defaultKosliArguments),
			golden: "[3] workloads were reported to environment " + envName + "\n",
		},
		{
			wantError: true,
			name:      "the environment has only the typed report's snapshot",
			cmd:       fmt.Sprintf(`get snapshot %s#2 %s`, envName, suite.defaultKosliArguments),
			golden: "Error: Org: 'docs-cmd-test-user'. Snapshot '" + envName + "#2' resolves to '" +
				envName + "#2'. len(snapshots) == 1. Indexes are 1-based\n",
		},
	})
}
