package server

import (
	"encoding/json"
	"os"
	"syscall"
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
			"id": "ledger-01:ledger-config",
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
			"id": "ledger-01:ledger-binary",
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

	t.Run("a relative path is reported as absolute, from the directory the command ran in", func(t *testing.T) {
		pathSpec := ArtifactPathSpec{Path: "config/ledger"}

		actual := pathsWorkloadsJSON(t, "ledger-config", pathSpec, ledgerConfigSha)

		require.JSONEq(t, `[{
			"id": "ledger-01:ledger-config",
			"name": "ledger-config",
			"kind": "path",
			"metadata": {"file.path": "/srv/acme/config/ledger", "kosli.path.exclude": []},
			"components": [{
				"name": "ledger-config",
				"artifact": {"name": "ledger-config", "fingerprint": "`+ledgerConfigSha+`"}
			}],
			"instances": [{"started_at": "2025-11-24T16:00:00Z"}]
		}]`, actual)
	})

	t.Run("a relative path is left out when the current directory is not known", func(t *testing.T) {
		spec := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{"ledger-config": {Path: "config/ledger"}}}
		data := []*ServerData{{Digests: map[string]string{"ledger-config": ledgerConfigSha}, CreationTimestamp: ledgerModified}}

		workloads := PathsWorkloads(spec, data, onLedger01, inDeletedDirectory)

		require.Len(t, workloads, 1)
		require.Equal(t, map[string]any{"kosli.path.exclude": []string{}}, workloads[0].Metadata)
	})

	t.Run("a workload has no id when the hostname is not known", func(t *testing.T) {
		spec := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{"ledger-config": {Path: "/etc/acme/ledger"}}}
		data := []*ServerData{{Digests: map[string]string{"ledger-config": ledgerConfigSha}, CreationTimestamp: ledgerModified}}

		actual, err := json.Marshal(PathsWorkloads(spec, data, onUnnamedHost, inSrvAcme))

		require.NoError(t, err)
		require.JSONEq(t, `[{
			"name": "ledger-config",
			"kind": "path",
			"metadata": {"file.path": "/etc/acme/ledger", "kosli.path.exclude": []},
			"components": [{
				"name": "ledger-config",
				"artifact": {"name": "ledger-config", "fingerprint": "`+ledgerConfigSha+`"}
			}],
			"instances": [{"started_at": "2025-11-24T16:00:00Z"}]
		}]`, string(actual))
	})

	t.Run("two names for one path are two workloads with their own ids", func(t *testing.T) {
		spec := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{
			"ledger-config":         {Path: "/etc/acme/ledger"},
			"ledger-config-no-logs": {Path: "/etc/acme/ledger", Exclude: []string{"*.log"}},
		}}
		data := []*ServerData{
			{Digests: map[string]string{"ledger-config": ledgerConfigSha}, CreationTimestamp: ledgerModified},
			{Digests: map[string]string{"ledger-config-no-logs": ledgerBinarySha}, CreationTimestamp: ledgerModified},
		}

		workloads := PathsWorkloads(spec, data, onLedger01, inSrvAcme)

		ids := []string{}
		for _, workload := range workloads {
			ids = append(ids, workload.ID)
		}
		require.Equal(t, []string{"ledger-01:ledger-config", "ledger-01:ledger-config-no-logs"}, ids)
	})
}

func TestServerWorkloads(t *testing.T) {
	t.Run("a path is a workload named by its absolute path, with the excludes every path shares", func(t *testing.T) {
		data := []*ServerData{{
			Digests:           map[string]string{"/opt/acme/bin/ledger": ledgerBinarySha},
			CreationTimestamp: ledgerModified,
		}}

		actual, err := json.Marshal(ServerWorkloads(data, []string{"logs", "*/logs"}, "ledger-01"))

		require.NoError(t, err)
		require.JSONEq(t, `[{
			"id": "ledger-01:/opt/acme/bin/ledger",
			"name": "/opt/acme/bin/ledger",
			"kind": "path",
			"metadata": {"file.path": "/opt/acme/bin/ledger", "kosli.path.exclude": ["logs", "*/logs"]},
			"components": [{
				"name": "/opt/acme/bin/ledger",
				"artifact": {"name": "/opt/acme/bin/ledger", "fingerprint": "`+ledgerBinarySha+`"}
			}],
			"instances": [{"started_at": "2025-11-24T16:00:00Z"}]
		}]`, string(actual))
	})

	t.Run("a path two globs both match is two workloads, as it is two entries in the typed report", func(t *testing.T) {
		ledger := &ServerData{
			Digests:           map[string]string{"/opt/acme/bin/ledger": ledgerBinarySha},
			CreationTimestamp: ledgerModified,
		}

		workloads := ServerWorkloads([]*ServerData{ledger, ledger}, []string{}, "ledger-01")

		require.Len(t, workloads, 2)
		require.Equal(t, workloads[0], workloads[1])
	})
}

// pathsWorkloadsJSON is the workloads of one named path on host ledger-01, run
// from /srv/acme, fingerprinted as sha and last modified at ledgerModified, as JSON.
func pathsWorkloadsJSON(t *testing.T, name string, pathSpec ArtifactPathSpec, sha string) string {
	t.Helper()
	spec := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{name: pathSpec}}
	data := []*ServerData{{Digests: map[string]string{name: sha}, CreationTimestamp: ledgerModified}}
	actual, err := json.Marshal(PathsWorkloads(spec, data, onLedger01, inSrvAcme))
	require.NoError(t, err)
	return string(actual)
}

// onLedger01 is os.Hostname on host ledger-01.
func onLedger01() (string, error) { return "ledger-01", nil }

// onUnnamedHost is os.Hostname on a host whose name cannot be read.
func onUnnamedHost() (string, error) {
	return "", &os.PathError{Op: "open", Path: "/proc/sys/kernel/hostname", Err: syscall.EACCES}
}

// inSrvAcme is os.Getwd for a command run from /srv/acme.
func inSrvAcme() (string, error) { return "/srv/acme", nil }

// inDeletedDirectory is os.Getwd for a command whose directory was deleted.
func inDeletedDirectory() (string, error) {
	return "", os.NewSyscallError("getwd", syscall.ENOENT)
}
