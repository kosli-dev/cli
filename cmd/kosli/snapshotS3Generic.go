package main

import (
	"context"
	"fmt"

	"github.com/kosli-dev/cli/internal/aws"
	"github.com/kosli-dev/cli/internal/envreport"
)

// runGeneric reports the bucket as a version 1 report: one workload whose
// artifact is the tree fingerprint from the same scan the typed report makes.
func (o *snapshotS3Options) runGeneric(ctx context.Context, args []string) error {
	envName := args[0]
	return newSnapshotReporter().reportGeneric(ctx, envName, "S3", func() (any, string, error) {
		s3Data, err := o.harvest(ctx)
		if err != nil {
			return nil, "", err
		}
		workloads := aws.S3Workloads(s3Data)
		reported := fmt.Sprintf("[%d] workloads were reported to environment %s", len(workloads), envName)
		return envreport.FullReport(workloads), reported, nil
	})
}
