package main

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSnapshotCloudRunSendsTheTypedReportWhenTheGenericRouteIsForbidden(t *testing.T) {
	useAcmeCloudRun()
	t.Cleanup(func() { newCloudRunClient = origNewCloudRunClient })
	server, fake := newFakeSnapshotServer(t)
	fake.statusByPath = map[string]int{"/api/v2/environments/acme/prod/report": http.StatusForbidden}

	out, err := runSnapshot(t, server.URL, "cloud-run", "prod",
		"--project", "acme", "--region", "europe-west1", "--include", "kosli-reporter")

	require.NoError(t, err)
	require.Equal(t, "[1] artifacts were reported to environment prod\n", out)
	require.Len(t, fake.recorded, 2)
	require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
	image, sha := "europe-west1-docker.pkg.dev/acme/ops/reporter:2.66.0", "454af071d9d46a4e952f573a409985bb066840dbc5bbf538fd577360a06a7a33"
	require.Equal(t, genericReportOf(map[string]any{
		"id":   "projects/acme/locations/europe-west1/services/kosli-reporter",
		"name": "kosli-reporter",
		"kind": "service",
		"components": []any{map[string]any{
			"name":     "reporter",
			"artifact": map[string]any{"name": image, "fingerprint": sha},
		}},
		"instances": []any{map[string]any{"id": "kosli-reporter-00003-lim", "started_at": "2025-11-24T16:00:00Z"}},
	}), fake.recorded[0].body)
	require.Equal(t, "/api/v2/environments/acme/prod/report/cloud-run", fake.recorded[1].path)
	require.Equal(t, map[string]any{"type": "cloud-run", "artifacts": []any{map[string]any{
		"digests":           map[string]any{image: sha},
		"creationTimestamp": float64(1764000000),
		"kind":              "service",
		"serviceName":       "kosli-reporter",
		"revisionName":      "kosli-reporter-00003-lim",
	}}}, fake.recorded[1].body)
}
