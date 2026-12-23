package kube

import (
	"context"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/filters"
	"github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TestPodWorkloadKeepsAnUnidentifiedContainer pins that snapshot k8s --generic
// sends a container whose image ID is unusable, with no fingerprint and the
// reason, beside the pod's identified container, where the typed path drops it.
func TestPodWorkloadKeepsAnUnidentifiedContainer(t *testing.T) {
	const nginxSha = "644a70516a26004c97d0d85c7fe1d0c3a67ea8ab7ddf4aff193d9f301670cf36"
	pod := podWithStatuses("payments-7d9f8b6c5d-x2kqp", corev1.PodRunning,
		containerStatus{"nginx:1.21.3", nginxImageID},
		containerStatus{"busybox:latest", ""})
	pod.CreationTimestamp = metav1.NewTime(time.Unix(1764000000, 0))

	workload := podWorkload(&pod)

	fingerprint := nginxSha
	require.Equal(t, envreport.Workload{
		Metadata: map[string]any{
			"k8s.namespace.name": "test-ns",
			"k8s.pod.owners":     []metav1.OwnerReference(nil),
		},
		Components: []envreport.Component{
			{Name: "container-0", Artifact: envreport.Artifact{Name: "nginx:1.21.3", Fingerprint: &fingerprint}},
			{Name: "container-1", Artifact: envreport.Artifact{Name: "busybox:latest", Unidentified: "empty image ID"}},
		},
		Instances: []envreport.Instance{
			{ID: "payments-7d9f8b6c5d-x2kqp", StartedAt: "2025-11-24T16:00:00Z"},
		},
	}, workload)
}

// TestGetPodWorkloads pins that snapshot k8s --generic lists the pods of the
// namespaces the filter keeps from a real cluster. Its namespace names start
// generic- so no other suite method shares them.
func (suite *KubeTestSuite) TestGetPodWorkloads() {
	suite.createNamespace("generic-a")
	suite.createPod("generic-a", suite.getPodPayload("generic-pod", []string{"nginx:1.21.3"}))
	filter := &filters.ResourceFilterOptions{IncludeNames: []string{"generic-a"}}

	workloads, err := suite.clientset.GetPodWorkloads(context.Background(), filter, logger.NewStandardLogger())

	require.NoError(suite.T(), err)
	require.Len(suite.T(), workloads, 1)
	workload := workloads[0]
	require.Equal(suite.T(), "generic-pod", workload.Instances[0].ID)
	require.Equal(suite.T(), "generic-a", workload.Metadata["k8s.namespace.name"])
	require.Len(suite.T(), workload.Components, 1)
	require.Equal(suite.T(), "docker.io/library/nginx:1.21.3", workload.Components[0].Artifact.Name)
	require.NotNil(suite.T(), workload.Components[0].Artifact.Fingerprint)
}

// TestPodWorkloadsSendsRunningAndFailedPods pins that snapshot k8s --generic
// reports the Running and Failed pods, as the typed path does, including one
// with no usable image ID, which the typed path skips. A pod with no container
// statuses yet is skipped, as the typed path does.
func TestPodWorkloadsSendsRunningAndFailedPods(t *testing.T) {
	pods := []corev1.Pod{
		podWithStatuses("just-scheduled", corev1.PodRunning),
		podWithStatuses("still-pulling", corev1.PodRunning, containerStatus{"busybox:latest", ""}),
		podWithStatuses("not-started", corev1.PodPending, containerStatus{"nginx:1.21.3", nginxImageID}),
		podWithStatuses("crashed", corev1.PodFailed, containerStatus{"nginx:1.21.3", nginxImageID}),
	}

	workloads := PodWorkloads(pods)

	podNames := []string{}
	for _, workload := range workloads {
		podNames = append(podNames, workload.Instances[0].ID)
	}
	require.Equal(t, []string{"still-pulling", "crashed"}, podNames)
	require.Equal(t, []envreport.Component{
		{Name: "container-0", Artifact: envreport.Artifact{Name: "busybox:latest", Unidentified: "empty image ID"}},
	}, workloads[0].Components)
}
