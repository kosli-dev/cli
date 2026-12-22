package main

import (
	"fmt"
	"io"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSnapshotServerHasAHiddenGenericFlag(t *testing.T) {
	previous := global
	global = &GlobalOpts{}
	t.Cleanup(func() { global = previous })
	cmd := newSnapshotServerCmd(io.Discard)

	flag := cmd.Flags().Lookup("generic")

	require.NotNil(t, flag)
	require.True(t, flag.Hidden)
	require.Equal(t, "false", flag.DefValue)
}

// The server stores the path a generic report sends as one artifact named by its absolute path.
func (suite *SnapshotServerTestSuite) TestSnapshotServerGenericCmd() {
	envName := "snapshot-server-generic-only-env"
	CreateEnv(global.Org, envName, "server", suite.T())
	absolutePath, err := filepath.Abs("testdata/server")
	require.NoError(suite.T(), err)

	tests := []cmdTestCase{
		{
			name: "snapshot server --generic reports the path as one workload",
			cmd:  fmt.Sprintf(`snapshot server --paths testdata/server --exclude logs %s %s --generic`, envName, suite.defaultKosliArguments),
			golden: "Command \"server\" is deprecated, use 'kosli snapshot paths' instead\n" +
				"[1] workloads were reported to environment " + envName + "\n",
		},
		{
			name: "the snapshot holds one artifact, named by the absolute path",
			cmd:  fmt.Sprintf(`get snapshot %s --output json %s`, envName, suite.defaultKosliArguments),
			goldenJson: []jsonCheck{
				{"artifacts", "length:1"},
				{"artifacts.[0].name", absolutePath},
			},
		},
	}

	for _, t := range tests {
		runTestCmd(suite.T(), []cmdTestCase{t})
	}
}

// A path two globs both match is sent twice, so a generic report holds two workloads
// with one id. The server stores them as it stores the typed report's two entries.
func (suite *SnapshotServerTestSuite) TestSnapshotServerStoresAPathMatchedTwiceAsTwoInstances() {
	for _, route := range []struct{ envName, flag, reported string }{
		{envName: "snapshot-server-matched-twice-env", flag: "", reported: "artifacts"},
		{envName: "snapshot-server-generic-matched-twice-env", flag: "--generic", reported: "workloads"},
	} {
		CreateEnv(global.Org, route.envName, "server", suite.T())
		runTestCmd(suite.T(), []cmdTestCase{
			{
				name: fmt.Sprintf("snapshot server %s reports the path twice", route.flag),
				cmd:  fmt.Sprintf(`snapshot server --paths testdata/file1,testdata/file* %s %s %s`, route.envName, suite.defaultKosliArguments, route.flag),
				golden: "Command \"server\" is deprecated, use 'kosli snapshot paths' instead\n" +
					"[2] " + route.reported + " were reported to environment " + route.envName + "\n",
			},
			{
				name: fmt.Sprintf("the snapshot from snapshot server %s holds one artifact with two instances", route.flag),
				cmd:  fmt.Sprintf(`get snapshot %s --output json %s`, route.envName, suite.defaultKosliArguments),
				goldenJson: []jsonCheck{
					{"artifacts", "length:1"},
					{"artifacts.[0].creationTimestamp", "length:2"},
				},
			},
		})
	}
}

// The generic report of the path a typed report has just recorded, with the same
// excludes, has the same fingerprint, so the server records no second snapshot.
func (suite *SnapshotServerTestSuite) TestSnapshotServerGenericCmdAfterTypedAddsNoSnapshot() {
	envName := "snapshot-server-generic-after-typed-env"
	CreateEnv(global.Org, envName, "server", suite.T())
	deprecated := "Command \"server\" is deprecated, use 'kosli snapshot paths' instead\n"

	tests := []cmdTestCase{
		{
			name:   "snapshot server records the path",
			cmd:    fmt.Sprintf(`snapshot server --paths testdata/server --exclude logs %s %s`, envName, suite.defaultKosliArguments),
			golden: deprecated + "[1] artifacts were reported to environment " + envName + "\n",
		},
		{
			name:   "snapshot server --generic reports the same path",
			cmd:    fmt.Sprintf(`snapshot server --paths testdata/server --exclude logs %s %s --generic`, envName, suite.defaultKosliArguments),
			golden: deprecated + "[1] workloads were reported to environment " + envName + "\n",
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
