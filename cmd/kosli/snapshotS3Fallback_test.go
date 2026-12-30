package main

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/aws"
	"github.com/stretchr/testify/require"
)

const acmeS3Bucket = "acme-web-assets"

// sha256 of the one object useFakeS3AcmeBucket holds. A single object is
// fingerprinted as a file.
const acmeS3Sha = "1f87078ea8d70ec16d619b1d86e2125106e5b45aa719244d99e41f3aec52ab9c"

func TestSnapshotS3SendsTheTypedReportWhenTheGenericRouteIsForbidden(t *testing.T) {
	useFakeS3AcmeBucket(t)
	server, fake := newFakeSnapshotServer(t)
	fake.statusByPath = map[string]int{"/api/v2/environments/acme/prod/report": http.StatusForbidden}

	out, err := runAWSSnapshot(t, server.URL, "s3", "prod", "--bucket", acmeS3Bucket)

	require.NoError(t, err)
	require.Equal(t, "bucket acme-web-assets was reported to environment prod\n", out)
	require.Len(t, fake.recorded, 2)
	require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
	require.Equal(t, genericReportOf(map[string]any{
		"id":   "arn:aws:s3:::" + acmeS3Bucket,
		"name": acmeS3Bucket,
		"kind": "bucket",
		"components": []any{map[string]any{
			"name":     acmeS3Bucket,
			"artifact": map[string]any{"name": acmeS3Bucket, "fingerprint": acmeS3Sha},
		}},
		"instances": []any{map[string]any{"started_at": "2025-11-24T16:00:00Z"}},
	}), fake.recorded[0].body)
	require.Equal(t, "/api/v2/environments/acme/prod/report/S3", fake.recorded[1].path)
	require.Equal(t, map[string]any{"artifacts": []any{map[string]any{
		"digests":           map[string]any{acmeS3Bucket: acmeS3Sha},
		"creationTimestamp": float64(1764000000),
	}}}, fake.recorded[1].body)
}

func TestSnapshotS3GenericDoesNotFallBackWhenForbidden(t *testing.T) {
	useFakeS3AcmeBucket(t)
	server, fake := newFakeSnapshotServer(t)
	fake.statusByPath = map[string]int{"/api/v2/environments/acme/prod/report": http.StatusForbidden}

	_, err := runAWSSnapshot(t, server.URL, "s3", "prod", "--bucket", acmeS3Bucket, "--generic")

	require.ErrorContains(t, err, "HTTP 403 Forbidden")
	require.Len(t, fake.recorded, 1)
	require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
}

// useFakeS3AcmeBucket makes S3 clients created during the test find one
// bucket, acme-web-assets, that holds one page.
func useFakeS3AcmeBucket(t *testing.T) {
	t.Helper()
	client := &aws.FakeS3Client{
		Bucket:       acmeS3Bucket,
		Objects:      map[string][]byte{"index.html": []byte("<h1>Acme</h1>\n")},
		LastModified: map[string]time.Time{"index.html": time.Unix(1764000000, 0)},
	}
	aws.NewS3ClientFunc = func(context.Context, *aws.AWSStaticCreds) (aws.S3API, error) {
		return client, nil
	}
	t.Cleanup(aws.ResetS3ClientFactory)
}
