package main

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/kosli-dev/cli/internal/azure"
	"github.com/kosli-dev/cli/internal/filters"
	log "github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/require"
)

func TestSnapshotAzureAppsSendsTheTypedReportWhenTheGenericRouteIsForbidden(t *testing.T) {
	original := getAzureAppsData
	t.Cleanup(func() { getAzureAppsData = original })
	portal := acmeAzureApps()[0]
	getAzureAppsData = func(*azure.AzureStaticCredentials, context.Context, *filters.CompiledResourceFilter, *log.Logger) ([]*azure.AppData, error) {
		return []*azure.AppData{portal}, nil
	}
	server, fake := newFakeSnapshotServer(t)
	fake.statusByPath = map[string]int{"/api/v2/environments/acme/prod/report": http.StatusForbidden}

	out, err := runSnapshot(t, server.URL, append([]string{"azure", "prod"}, strings.Fields(unusedAzureCredentials)...)...)

	require.NoError(t, err)
	require.Equal(t, "1 azure apps were reported to environment prod\n", out)
	require.Len(t, fake.recorded, 2)
	require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
	image, sha := "acmeregistry.azurecr.io/portal:1.9.0", "46287cd36cce3a4c957010321d6089e3d1f131be17dc1b637471b84f8c645026"
	require.Equal(t, genericReportOf(map[string]any{
		"id":       portal.SiteID,
		"name":     "acme-portal",
		"kind":     "app,linux,container",
		"metadata": map[string]any{"digests_source": "logs"},
		"components": []any{map[string]any{
			"name":     "acme-portal",
			"artifact": map[string]any{"name": image, "fingerprint": sha},
		}},
		"instances": []any{map[string]any{"started_at": "2025-11-24T16:00:00Z"}},
	}), fake.recorded[0].body)
	require.Equal(t, "/api/v2/environments/acme/prod/report/azure-apps", fake.recorded[1].path)
	require.Equal(t, map[string]any{"artifacts": []any{map[string]any{
		"app_name":          "acme-portal",
		"app_kind":          "app,linux,container",
		"digests_source":    "logs",
		"digests":           map[string]any{image: sha},
		"creationTimestamp": float64(1764000000),
	}}}, fake.recorded[1].body)
}
