package server

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	ledgerConfigSha = "a509cb1e2f9b1ede52c981d72e7bb72ce80ca2459db971adb6c60cee55c1816f"
	ledgerBinarySha = "5d35d2b0c7617c866589bb202edf4d22724c177e922e8da871e3a91fc0c17ab7"
)

// 2025-11-24T16:00:00Z, when both ledger paths were last modified
const ledgerModified = 1764000000

func TestPathsWorkloads(t *testing.T) {
	t.Run("a named path is a workload running its fingerprint, started when the path was last modified", func(t *testing.T) {
		pathSpec := ArtifactPathSpec{Path: "/etc/acme/ledger", Exclude: []string{"*.log", "cache"}}

		actual := pathsWorkloadsJSON(t, "ledger-config", pathSpec, ledgerConfigSha)

		require.JSONEq(t, `[{
			"id": "ledger-01:/etc/acme/ledger",
			"name": "ledger-config",
			"kind": "path",
			"metadata": {"file.path": "/etc/acme/ledger", "kosli.path.exclude": ["*.log", "cache"]},
			"components": [{
				"name": "ledger-config",
				"artifact": {"name": "ledger-config", "fingerprint": "`+ledgerConfigSha+`"}
			}],
			"instances": [{"started_at": "2025-11-24T16:00:00Z"}]
		}]`, actual)
	})

	t.Run("a path with no excludes says so with an empty list", func(t *testing.T) {
		pathSpec := ArtifactPathSpec{Path: "/opt/acme/bin/ledger"}

		actual := pathsWorkloadsJSON(t, "ledger-binary", pathSpec, ledgerBinarySha)

		require.JSONEq(t, `[{
			"id": "ledger-01:/opt/acme/bin/ledger",
			"name": "ledger-binary",
			"kind": "path",
			"metadata": {"file.path": "/opt/acme/bin/ledger", "kosli.path.exclude": []},
			"components": [{
				"name": "ledger-binary",
				"artifact": {"name": "ledger-binary", "fingerprint": "`+ledgerBinarySha+`"}
			}],
			"instances": [{"started_at": "2025-11-24T16:00:00Z"}]
		}]`, actual)
	})
}

// pathsWorkloadsJSON is the workloads of one named path on host ledger-01,
// fingerprinted as sha and last modified at ledgerModified, as JSON.
func pathsWorkloadsJSON(t *testing.T, name string, pathSpec ArtifactPathSpec, sha string) string {
	t.Helper()
	spec := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{name: pathSpec}}
	data := []*ServerData{{Digests: map[string]string{name: sha}, CreationTimestamp: ledgerModified}}
	actual, err := json.Marshal(PathsWorkloads(spec, data, "ledger-01"))
	require.NoError(t, err)
	return string(actual)
}
