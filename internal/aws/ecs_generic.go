package aws

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecsTypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/filters"
	"github.com/kosli-dev/cli/internal/logger"
)

// This file is the snapshot ecs --generic path only. Nothing here is called
// by the legacy path, so the report today's command sends cannot change.

// ECSTasksAPI is the subset of AWS ECS operations used when listing and
// describing a service's tasks. The real *ecs.Client satisfies this
// implicitly.
type ECSTasksAPI interface {
	ListTasks(ctx context.Context, params *ecs.ListTasksInput, optFns ...func(*ecs.Options)) (*ecs.ListTasksOutput, error)
	DescribeTasks(ctx context.Context, params *ecs.DescribeTasksInput, optFns ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error)
}

// ECSWorkloadsAPI is the subset of AWS ECS operations used to gather the
// workloads of a snapshot ecs --generic run.
type ECSWorkloadsAPI interface {
	ECSClustersAPI
	ECSServicesAPI
	ECSTasksAPI
}

// GetEcsWorkloads is the version 1 workload of every service in the
// clusters and services the filters keep, for snapshot ecs --generic.
func (staticCreds *AWSStaticCreds) GetEcsWorkloads(ctx context.Context, clusterFilter, serviceFilter *filters.ResourceFilterOptions, logger *logger.Logger) ([]envreport.Workload, error) {
	client, err := staticCreds.NewECSClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to create ECS client: %w", err)
	}
	return ecsWorkloads(ctx, client, clusterFilter.Compile(), serviceFilter.Compile(), logger)
}

// ecsWorkloads is the version 1 workload of every service in the clusters
// and services the filters keep, warning, as the legacy path does, when a
// filter leaves out every cluster or service it was given.
func ecsWorkloads(ctx context.Context, client ECSWorkloadsAPI, clusterFilter, serviceFilter *filters.CompiledResourceFilter, logger *logger.Logger) ([]envreport.Workload, error) {
	workloads := []envreport.Workload{}
	clusters, listedClusters, err := getFilteredECSClusters(ctx, client, &[]ecsTypes.Cluster{}, clusterFilter, nil, logger)
	if err != nil {
		return nil, fmt.Errorf("failed to filter ECS clusters: %w", err)
	}
	clusterFilter.WarnIfLeftOutAll(listedClusters, len(*clusters), "ECS clusters", logger)
	listedServices, keptServices := 0, 0
	for _, cluster := range *clusters {
		clusterName := *cluster.ClusterName
		services, listed, err := getFilteredECSServicesInCluster(ctx, client, clusterName, &[]ecsTypes.Service{}, serviceFilter, nil, logger)
		if err != nil {
			return nil, fmt.Errorf("failed to filter ECS services in cluster %s: %w", clusterName, err)
		}
		listedServices += listed
		keptServices += len(*services)
		for _, service := range *services {
			tasks, err := ecsServiceTasks(ctx, client, clusterName, service)
			if err != nil {
				return nil, fmt.Errorf("failed to get tasks data in cluster %s: %w", clusterName, err)
			}
			workloads = append(workloads, ecsWorkload(clusterName, service, tasks))
		}
	}
	serviceFilter.WarnIfLeftOutAll(listedServices, keptServices, "ECS services in the scanned clusters", logger)
	return workloads, nil
}

// ecsServiceTasks is every task of the service, gathered from each page
// ListTasks returns (100 at a time), so one service is one set of tasks.
func ecsServiceTasks(ctx context.Context, client ECSTasksAPI, clusterName string, service ecsTypes.Service) ([]ecsTypes.Task, error) {
	tasks := []ecsTypes.Task{}
	listInput := &ecs.ListTasksInput{
		Cluster:     aws.String(clusterName),
		ServiceName: service.ServiceName,
	}
	for {
		listTasksOutput, err := client.ListTasks(ctx, listInput)
		if err != nil {
			return tasks, err
		}
		if len(listTasksOutput.TaskArns) > 0 {
			result, err := client.DescribeTasks(ctx, &ecs.DescribeTasksInput{
				Cluster: aws.String(clusterName),
				Tasks:   listTasksOutput.TaskArns,
			})
			if err != nil {
				return tasks, err
			}
			tasks = append(tasks, result.Tasks...)
		}
		if listTasksOutput.NextToken == nil {
			return tasks, nil
		}
		listInput.NextToken = listTasksOutput.NextToken
	}
}

// ecsWorkload is the version 1 workload of a service: a component per
// container of its first running task, and an instance per running task. A
// task not running is left out, as the typed report leaves it out; a service
// with no running task has neither.
func ecsWorkload(clusterName string, service ecsTypes.Service, tasks []ecsTypes.Task) envreport.Workload {
	running := []ecsTypes.Task{}
	for _, task := range tasks {
		if aws.ToString(task.LastStatus) == "RUNNING" {
			running = append(running, task)
		}
	}
	components := []envreport.Component{}
	if len(running) > 0 {
		components = ecsComponents(running[0])
	}
	instances := []envreport.Instance{}
	for _, task := range running {
		instances = append(instances, ecsInstance(task, components))
	}
	return envreport.Workload{
		ID:         *service.ServiceArn,
		Name:       *service.ServiceName,
		Kind:       "service",
		Metadata:   map[string]any{"aws.ecs.cluster.name": clusterName},
		Components: components,
		Instances:  instances,
	}
}

// ecsComponents is a version 1 component per container the task runs.
func ecsComponents(task ecsTypes.Task) []envreport.Component {
	components := []envreport.Component{}
	for _, container := range task.Containers {
		components = append(components, envreport.Component{
			Name:     *container.Name,
			Artifact: ecsArtifact(container),
		})
	}
	return components
}

// ecsInstance is the running task as a version 1 instance, with components
// of its own only when it runs other artifacts than its workload's components.
func ecsInstance(task ecsTypes.Task, workloadComponents []envreport.Component) envreport.Instance {
	instance := envreport.Instance{
		ID:        *task.TaskArn,
		StartedAt: envreport.UTCTime(*task.StartedAt),
	}
	components := ecsComponents(task)
	if !reflect.DeepEqual(components, workloadComponents) {
		instance.Components = &components
	}
	return instance
}

// ecsArtifact is the version 1 artifact a container runs; one with no
// digest is unidentified, as the legacy report's empty digest says.
func ecsArtifact(container ecsTypes.Container) envreport.Artifact {
	imageName, digest := ecsImageDigest(container)
	if digest == "" {
		return envreport.Artifact{Name: imageName, Unidentified: "image pulled by tag; ECS resolved no digest"}
	} else {
		return envreport.Artifact{Name: imageName, Fingerprint: &digest}
	}
}

// ecsImageDigest is the name a container's image is reported under and its
// digest: the one ECS resolved, else the one the image is pinned by, else "".
// It keeps the legacy path's rule in getTasksDataInClusterService, which the
// server's oracle checks: the same image name and digest in both reports.
func ecsImageDigest(container ecsTypes.Container) (string, string) {
	imageName := container.Image
	if imageName == nil {
		// some images like AWS Guard Duty don't get an image name from AWS
		// so we default to the container name
		imageName = container.Name
	}
	if container.ImageDigest != nil {
		return *imageName, strings.TrimPrefix(*container.ImageDigest, "sha256:")
	} else if strings.Contains(*imageName, "@sha256:") {
		return *imageName, strings.Split(*imageName, "@sha256:")[1]
	} else {
		return *imageName, ""
	}
}
