package main

import (
	"net/http"
	"testing"

	"github.com/kosli-dev/cli/internal/aws"
	"github.com/stretchr/testify/require"
)

func TestSnapshotLambdaSendsTheTypedReportWhenTheGenericRouteIsForbidden(t *testing.T) {
	useFakeLambdaFunctions()
	t.Cleanup(aws.ResetLambdaClientFactory)
	server, fake := newFakeSnapshotServer(t)
	fake.statusByPath = map[string]int{"/api/v2/environments/acme/prod/report": http.StatusForbidden}

	out, err := runAWSSnapshot(t, server.URL, "lambda", "prod", "--function-names", "invoice-mailer")

	require.NoError(t, err)
	require.Equal(t, "1 lambda functions were reported to environment prod\n", out)
	require.Len(t, fake.recorded, 2)
	require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
	// The hex form of the base64 sha useFakeLambdaFunctions gives invoice-mailer.
	sha := "766b7dff7567d2a138cecc568931492d8a7a96899ef5c1857c0453e7df791d3d"
	require.Equal(t, genericReportOf(map[string]any{
		"id":   "arn:aws:lambda:eu-west-1:123456789012:function:invoice-mailer",
		"name": "invoice-mailer",
		"kind": "function",
		"components": []any{map[string]any{
			"name":     "invoice-mailer",
			"artifact": map[string]any{"name": "invoice-mailer", "fingerprint": sha},
		}},
		"instances": []any{map[string]any{"id": "$LATEST", "started_at": "2025-11-24T16:00:00Z"}},
	}), fake.recorded[0].body)
	require.Equal(t, "/api/v2/environments/acme/prod/report/lambda", fake.recorded[1].path)
	require.Equal(t, map[string]any{"artifacts": []any{map[string]any{
		"digests":           map[string]any{"invoice-mailer": sha},
		"creationTimestamp": float64(1764000000),
	}}}, fake.recorded[1].body)
}

func TestSnapshotLambdaGenericDoesNotFallBackWhenForbidden(t *testing.T) {
	useFakeLambdaFunctions()
	t.Cleanup(aws.ResetLambdaClientFactory)
	server, fake := newFakeSnapshotServer(t)
	fake.statusByPath = map[string]int{"/api/v2/environments/acme/prod/report": http.StatusForbidden}

	_, err := runAWSSnapshot(t, server.URL, "lambda", "prod", "--generic")

	require.ErrorContains(t, err, "HTTP 403 Forbidden")
	require.Len(t, fake.recorded, 1)
	require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
}
