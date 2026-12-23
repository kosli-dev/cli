package main

import (
	"context"
	"fmt"

	"github.com/kosli-dev/cli/internal/azure"
	"github.com/kosli-dev/cli/internal/envreport"
)

// runGeneric reports the running apps the filters keep as a version 1 report: a
// workload per app, sent whether or not its digest was found.
func (o *snapshotAzureAppsOptions) runGeneric(ctx context.Context, args []string) error {
	envName := args[0]
	return newSnapshotReporter().reportGeneric(ctx, envName, "azure-apps", func() (any, string, error) {
		apps, err := getAzureAppsData(o.azureStaticCredentials, ctx, o.appsFilter.Compile(), logger)
		if err != nil {
			return nil, "", err
		}
		workloads := azure.AzureWorkloads(apps)
		reported := fmt.Sprintf("[%d] workloads were reported to environment %s", len(workloads), envName)
		return envreport.FullReport(workloads), reported, nil
	})
}
