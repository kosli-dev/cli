package aws

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	ecsTypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/filters"
	"github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/require"
)

const (
	billingTaskArn     = "arn:aws:ecs:eu-west-1:123456789012:task/prod/4b1e9c7d2a6f4e0b8c3d"
	billingServiceArn  = "arn:aws:ecs:eu-west-1:123456789012:service/prod/billing"
	billingImage       = "123456789012.dkr.ecr.eu-west-1.amazonaws.com/billing:2.0.7"
	billingSha         = "8e4c1e13057c13e36dc878e29f014fae9957731a554f8694b682a6d57b35acd4"
	billingNextTaskArn = "arn:aws:ecs:eu-west-1:123456789012:task/prod/c7a2e5f9d1b34e8a6f0c"
	billingNextImage   = "123456789012.dkr.ecr.eu-west-1.amazonaws.com/billing:2.0.8"
	billingNextSha     = "68d7c04782c5ef157f6941124c8d323f0a392539c659bee71dcf62fc3517fc5d"
	guarddutySha       = "010cf1c0be57a10e2974f22e55974815570c84343b5a3907053ede8ba1be8d5b"
	datadogSha         = "2fcb308a64586fff2b097ebea019409693711853a2c41c9c501b542c8ddeec92"
	datadogImage       = "public.ecr.aws/datadog/agent@sha256:" + datadogSha
	logRouterImage     = "public.ecr.aws/aws-observability/aws-for-fluent-bit:stable"
)

// 2025-11-24T16:00:00Z
var billingStartedAt = time.Unix(1764000000, 0).UTC()

// TestEcsArtifact pins the legacy path's image name and digest rule, which
// the --generic path keeps as its own copy.
func TestEcsArtifact(t *testing.T) {
	t.Run("an image is named as reported, with the digest ECS resolved", func(t *testing.T) {
		actual := ecsArtifact(billingContainer(billingImage, billingSha))

		require.Equal(t, identified(billingImage, billingSha), actual)
	})

	t.Run("an image with no name is named after its container", func(t *testing.T) {
		actual := ecsArtifact(ecsTypes.Container{
			Name:        aws.String("aws-guardduty-agent-nm40l"),
			ImageDigest: aws.String("sha256:" + guarddutySha),
		})

		require.Equal(t, identified("aws-guardduty-agent-nm40l", guarddutySha), actual)
	})

	t.Run("an image pinned by digest, which ECS did not resolve, has the pinned digest", func(t *testing.T) {
		actual := ecsArtifact(ecsTypes.Container{
			Name:  aws.String("datadog-agent"),
			Image: aws.String(datadogImage),
		})

		require.Equal(t, identified(datadogImage, datadogSha), actual)
	})

	t.Run("an image pulled by tag, which ECS did not resolve, is unidentified", func(t *testing.T) {
		artifact := ecsArtifact(ecsTypes.Container{
			Name:  aws.String("log-router"),
			Image: aws.String(logRouterImage),
		})
		actual, err := json.Marshal(artifact)

		require.NoError(t, err)
		require.JSONEq(t, `{
			"name": "`+logRouterImage+`",
			"fingerprint": null,
			"unidentified": "image pulled by tag; ECS resolved no digest"
		}`, string(actual))
	})
}

func TestEcsWorkload(t *testing.T) {
	t.Run("a service is a workload; its tasks are instances running its first task's containers", func(t *testing.T) {
		task := billingTask(billingContainer(billingImage, billingSha))

		actual, err := json.Marshal(ecsWorkload("prod", billingService(), []ecsTypes.Task{task}))

		require.NoError(t, err)
		require.JSONEq(t, `{
			"id": "`+billingServiceArn+`",
			"name": "billing",
			"kind": "service",
			"metadata": {"aws.ecs.cluster.name": "prod"},
			"components": [{
				"name": "billing",
				"artifact": {"name": "`+billingImage+`", "fingerprint": "`+billingSha+`"}
			}],
			"instances": [{
				"id": "`+billingTaskArn+`",
				"started_at": "2025-11-24T16:00:00Z",
				"platform_status": "RUNNING"
			}]
		}`, string(actual))
	})
}

func TestEcsWorkloadRollout(t *testing.T) {
	t.Run("a task running other images than the first task has components of its own", func(t *testing.T) {
		old := billingTask(billingContainer(billingImage, billingSha))
		next := billingTask(billingContainer(billingNextImage, billingNextSha))
		next.TaskArn = aws.String(billingNextTaskArn)

		workload := ecsWorkload("prod", billingService(), []ecsTypes.Task{old, next})
		actual, err := json.Marshal(workload.Instances)

		require.NoError(t, err)
		require.JSONEq(t, `[
			{"id": "`+billingTaskArn+`", "started_at": "2025-11-24T16:00:00Z", "platform_status": "RUNNING"},
			{"id": "`+billingNextTaskArn+`", "started_at": "2025-11-24T16:00:00Z", "platform_status": "RUNNING",
			 "components": [{
				"name": "billing",
				"artifact": {"name": "`+billingNextImage+`", "fingerprint": "`+billingNextSha+`"}
			 }]}
		]`, string(actual))
	})
}

func TestEcsWorkloadTaskNotRunning(t *testing.T) {
	t.Run("a draining task is sent, with its status, for the server to leave out", func(t *testing.T) {
		draining := billingTask(billingContainer(billingImage, billingSha))
		draining.LastStatus = aws.String("DEACTIVATING")

		workload := ecsWorkload("prod", billingService(), []ecsTypes.Task{draining})
		actual, err := json.Marshal(workload.Instances)

		require.NoError(t, err)
		require.JSONEq(t, `[
			{"id": "`+billingTaskArn+`", "started_at": "2025-11-24T16:00:00Z", "platform_status": "DEACTIVATING"}
		]`, string(actual))
	})

	t.Run("a pending task, not started yet, is sent with no start time", func(t *testing.T) {
		pending := billingTask(billingContainer(billingImage, billingSha))
		pending.LastStatus = aws.String("PENDING")
		pending.StartedAt = nil

		workload := ecsWorkload("prod", billingService(), []ecsTypes.Task{pending})
		actual, err := json.Marshal(workload.Instances)

		require.NoError(t, err)
		require.JSONEq(t, `[
			{"id": "`+billingTaskArn+`", "platform_status": "PENDING"}
		]`, string(actual))
	})
}

func TestEcsWorkloadScaledToZero(t *testing.T) {
	t.Run("a service with no tasks is a workload with no components and no instances", func(t *testing.T) {
		workload := ecsWorkload("prod", billingService(), []ecsTypes.Task{})

		require.Equal(t, []envreport.Component{}, workload.Components)
		require.Equal(t, []envreport.Instance{}, workload.Instances)
		require.Equal(t, "billing", workload.Name)
	})
}

func TestEcsServiceTasks(t *testing.T) {
	t.Run("a service's tasks are gathered from every page ListTasks returns", func(t *testing.T) {
		first := billingTask(billingContainer(billingImage, billingSha))
		second := billingTask(billingContainer(billingNextImage, billingNextSha))
		second.TaskArn = aws.String(billingNextTaskArn)
		client := &FakeECSClient{TaskPages: [][]ecsTypes.Task{{first}, {second}}}

		actual, err := ecsServiceTasks(client, "prod", billingService())

		require.NoError(t, err)
		require.Equal(t, []ecsTypes.Task{first, second}, actual)
	})
}

func TestEcsWorkloads(t *testing.T) {
	t.Run("each filtered service of each filtered cluster is a workload", func(t *testing.T) {
		task := billingTask(billingContainer(billingImage, billingSha))
		client := &FakeECSClient{
			Clusters:    []ecsTypes.Cluster{{ClusterName: aws.String("prod")}},
			ServiceArns: []string{billingServiceArn},
			Services:    []ecsTypes.Service{billingService()},
			TaskPages:   [][]ecsTypes.Task{{task}},
		}
		everything := (&filters.ResourceFilterOptions{}).Compile()

		actual, err := ecsWorkloads(client, everything, everything, logger.NewStandardLogger())

		require.NoError(t, err)
		require.Equal(t, []envreport.Workload{
			ecsWorkload("prod", billingService(), []ecsTypes.Task{task}),
		}, actual)
	})
}

// identified is the artifact named name, with the fingerprint sha.
func identified(name, sha string) envreport.Artifact {
	return envreport.Artifact{Name: name, Fingerprint: &sha}
}

// billingContainer is the billing container running image, with the digest ECS resolved.
func billingContainer(image, sha string) ecsTypes.Container {
	return ecsTypes.Container{
		Name:        aws.String("billing"),
		Image:       aws.String(image),
		ImageDigest: aws.String("sha256:" + sha),
	}
}

// billingService is the prod cluster's billing service.
func billingService() ecsTypes.Service {
	return ecsTypes.Service{
		ServiceName: aws.String("billing"),
		ServiceArn:  aws.String(billingServiceArn),
	}
}

// billingTask is a running billing task, started at billingStartedAt, with containers.
func billingTask(containers ...ecsTypes.Container) ecsTypes.Task {
	return ecsTypes.Task{
		TaskArn:    aws.String(billingTaskArn),
		LastStatus: aws.String("RUNNING"),
		StartedAt:  aws.Time(billingStartedAt),
		Containers: containers,
	}
}
