package main

import (
	"context"
	"fmt"
	"os"

	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/server"
)

// runGeneric reports the paths as a version 1 report: one workload per path
// found, from the same fingerprinting the typed report makes.
func (o *snapshotServerOptions) runGeneric(ctx context.Context, args []string) error {
	envName := args[0]
	return newSnapshotReporter().reportGeneric(ctx, envName, "server", func() (any, string, error) {
		artifacts, err := server.CreateServerArtifactsData(o.paths, o.excludePaths, logger)
		if err != nil {
			return nil, "", err
		}
		hostname, err := os.Hostname()
		if err != nil {
			return nil, "", err
		}
		workloads := server.ServerWorkloads(artifacts, o.excludePaths, hostname)
		reported := fmt.Sprintf("[%d] workloads were reported to environment %s", len(workloads), envName)
		return envreport.FullReport(workloads), reported, nil
	})
}
