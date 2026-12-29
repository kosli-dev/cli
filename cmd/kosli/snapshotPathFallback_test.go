package main

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/server"
	"github.com/stretchr/testify/require"
)

// reportTypedPaths sends the spec's paths to envName by the typed route alone, at the
// Kosli that global names.
func reportTypedPaths(t *testing.T, envName string, spec *server.PathsSpec) {
	t.Helper()
	artifacts, err := server.CreatePathsArtifactsData(spec, logger)
	require.NoError(t, err)
	reporter, _, _ := newTestSnapshotReporter(t, global.Host, false)
	reporter.org, reporter.token = global.Org, global.ApiToken
	require.NoError(t, reporter.report(context.Background(), envName, "server", collected(&server.ServerEnvRequest{Artifacts: artifacts}, "")))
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
	o := &snapshotPathOptions{path: file, artifactName: "ledger-config"}

	err := o.runWith(context.Background(), reporter, []string{"prod"})

	require.NoError(t, err)
	require.Equal(t, "[1] artifacts were reported to environment prod\n", out.String())
	require.Len(t, fake.recorded, 2)
	require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
	require.Equal(t, "1", fake.recorded[0].body["schema_version"])
	require.Equal(t, "/api/v2/environments/acme/prod/report/server", fake.recorded[1].path)
	require.Equal(t, map[string]any{"artifacts": []any{map[string]any{
		"digests":           map[string]any{"ledger-config": watchedFileSha},
		"creationTimestamp": float64(1764000000),
	}}}, fake.recorded[1].body)
}
