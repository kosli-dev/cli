package main

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSnapshotReporterPutsAGenericReportToTheEnvironmentURL(t *testing.T) {
	server, fake := newFakeSnapshotServer(t)
	reporter, _, _ := newTestSnapshotReporter(t, server.URL, false)

	err := reporter.reportGeneric(context.Background(), "prod", "ECS", oneWorkload)

	require.NoError(t, err)
	require.Len(t, fake.recorded, 1)
	require.Equal(t, http.MethodPut, fake.recorded[0].method)
	require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
	require.Equal(t, "1", fake.recorded[0].body["schema_version"])
}

func TestSnapshotReporterEnsuresTheEnvironmentBeforeAGenericReport(t *testing.T) {
	server, _ := newFakeSnapshotServer(t)
	reporter, ensured, _ := newTestSnapshotReporter(t, server.URL, false)
	var ensuredWhenCollecting []string

	err := reporter.reportGeneric(context.Background(), "prod", "ECS", func() (any, string, error) {
		ensuredWhenCollecting = append([]string{}, ensured.calls...)
		return oneWorkload()
	})

	require.NoError(t, err)
	require.Equal(t, []string{"prod/ECS"}, ensuredWhenCollecting)
}

func TestSnapshotReporterLogsTheGenericReportedLine(t *testing.T) {
	server, _ := newFakeSnapshotServer(t)
	reporter, _, out := newTestSnapshotReporter(t, server.URL, false)

	err := reporter.reportGeneric(context.Background(), "prod", "ECS", oneWorkload)

	require.NoError(t, err)
	require.Equal(t, "[1] workloads were reported to environment prod\n", out.String())
}

func TestSnapshotReporterSendsNoGenericReportInDryRun(t *testing.T) {
	server, fake := newFakeSnapshotServer(t)
	reporter, _, out := newTestSnapshotReporter(t, server.URL, true)

	err := reporter.reportGeneric(context.Background(), "prod", "ECS", oneWorkload)

	require.NoError(t, err)
	require.Empty(t, fake.recorded)
	require.Contains(t, out.String(), "THIS IS A DRY-RUN")
	require.NotContains(t, out.String(), "workloads were reported")
}

// oneWorkload collects a version 1 report of one workload.
func oneWorkload() (any, string, error) {
	payload := map[string]any{
		"schema_version": "1",
		"scope":          map[string]any{"all": true},
		"claims":         []map[string]any{{"type": "workload.observed"}},
	}
	return payload, "[1] workloads were reported to environment prod", nil
}
