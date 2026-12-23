package kube

import (
	"context"

	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/filters"
	"github.com/kosli-dev/cli/internal/logger"
	corev1 "k8s.io/api/core/v1"
)

// This file is the snapshot k8s and snapshot gke --generic path only. Nothing here
// is called by the legacy path, so the report today's commands send cannot change.

// GetPodWorkloads is the version 1 workload of each Running or Failed pod in
// the namespaces the filter keeps, or on the whole cluster when it names none.
func (clientset *K8SConnection) GetPodWorkloads(ctx context.Context, filter *filters.ResourceFilterOptions, logger *logger.Logger) ([]envreport.Workload, error) {
	pods, err := clientset.listPods(ctx, filter, logger)
	if err != nil {
		return nil, err
	}
	return PodWorkloads(pods), nil
}

// PodWorkloads is the version 1 workload of each Running or Failed pod, in
// order, the pods the typed path reports, with none skipped for lacking a
// usable image ID. A pod with no container statuses yet, as right after
// scheduling, has nothing to report and is skipped, as the typed path does.
func PodWorkloads(pods []corev1.Pod) []envreport.Workload {
	workloads := []envreport.Workload{}
	for i := range pods {
		phase := pods[i].Status.Phase
		hasContainers := len(pods[i].Status.ContainerStatuses) > 0
		if hasContainers && (phase == corev1.PodRunning || phase == corev1.PodFailed) {
			workloads = append(workloads, podWorkload(&pods[i]))
		}
	}
	return workloads
}

// podWorkload is the version 1 workload of one pod: a component per
// container, named by the container, kept with no fingerprint when its image
// ID is unusable, and the pod as its one instance.
func podWorkload(pod *corev1.Pod) envreport.Workload {
	components := []envreport.Component{}
	for _, cs := range pod.Status.ContainerStatuses {
		artifact := envreport.Artifact{Name: artifactName(pod, cs)}
		fingerprint, err := imageFingerprint(cs.ImageID)
		if err != nil {
			artifact.Unidentified = err.Error()
		} else {
			artifact.Fingerprint = &fingerprint
		}
		components = append(components, envreport.Component{Name: cs.Name, Artifact: artifact})
	}
	return envreport.Workload{
		Metadata: map[string]any{
			"k8s.namespace.name": pod.Namespace,
			"k8s.pod.owners":     pod.GetOwnerReferences(),
		},
		Components: components,
		Instances: []envreport.Instance{
			{ID: pod.Name, StartedAt: envreport.UTCTime(pod.CreationTimestamp.Time)},
		},
	}
}
