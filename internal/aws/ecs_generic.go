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
	"golang.org/x/sync/errgroup"
)

// ECSTasksAPI is the subset of AWS ECS operations used when listing and
// describing a service's tasks. The real *ecs.Client satisfies this
// implicitly.
type ECSTasksAPI interface {
	ListTasks(ctx context.Context, params *ecs.ListTasksInput, optFns ...func(*ecs.Options)) (*ecs.ListTasksOutput, error)
	DescribeTasks(ctx context.Context, params *ecs.DescribeTasksInput, optFns ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error)
}

// ECSReportsAPI is the subset of AWS ECS operations used to gather the
// reports of a snapshot ecs run.
type ECSReportsAPI interface {
	ECSClustersAPI
	ECSServicesAPI
	ECSTasksAPI
}

// defaultNewECSClient creates a real ECS client from credentials.
func defaultNewECSClient(ctx context.Context, creds *AWSStaticCreds) (ECSReportsAPI, error) {
	return creds.NewECSClient(ctx)
}

// NewECSClientFunc is the factory used by GetEcsReports to create an
// ECSReportsAPI client. Tests can replace this to inject a FakeECSClient.
var NewECSClientFunc = defaultNewECSClient

// ResetECSClientFactory restores the default (real AWS) client factory.
func ResetECSClientFactory() {
	NewECSClientFunc = defaultNewECSClient
}

// EcsReports are the two reports of one scan: a version 1 workload per
// service, and the typed report's artifact per running task.
type EcsReports struct {
	Workloads []envreport.Workload
	TasksData []*EcsTaskData
}

// GetEcsReports scans the clusters and services the filters keep.
func (staticCreds *AWSStaticCreds) GetEcsReports(ctx context.Context, clusterFilter, serviceFilter *filters.ResourceFilterOptions, logger *logger.Logger) (EcsReports, error) {
	client, err := NewECSClientFunc(ctx, staticCreds)
	if err != nil {
		return EcsReports{}, fmt.Errorf("failed to create ECS client: %w", err)
	}
	return ecsReports(ctx, client, clusterFilter.Compile(), serviceFilter.Compile(), logger)
}

// ecsReports scans the clusters in parallel, warning when a filter leaves out
// every cluster or service it was given.
func ecsReports(ctx context.Context, client ECSReportsAPI, clusterFilter, serviceFilter *filters.CompiledResourceFilter, logger *logger.Logger) (EcsReports, error) {
	clusters, listedClusters, err := getFilteredECSClusters(ctx, client, &[]ecsTypes.Cluster{}, clusterFilter, nil, logger)
	if err != nil {
		return EcsReports{}, fmt.Errorf("failed to filter ECS clusters: %w", err)
	}
	clusterFilter.WarnIfLeftOutAll(listedClusters, len(*clusters), "ECS clusters", logger)
	scans, err := inParallel(ctx, *clusters, func(ctx context.Context, cluster ecsTypes.Cluster) (ecsClusterScan, error) {
		return scanECSCluster(ctx, client, *cluster.ClusterName, serviceFilter, logger)
	})
	if err != nil {
		return EcsReports{}, err
	}
	reports := EcsReports{Workloads: []envreport.Workload{}, TasksData: []*EcsTaskData{}}
	listedServices, keptServices := 0, 0
	for _, scan := range scans {
		listedServices += scan.listedServices
		keptServices += len(scan.services)
		for i, service := range scan.services {
			reports.Workloads = append(reports.Workloads, ecsWorkload(scan.clusterName, service, scan.tasks[i]))
			reports.TasksData = append(reports.TasksData, ecsTasksData(scan.clusterName, service, scan.tasks[i])...)
		}
	}
	serviceFilter.WarnIfLeftOutAll(listedServices, keptServices, "ECS services in the scanned clusters", logger)
	return reports, nil
}

// ecsClusterScan is the services the filter keeps in one cluster, the tasks
// of each, and the number of services listed before filtering.
type ecsClusterScan struct {
	clusterName    string
	services       []ecsTypes.Service
	tasks          [][]ecsTypes.Task
	listedServices int
}

// scanECSCluster scans the cluster's services in parallel.
func scanECSCluster(ctx context.Context, client ECSReportsAPI, clusterName string, serviceFilter *filters.CompiledResourceFilter, logger *logger.Logger) (ecsClusterScan, error) {
	services, listed, err := getFilteredECSServicesInCluster(ctx, client, clusterName, &[]ecsTypes.Service{}, serviceFilter, nil, logger)
	if err != nil {
		return ecsClusterScan{}, fmt.Errorf("failed to filter ECS services in cluster %s: %w", clusterName, err)
	}
	tasks, err := inParallel(ctx, *services, func(ctx context.Context, service ecsTypes.Service) ([]ecsTypes.Task, error) {
		return ecsServiceTasks(ctx, client, clusterName, service, logger)
	})
	if err != nil {
		return ecsClusterScan{}, fmt.Errorf("failed to get tasks data in cluster %s: %w", clusterName, err)
	}
	return ecsClusterScan{clusterName: clusterName, services: *services, tasks: tasks, listedServices: listed}, nil
}

// inParallel is scan's result for each item, in the items' order. The first
// scan to fail cancels the others, and its error is the one returned.
func inParallel[Item, Result any](ctx context.Context, items []Item, scan func(context.Context, Item) (Result, error)) ([]Result, error) {
	results := make([]Result, len(items))
	group, ctx := errgroup.WithContext(ctx)
	for i, item := range items {
		group.Go(func() error {
			result, err := scan(ctx, item)
			results[i] = result
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	return results, nil
}

// ecsServiceTasks is every task of the service, gathered from each page
// ListTasks returns (100 at a time), so one service is one set of tasks.
func ecsServiceTasks(ctx context.Context, client ECSTasksAPI, clusterName string, service ecsTypes.Service, logger *logger.Logger) ([]ecsTypes.Task, error) {
	tasks := []ecsTypes.Task{}
	listInput := &ecs.ListTasksInput{
		Cluster:     aws.String(clusterName),
		ServiceName: service.ServiceName,
	}
	for {
		logger.Debug("scanning ECS tasks in service [%s] in cluster [%s]", *service.ServiceName, clusterName)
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
	running := runningECSTasks(tasks)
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

// ecsTasksData is the typed report of a service: an artifact per running
// task, with the digest of each image it runs.
func ecsTasksData(clusterName string, service ecsTypes.Service, tasks []ecsTypes.Task) []*EcsTaskData {
	tasksData := []*EcsTaskData{}
	for _, task := range runningECSTasks(tasks) {
		digests := map[string]string{}
		for _, container := range task.Containers {
			imageName, digest := ecsImageDigest(container)
			digests[imageName] = digest
		}
		tasksData = append(tasksData, NewEcsTaskData(*task.TaskArn, clusterName, *service.ServiceName, digests, *task.StartedAt))
	}
	return tasksData
}

// runningECSTasks is the tasks either report tells of. A task not running yet
// has no start time.
func runningECSTasks(tasks []ecsTypes.Task) []ecsTypes.Task {
	running := []ecsTypes.Task{}
	for _, task := range tasks {
		if aws.ToString(task.LastStatus) == "RUNNING" {
			running = append(running, task)
		}
	}
	return running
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
// digest is unidentified, as the typed report's empty digest says.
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
// Both reports read it, so they agree on every image's name and digest.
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
