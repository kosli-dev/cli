package aws

import (
	"time"

	"github.com/kosli-dev/cli/internal/envreport"
)

// S3Workloads re-shapes the typed S3 report into workloads, one per bucket,
// so the --generic path sends what the same bucket scan found.
func S3Workloads(data []*S3Data) []envreport.Workload {
	workloads := []envreport.Workload{}
	for _, scanned := range data {
		for bucket, sha := range scanned.Digests {
			workloads = append(workloads, s3Workload(bucket, sha, scanned.LastModifiedTimestamp))
		}
	}
	return workloads
}

// s3Workload is one bucket running its tree as a single artifact. An empty
// bucket's timestamp is 0, which the server reads back from an instance with
// no start time.
func s3Workload(bucket, sha string, newest int64) envreport.Workload {
	instance := envreport.Instance{}
	if newest != 0 {
		instance.StartedAt = envreport.UTCTime(time.Unix(newest, 0))
	}
	return envreport.Workload{
		ID:   "arn:aws:s3:::" + bucket,
		Name: bucket,
		Kind: "bucket",
		Components: []envreport.Component{{
			Name:     bucket,
			Artifact: envreport.Artifact{Name: bucket, Fingerprint: &sha},
		}},
		Instances: []envreport.Instance{instance},
	}
}
