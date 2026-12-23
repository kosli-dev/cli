package main

import (
	"context"
	"fmt"

	"github.com/kosli-dev/cli/internal/envreport"
)

// runGeneric reports the lambda functions the filters keep as a version 1 report:
// a workload per function, its version the instance.
func (o *snapshotLambdaOptions) runGeneric(ctx context.Context, args []string) error {
	envName := args[0]
	return newSnapshotReporter().reportGeneric(ctx, envName, "lambda", func() (any, string, error) {
		workloads, err := o.awsStaticCreds.GetLambdaWorkloads(ctx, o.filter, logger)
		if err != nil {
			return nil, "", err
		}
		reported := fmt.Sprintf("[%d] workloads were reported to environment %s", len(workloads), envName)
		return envreport.FullReport(workloads), reported, nil
	})
}
