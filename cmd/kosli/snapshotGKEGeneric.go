package main

import (
	"fmt"

	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/kube"
)

// runGeneric reports the pods the filters keep as a version 1 report: a workload
// per pod, sent with every container, identified or not.
func (o *snapshotGKEOptions) runGeneric(args []string) error {
	envName := args[0]
	return newSnapshotReporter().reportGeneric(envName, "K8S", func() (any, string, error) {
		selected, err := o.selectedPods(envName)
		if err != nil {
			return nil, "", err
		}
		workloads := kube.PodWorkloads(selected)
		reported := fmt.Sprintf("[%d] workloads were reported to environment %s", len(workloads), envName)
		return envreport.FullReport(workloads), reported, nil
	})
}
