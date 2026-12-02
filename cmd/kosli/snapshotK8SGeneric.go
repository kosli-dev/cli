package main

import (
	"fmt"

	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/filters"
	"github.com/kosli-dev/cli/internal/kube"
)

// reportEnvironmentGeneric reports the pods in the namespaces the filter
// keeps as a version 1 report: a workload per pod, sent with every container,
// identified or not.
func (o *snapshotK8SOptions) reportEnvironmentGeneric(reporter *snapshotReporter, clientset *kube.K8SConnection, envName string, filter *filters.ResourceFilterOptions) error {
	return reporter.reportGeneric(envName, "K8S", func() (any, string, error) {
		workloads, err := clientset.GetPodWorkloads(filter, logger)
		if err != nil {
			return nil, "", err
		}
		reported := fmt.Sprintf("[%d] workloads were reported to environment %s", len(workloads), envName)
		return envreport.FullReport(workloads), reported, nil
	})
}
