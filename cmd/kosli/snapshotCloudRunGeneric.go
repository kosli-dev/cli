package main

import (
	"context"
	"fmt"

	"github.com/kosli-dev/cli/internal/cloudrun"
	"github.com/kosli-dev/cli/internal/envreport"
)

// runGeneric reports the services and jobs the filters keep as a version 1 report: a
// workload per service, with its revisions as instances, and a workload per job.
func (o *snapshotCloudRunOptions) runGeneric(ctx context.Context, args []string) error {
	envName := args[0]
	return newSnapshotReporter().reportGeneric(ctx, envName, "cloud-run", func() (any, string, error) {
		services, jobs, err := o.selected(ctx)
		if err != nil {
			return nil, "", err
		}
		workloads := cloudrun.CloudRunWorkloads(services, jobs)
		reported := fmt.Sprintf("[%d] workloads were reported to environment %s", len(workloads), envName)
		return envreport.FullReport(workloads), reported, nil
	})
}
