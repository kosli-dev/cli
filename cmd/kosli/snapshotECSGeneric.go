package main

import (
	"context"
	"fmt"

	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/spf13/cobra"
)

const genericFlag = "[optional] Report a version 1 environment report, with every workload the command sees, to the route every environment type shares."

// addGenericFlag adds the hidden --generic flag, which a snapshot command
// reads to send a version 1 report instead of its typed one.
func addGenericFlag(cmd *cobra.Command, generic *bool) {
	cmd.Flags().BoolVar(generic, "generic", false, genericFlag)
	if err := cmd.Flags().MarkHidden("generic"); err != nil {
		logger.Error("failed to hide the generic flag: %v", err)
	}
}

// runGeneric reports the ECS clusters and services the filters keep as a
// version 1 report: a workload per service, an instance per task.
func (o *snapshotECSOptions) runGeneric(ctx context.Context, args []string) error {
	envName := args[0]
	return newSnapshotReporter().reportGeneric(ctx, envName, "ECS", func() (any, string, error) {
		reports, err := o.awsStaticCreds.GetEcsReports(ctx, o.clustersFilter, o.serviceFilter, logger)
		if err != nil {
			return nil, "", err
		}
		reported := fmt.Sprintf("[%d] workloads were reported to environment %s", len(reports.Workloads), envName)
		return envreport.FullReport(reports.Workloads), reported, nil
	})
}
