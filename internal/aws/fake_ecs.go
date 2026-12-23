package aws

import (
	"context"
	"fmt"
	"slices"

	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecsTypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
)

// FakeECSClient is an in-memory implementation of ECSClustersAPI and ECSServicesAPI
// for testing. It returns the configured clusters and services and reproduces the
// real AWS contract where DescribeServices rejects an empty Services list.
type FakeECSClient struct {
	// Clusters is the list of clusters returned by DescribeClusters, in one page.
	Clusters []ecsTypes.Cluster
	// ServiceArns is the list of service ARNs returned by ListServices.
	ServiceArns []string
	// Services is the list of services returned by DescribeServices.
	Services []ecsTypes.Service
	// TaskPages are the tasks ListTasks returns, one page at a time, and
	// DescribeTasks describes by ARN.
	TaskPages [][]ecsTypes.Task
}

func (f *FakeECSClient) ListTasks(ctx context.Context, params *ecs.ListTasksInput, _ ...func(*ecs.Options)) (*ecs.ListTasksOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	page := 0
	if params.NextToken != nil {
		_, err := fmt.Sscanf(*params.NextToken, "page-%d", &page)
		if err != nil {
			return nil, err
		}
	}
	output := &ecs.ListTasksOutput{TaskArns: []string{}}
	if page < len(f.TaskPages) {
		for _, task := range f.TaskPages[page] {
			output.TaskArns = append(output.TaskArns, *task.TaskArn)
		}
	}
	if page+1 < len(f.TaskPages) {
		next := fmt.Sprintf("page-%d", page+1)
		output.NextToken = &next
	}
	return output, nil
}

func (f *FakeECSClient) DescribeTasks(ctx context.Context, params *ecs.DescribeTasksInput, _ ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	output := &ecs.DescribeTasksOutput{}
	for _, page := range f.TaskPages {
		for _, task := range page {
			if slices.Contains(params.Tasks, *task.TaskArn) {
				output.Tasks = append(output.Tasks, task)
			}
		}
	}
	return output, nil
}

func (f *FakeECSClient) ListClusters(ctx context.Context, _ *ecs.ListClustersInput, _ ...func(*ecs.Options)) (*ecs.ListClustersOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	arns := make([]string, len(f.Clusters))
	for i, c := range f.Clusters {
		arns[i] = "arn:aws:ecs:eu-central-1:123:cluster/" + *c.ClusterName
	}
	return &ecs.ListClustersOutput{ClusterArns: arns}, nil
}

func (f *FakeECSClient) DescribeClusters(ctx context.Context, _ *ecs.DescribeClustersInput, _ ...func(*ecs.Options)) (*ecs.DescribeClustersOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &ecs.DescribeClustersOutput{Clusters: f.Clusters}, nil
}

func (f *FakeECSClient) ListServices(ctx context.Context, _ *ecs.ListServicesInput, _ ...func(*ecs.Options)) (*ecs.ListServicesOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &ecs.ListServicesOutput{ServiceArns: f.ServiceArns}, nil
}

func (f *FakeECSClient) DescribeServices(ctx context.Context, params *ecs.DescribeServicesInput, _ ...func(*ecs.Options)) (*ecs.DescribeServicesOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Mirror the real AWS ECS API, which rejects an empty Services list with
	// InvalidParameterException: Services cannot be empty.
	if len(params.Services) == 0 {
		return nil, fmt.Errorf("InvalidParameterException: Services cannot be empty")
	}
	return &ecs.DescribeServicesOutput{Services: f.Services}, nil
}
