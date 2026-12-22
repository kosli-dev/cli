package main

import (
	"context"
	"fmt"
	"os"

	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/server"
)

// reportArtifactsGeneric reports the spec's named paths as a version 1 report: one
// workload per path, from the same fingerprinting the typed report makes.
func reportArtifactsGeneric(ctx context.Context, reporter *snapshotReporter, ps *server.PathsSpec, envName string) error {
	return reporter.reportGeneric(ctx, envName, "server", func() (any, string, error) {
		artifacts, err := server.CreatePathsArtifactsData(ps, logger)
		if err != nil {
			return nil, "", err
		}
		hostname, err := os.Hostname()
		if err != nil {
			return nil, "", err
		}
		cwd, err := os.Getwd()
		if err != nil {
			return nil, "", err
		}
		workloads := server.PathsWorkloads(ps, artifacts, hostname, cwd)
		reported := fmt.Sprintf("[%d] workloads were reported to environment %s", len(workloads), envName)
		return envreport.FullReport(workloads), reported, nil
	})
}
