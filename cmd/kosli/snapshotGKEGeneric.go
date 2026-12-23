package main

import (
	"context"
	"fmt"

	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/gke"
	"github.com/kosli-dev/cli/internal/kube"
	corev1 "k8s.io/api/core/v1"
)

// runGeneric reports the pods the filters keep as a version 1 report: a workload
// per pod, sent with every container, identified or not.
func (o *snapshotGKEOptions) runGeneric(ctx context.Context, args []string) error {
	envName := args[0]
	return newSnapshotReporter().reportGeneric(ctx, envName, "K8S", func() (any, string, error) {
		selected, err := o.selectedPods(ctx, envName)
		if err != nil {
			return nil, "", err
		}
		workloads := gkeWorkloads(selected)
		reported := fmt.Sprintf("[%d] workloads were reported to environment %s", len(workloads), envName)
		return envreport.FullReport(workloads), reported, nil
	})
}

// gkeWorkloads is the workloads snapshot k8s --generic sends for pods, each with the
// cluster its pod runs in: one report can span clusters that name their pods alike.
func gkeWorkloads(pods []gke.Pod) []envreport.Workload {
	workloads := []envreport.Workload{}
	for _, p := range pods {
		for _, workload := range kube.PodWorkloads([]corev1.Pod{p.Pod}) {
			workload.Metadata["k8s.cluster.name"] = p.Cluster
			workload.Metadata["gcp.gke.cluster.location"] = p.Location
			workloads = append(workloads, workload)
		}
	}
	return workloads
}
