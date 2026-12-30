package main

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/server"
	"github.com/stretchr/testify/require"
)

// sendTypedPaths sends the spec's paths to envName by the typed route alone, at the
// Kosli that global names.
func sendTypedPaths(t *testing.T, envName string, spec *server.PathsSpec) {
	t.Helper()
	sendTypedReport(t, envName, "server", &server.ServerEnvRequest{Artifacts: fingerprintedPaths(t, spec)})
}

// sendGenericPaths sends the spec's paths to envName by the generic route alone, at
// the Kosli that global names.
func sendGenericPaths(t *testing.T, envName string, spec *server.PathsSpec) {
	t.Helper()
	sendGenericReport(t, envName, "server", envreport.FullReport(pathsWorkloads(spec, fingerprintedPaths(t, spec))))
}

// fingerprintedPaths is the artifact of each of the spec's paths.
func fingerprintedPaths(t *testing.T, spec *server.PathsSpec) []*server.ServerData {
	t.Helper()
	artifacts, err := server.CreatePathsArtifactsData(spec, logger)
	require.NoError(t, err)
	return artifacts
}

// An absolute path is reported in full without the current directory.
func TestSnapshotPathReportsAnAbsolutePathFromADeletedDirectory(t *testing.T) {
	server, fake := newFakeSnapshotServer(t)
	reporter, _, _ := newTestSnapshotReporter(t, server.URL, false)
	file := writeWatchedFile(t, t.TempDir(), "ledger.conf")
	deleted := t.TempDir()
	t.Chdir(deleted)
	require.NoError(t, os.Remove(deleted))
	o := &snapshotPathOptions{path: file, artifactName: "ledger-config"}

	err := o.runWith(context.Background(), reporter, []string{"prod"})

	require.NoError(t, err)
	require.Len(t, fake.recorded, 1)
	require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
	workload := fake.recorded[0].reported()[0].(map[string]any)["workload"].(map[string]any)
	require.Equal(t, map[string]any{"file.path": file, "kosli.path.exclude": []any{}}, workload["metadata"])
}

// sha256 of "v1", which writeWatchedFile writes.
const watchedFileSha = "3bfc269594ef649228e9a74bab00f042efc91d5acc6fbee31a382e80d42388fe"

func TestSnapshotPathSendsTheTypedReportWhenTheGenericRouteIsForbidden(t *testing.T) {
	server, fake := newFakeSnapshotServer(t)
	fake.statusByPath = map[string]int{"/api/v2/environments/acme/prod/report": http.StatusForbidden}
	reporter, _, out := newTestSnapshotReporter(t, server.URL, false)
	file := writeWatchedFile(t, t.TempDir(), "ledger.conf")
	modified := time.Unix(1764000000, 0)
	require.NoError(t, os.Chtimes(file, modified, modified))
	hostname, err := os.Hostname()
	require.NoError(t, err)
	o := &snapshotPathOptions{path: file, artifactName: "ledger-config"}

	err = o.runWith(context.Background(), reporter, []string{"prod"})

	require.NoError(t, err)
	require.Equal(t, "[1] artifacts were reported to environment prod\n", out.String())
	require.Len(t, fake.recorded, 2)
	require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
	require.Equal(t, genericReportOf(map[string]any{
		"id":       hostname + ":ledger-config",
		"name":     "ledger-config",
		"kind":     "path",
		"metadata": map[string]any{"file.path": file, "kosli.path.exclude": []any{}},
		"components": []any{map[string]any{
			"name":     "ledger-config",
			"artifact": map[string]any{"name": "ledger-config", "fingerprint": watchedFileSha},
		}},
		"instances": []any{map[string]any{"started_at": "2025-11-24T16:00:00Z"}},
	}), fake.recorded[0].body)
	require.Equal(t, "/api/v2/environments/acme/prod/report/server", fake.recorded[1].path)
	require.Equal(t, map[string]any{"artifacts": []any{map[string]any{
		"digests":           map[string]any{"ledger-config": watchedFileSha},
		"creationTimestamp": float64(1764000000),
	}}}, fake.recorded[1].body)
}
