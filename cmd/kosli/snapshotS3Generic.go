package main

import (
	"fmt"

	"github.com/kosli-dev/cli/internal/aws"
	"github.com/kosli-dev/cli/internal/envreport"
)

// runGeneric reports the bucket as a version 1 report: one workload running
// the tree the same scan as the typed report fingerprints.
func (o *snapshotS3Options) runGeneric(args []string) error {
	envName := args[0]
	return newSnapshotReporter().reportGeneric(envName, "S3", func() (any, string, error) {
		s3Data, err := o.harvest()
		if err != nil {
			return nil, "", err
		}
		workloads := aws.S3Workloads(s3Data)
		reported := fmt.Sprintf("[%d] workloads were reported to environment %s", len(workloads), envName)
		return envreport.FullReport(workloads), reported, nil
	})
}
