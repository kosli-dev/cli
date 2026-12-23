package aws

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecsTypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/aws/smithy-go/middleware"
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

// TestEcsArtifact pins the image name and digest rule both reports share.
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
				"started_at": "2025-11-24T16:00:00Z"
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
			{"id": "`+billingTaskArn+`", "started_at": "2025-11-24T16:00:00Z"},
			{"id": "`+billingNextTaskArn+`", "started_at": "2025-11-24T16:00:00Z",
			 "components": [{
				"name": "billing",
				"artifact": {"name": "`+billingNextImage+`", "fingerprint": "`+billingNextSha+`"}
			 }]}
		]`, string(actual))
	})
}

func TestEcsWorkloadTaskNotRunning(t *testing.T) {
	t.Run("a task not running yet is left out, as the typed report leaves it out", func(t *testing.T) {
		pending := billingTask(billingContainer(billingNextImage, billingNextSha))
		pending.TaskArn = aws.String(billingNextTaskArn)
		pending.LastStatus = aws.String("PENDING")
		pending.StartedAt = nil
		running := billingTask(billingContainer(billingImage, billingSha))

		workload := ecsWorkload("prod", billingService(), []ecsTypes.Task{pending, running})
		actual, err := json.Marshal(workload)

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
			"instances": [{"id": "`+billingTaskArn+`", "started_at": "2025-11-24T16:00:00Z"}]
		}`, string(actual))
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

		actual, err := ecsServiceTasks(context.Background(), client, "prod", billingService(), logger.NewStandardLogger())

		require.NoError(t, err)
		require.Equal(t, []ecsTypes.Task{first, second}, actual)
	})
}

func TestEcsReportsScansClustersAndServicesInParallel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		payments := ecsTypes.Service{
			ServiceName: aws.String("payments"),
			ServiceArn:  aws.String("arn:aws:ecs:eu-west-1:123456789012:service/prod/payments"),
		}
		client := &slowECSClient{FakeECSClient: &FakeECSClient{
			Clusters:    []ecsTypes.Cluster{{ClusterName: aws.String("prod")}, {ClusterName: aws.String("staging")}},
			ServiceArns: []string{billingServiceArn, *payments.ServiceArn},
			Services:    []ecsTypes.Service{billingService(), payments},
			TaskPages:   [][]ecsTypes.Task{{billingTask(billingContainer(billingImage, billingSha))}},
		}}
		everything := (&filters.ResourceFilterOptions{}).Compile()
		start := time.Now()

		reports, err := ecsReports(context.Background(), client, everything, everything, logger.NewLogger(io.Discard, io.Discard, false))

		require.NoError(t, err)
		scanned := []string{}
		for _, workload := range reports.Workloads {
			scanned = append(scanned, workload.Metadata["aws.ecs.cluster.name"].(string)+"/"+workload.Name)
		}
		require.Equal(t, []string{"prod/billing", "prod/payments", "staging/billing", "staging/payments"}, scanned)
		// A second to list every cluster's services, and one to list every service's tasks.
		require.Equal(t, 2*time.Second, time.Since(start))
	})
}

// TestEcsTasksData holds the typed report built from a service's tasks to the
// one GetEcsTasksData gathers.
func TestEcsTasksData(t *testing.T) {
	everyDigestRule := billingTask(
		billingContainer(billingImage, billingSha),
		ecsTypes.Container{Name: aws.String("aws-guardduty-agent-nm40l"), ImageDigest: aws.String("sha256:" + guarddutySha)},
		ecsTypes.Container{Name: aws.String("datadog-agent"), Image: aws.String(datadogImage)},
		ecsTypes.Container{Name: aws.String("log-router"), Image: aws.String(logRouterImage)},
	)
	pending := billingTask(billingContainer(billingNextImage, billingNextSha))
	pending.TaskArn = aws.String("arn:aws:ecs:eu-west-1:123456789012:task/prod/0d8f3b6a9c2e4751a4be")
	pending.LastStatus = aws.String("PENDING")
	pending.StartedAt = nil
	next := billingTask(billingContainer(billingNextImage, billingNextSha))
	next.TaskArn = aws.String(billingNextTaskArn)
	fake := &FakeECSClient{TaskPages: [][]ecsTypes.Task{{everyDigestRule, pending}, {next}}}
	expected, err := getTasksDataInClusterService(context.Background(), answeredBy(fake), "prod", &[]ecsTypes.Service{billingService()}, nil, logger.NewStandardLogger())
	require.NoError(t, err)
	require.Len(t, expected, 2)
	require.Len(t, expected[0].Digests, 4)
	tasks, err := ecsServiceTasks(context.Background(), fake, "prod", billingService(), logger.NewStandardLogger())
	require.NoError(t, err)

	actual := ecsTasksData("prod", billingService(), tasks)

	require.Equal(t, expected, actual)
}

func TestEcsReports(t *testing.T) {
	everything := (&filters.ResourceFilterOptions{}).Compile()
	quiet := logger.NewLogger(io.Discard, io.Discard, false)

	t.Run("one scan gives the workloads and the typed report", func(t *testing.T) {
		tasks := []ecsTypes.Task{billingTask(billingContainer(billingImage, billingSha))}
		client := &FakeECSClient{
			Clusters:    []ecsTypes.Cluster{{ClusterName: aws.String("prod")}},
			ServiceArns: []string{billingServiceArn},
			Services:    []ecsTypes.Service{billingService()},
			TaskPages:   [][]ecsTypes.Task{tasks},
		}
		calls := &cancelAfter{}

		actual, err := ecsReports(context.Background(), countedECS{client, calls}, everything, everything, quiet)

		require.NoError(t, err)
		require.Equal(t, EcsReports{
			Workloads: []envreport.Workload{ecsWorkload("prod", billingService(), tasks)},
			TasksData: ecsTasksData("prod", billingService(), tasks),
		}, actual)
		// Clusters, services and tasks are each listed once and described once.
		require.Equal(t, 6, calls.calls)
	})

	t.Run("with --debug, each page of tasks is logged as GetEcsTasksData logs it", func(t *testing.T) {
		next := billingTask(billingContainer(billingNextImage, billingNextSha))
		next.TaskArn = aws.String(billingNextTaskArn)
		client := &FakeECSClient{
			Clusters:    []ecsTypes.Cluster{{ClusterName: aws.String("prod")}},
			ServiceArns: []string{billingServiceArn},
			Services:    []ecsTypes.Service{billingService()},
			TaskPages:   [][]ecsTypes.Task{{billingTask(billingContainer(billingImage, billingSha))}, {next}},
		}
		var expected, actual bytes.Buffer
		_, err := getTasksDataInClusterService(context.Background(), answeredBy(client), "prod", &client.Services, nil, logger.NewLogger(io.Discard, &expected, true))
		require.NoError(t, err)
		require.Contains(t, expected.String(), "scanning ECS tasks in service [billing] in cluster [prod]\n")

		_, err = ecsReports(context.Background(), client, everything, everything, logger.NewLogger(io.Discard, &actual, true))

		require.NoError(t, err)
		require.Equal(t, expected.String(), actual.String())
	})

	t.Run("an account with no clusters has two empty reports, neither null", func(t *testing.T) {
		actual, err := ecsReports(context.Background(), &FakeECSClient{}, everything, everything, quiet)

		require.NoError(t, err)
		require.Equal(t, EcsReports{Workloads: []envreport.Workload{}, TasksData: []*EcsTaskData{}}, actual)
	})
}

// answeredBy is a real ECS client whose task calls fake answers, for code
// that takes no other kind. No request leaves the client.
func answeredBy(fake *FakeECSClient) *ecs.Client {
	answer := middleware.InitializeMiddlewareFunc("answeredBy", func(ctx context.Context, in middleware.InitializeInput, _ middleware.InitializeHandler) (out middleware.InitializeOutput, metadata middleware.Metadata, err error) {
		switch params := in.Parameters.(type) {
		case *ecs.ListTasksInput:
			out.Result, err = fake.ListTasks(ctx, params)
		case *ecs.DescribeTasksInput:
			out.Result, err = fake.DescribeTasks(ctx, params)
		default:
			err = fmt.Errorf("no answer for %T", params)
		}
		return out, metadata, err
	})
	return ecs.New(ecs.Options{
		Region: "eu-west-1",
		APIOptions: []func(*middleware.Stack) error{func(stack *middleware.Stack) error {
			return stack.Initialize.Add(answer, middleware.Before)
		}},
	})
}

// slowECSClient takes a second to list a cluster's services, and another to
// list a service's tasks.
type slowECSClient struct {
	*FakeECSClient
}

func (c *slowECSClient) ListServices(ctx context.Context, params *ecs.ListServicesInput, optFns ...func(*ecs.Options)) (*ecs.ListServicesOutput, error) {
	time.Sleep(time.Second)
	return c.FakeECSClient.ListServices(ctx, params, optFns...)
}

func (c *slowECSClient) ListTasks(ctx context.Context, params *ecs.ListTasksInput, optFns ...func(*ecs.Options)) (*ecs.ListTasksOutput, error) {
	time.Sleep(time.Second)
	return c.FakeECSClient.ListTasks(ctx, params, optFns...)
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
