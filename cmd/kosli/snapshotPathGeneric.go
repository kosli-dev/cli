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
		workloads := pathsWorkloads(ps, artifacts)
		reported := fmt.Sprintf("[%d] workloads were reported to environment %s", len(workloads), envName)
		return envreport.FullReport(workloads), reported, nil
	})
}

// pathsWorkloads is the workloads of the spec's fingerprinted paths, as found
// on this host from the current directory.
func pathsWorkloads(ps *server.PathsSpec, artifacts []*server.ServerData) []envreport.Workload {
	return server.PathsWorkloads(ps, artifacts, os.Hostname, os.Getwd)
}
