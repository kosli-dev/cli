package aws

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	webAssetsSha      = "4106a8da6326f7197f018db01a42caa1981b8fc446bfc2a8b27b95276f07372c"
	emptyDirectorySha = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

// 2025-11-24T16:00:00Z, when acme-web-assets' newest object was modified
const webAssetsNewest = 1764000000

func TestS3Workloads(t *testing.T) {
	t.Run("a bucket is a workload running its tree, started when its newest object was modified", func(t *testing.T) {
		data := []*S3Data{{
			Digests:               map[string]string{"acme-web-assets": webAssetsSha},
			LastModifiedTimestamp: webAssetsNewest,
		}}

		actual, err := json.Marshal(S3Workloads(data))

		require.NoError(t, err)
		require.JSONEq(t, `[{
			"id": "arn:aws:s3:::acme-web-assets",
			"name": "acme-web-assets",
			"kind": "bucket",
			"components": [{
				"name": "acme-web-assets",
				"artifact": {"name": "acme-web-assets", "fingerprint": "`+webAssetsSha+`"}
			}],
			"instances": [{"started_at": "2025-11-24T16:00:00Z"}]
		}]`, string(actual))
	})

	t.Run("an empty bucket is still one instance, with no start time, as the typed report sends 0", func(t *testing.T) {
		data := []*S3Data{{
			Digests:               map[string]string{"acme-release-drafts": emptyDirectorySha},
			LastModifiedTimestamp: 0,
		}}

		actual, err := json.Marshal(S3Workloads(data))

		require.NoError(t, err)
		require.JSONEq(t, `[{
			"id": "arn:aws:s3:::acme-release-drafts",
			"name": "acme-release-drafts",
			"kind": "bucket",
			"components": [{
				"name": "acme-release-drafts",
				"artifact": {"name": "acme-release-drafts", "fingerprint": "`+emptyDirectorySha+`"}
			}],
			"instances": [{}]
		}]`, string(actual))
	})
}
