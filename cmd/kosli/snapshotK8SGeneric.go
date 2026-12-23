package main

import (
	"context"
	"fmt"

	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/filters"
	"github.com/kosli-dev/cli/internal/kube"
)

// reportEnvironmentGeneric reports the pods in the namespaces the filter
// keeps as a version 1 report: a workload per pod, sent with every container,
// identified or not.
func (o *snapshotK8SOptions) reportEnvironmentGeneric(ctx context.Context, reporter *snapshotReporter, clientset *kube.K8SConnection, envName string, filter *filters.ResourceFilterOptions) error {
	return reporter.reportGeneric(ctx, envName, "K8S", func() (any, string, error) {
		workloads, err := clientset.GetPodWorkloads(ctx, filter, logger)
		if err != nil {
			return nil, "", err
		}
		reported := fmt.Sprintf("[%d] workloads were reported to environment %s", len(workloads), envName)
		return envreport.FullReport(workloads), reported, nil
	})
}
