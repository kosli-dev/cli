package main

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSnapshotDockerSendsTheTypedReportWhenTheGenericRouteIsForbidden(t *testing.T) {
	useFakeDockerDaemon(t)
	server, fake := newFakeSnapshotServer(t)
	fake.statusByPath = map[string]int{"/api/v2/environments/acme/prod/report": http.StatusForbidden}

	out, err := runSnapshot(t, server.URL, "docker", "prod")

	require.NoError(t, err)
	require.Equal(t, "[1] containers were reported to environment prod\n", out)
	require.Len(t, fake.recorded, 2)
	require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
	require.Equal(t, genericReportOf(map[string]any{
		"id":   schedulerID,
		"name": "scheduler",
		"kind": "container",
		"components": []any{map[string]any{
			"name":     "scheduler",
			"artifact": map[string]any{"name": "acme/scheduler:0.9.2", "fingerprint": schedulerSha},
		}},
		"instances": []any{map[string]any{"id": schedulerID, "started_at": "2025-11-24T16:00:00Z"}},
	}), fake.recorded[0].body)
	require.Equal(t, "/api/v2/environments/acme/prod/report/docker", fake.recorded[1].path)
	require.Equal(t, map[string]any{"artifacts": []any{map[string]any{
		"digests":           map[string]any{"acme/scheduler:0.9.2": schedulerSha},
		"creationTimestamp": float64(1764000000),
	}}}, fake.recorded[1].body)
}
