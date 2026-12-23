package aws

import (
	"context"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecsTypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/kosli-dev/cli/internal/filters"
	"github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/require"
)

// cancelAfter cancels a context once AWS has answered a number of calls.
type cancelAfter struct {
	mu     sync.Mutex
	calls  int
	at     int
	cancel context.CancelFunc
}

func (c *cancelAfter) answered() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	if c.calls == c.at {
		c.cancel()
	}
}

type countedLambda struct {
	LambdaAPI
	*cancelAfter
}

func (c countedLambda) ListFunctions(ctx context.Context, in *lambda.ListFunctionsInput, o ...func(*lambda.Options)) (*lambda.ListFunctionsOutput, error) {
	defer c.answered()
	return c.LambdaAPI.ListFunctions(ctx, in, o...)
}

func (c countedLambda) GetFunctionConfiguration(ctx context.Context, in *lambda.GetFunctionConfigurationInput, o ...func(*lambda.Options)) (*lambda.GetFunctionConfigurationOutput, error) {
	defer c.answered()
	return c.LambdaAPI.GetFunctionConfiguration(ctx, in, o...)
}

type countedS3 struct {
	S3API
	*cancelAfter
}

func (c countedS3) ListObjectsV2(ctx context.Context, in *s3.ListObjectsV2Input, o ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	defer c.answered()
	return c.S3API.ListObjectsV2(ctx, in, o...)
}

func (c countedS3) HeadObject(ctx context.Context, in *s3.HeadObjectInput, o ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	defer c.answered()
	return c.S3API.HeadObject(ctx, in, o...)
}

func (c countedS3) DownloadObject(ctx context.Context, in *transfermanager.DownloadObjectInput, o ...func(*transfermanager.Options)) (*transfermanager.DownloadObjectOutput, error) {
	defer c.answered()
	return c.S3API.DownloadObject(ctx, in, o...)
}

type countedECS struct {
	fake *FakeECSClient
	*cancelAfter
}

func (c countedECS) ListClusters(ctx context.Context, in *ecs.ListClustersInput, o ...func(*ecs.Options)) (*ecs.ListClustersOutput, error) {
	defer c.answered()
	return c.fake.ListClusters(ctx, in, o...)
}

func (c countedECS) DescribeClusters(ctx context.Context, in *ecs.DescribeClustersInput, o ...func(*ecs.Options)) (*ecs.DescribeClustersOutput, error) {
	defer c.answered()
	return c.fake.DescribeClusters(ctx, in, o...)
}

func (c countedECS) ListServices(ctx context.Context, in *ecs.ListServicesInput, o ...func(*ecs.Options)) (*ecs.ListServicesOutput, error) {
	defer c.answered()
	return c.fake.ListServices(ctx, in, o...)
}

func (c countedECS) DescribeServices(ctx context.Context, in *ecs.DescribeServicesInput, o ...func(*ecs.Options)) (*ecs.DescribeServicesOutput, error) {
	defer c.answered()
	return c.fake.DescribeServices(ctx, in, o...)
}

func (c countedECS) ListTasks(ctx context.Context, in *ecs.ListTasksInput, o ...func(*ecs.Options)) (*ecs.ListTasksOutput, error) {
	defer c.answered()
	return c.fake.ListTasks(ctx, in, o...)
}

func (c countedECS) DescribeTasks(ctx context.Context, in *ecs.DescribeTasksInput, o ...func(*ecs.Options)) (*ecs.DescribeTasksOutput, error) {
	defer c.answered()
	return c.fake.DescribeTasks(ctx, in, o...)
}

// A harvest cancelled after any of its calls to AWS but the last must fail:
// what it has found by then is not everything that is running.
func TestAHarvestCancelledPartWayReturnsAnError(t *testing.T) {
	log := logger.NewStandardLogger()
	everything := &filters.ResourceFilterOptions{}
	bucket := map[string][]byte{"a.txt": []byte("a"), "b.txt": []byte("b"), "c/d.txt": []byte("d")}

	for name, harvest := range map[string]func(context.Context, *cancelAfter) error{
		"lambda functions": func(ctx context.Context, calls *cancelAfter) error {
			client := fakeLambdaClientWithFunctions("alpha", "beta", "gamma")
			client.PageSize = 2
			for i := range client.Functions {
				client.Functions[i].PackageType = types.PackageTypeImage
			}
			_, err := getLambdaPackageDataFromClient(ctx, countedLambda{client, calls}, everything, log)
			return err
		},
		"lambda workloads": func(ctx context.Context, calls *cancelAfter) error {
			client := acmeFunctions()
			client.PageSize = 1
			_, err := lambdaWorkloads(ctx, countedLambda{client, calls}, everything.Compile(), log)
			return err
		},
		"s3 objects, downloaded": func(ctx context.Context, calls *cancelAfter) error {
			_, err := getS3DataFromClient(ctx, countedS3{checksummedBucket(bucket), calls}, fakeS3TestBucketName, nil, nil, nil, nil, DefaultDownloadLimits, log)
			return err
		},
		"s3 objects, from their checksums": func(ctx context.Context, calls *cancelAfter) error {
			_, err := getS3DataFromMetadataClient(ctx, countedS3{checksummedBucket(bucket), calls}, fakeS3TestBucketName, nil, nil, nil, nil, DefaultDownloadLimits, false, log)
			return err
		},
		"ecs workloads": func(ctx context.Context, calls *cancelAfter) error {
			client := &FakeECSClient{
				Clusters:    []ecsTypes.Cluster{{ClusterName: aws.String("prod")}},
				ServiceArns: []string{billingServiceArn},
				Services:    []ecsTypes.Service{billingService()},
				TaskPages:   [][]ecsTypes.Task{{billingTask(billingContainer(billingImage, billingSha))}},
			}
			_, err := ecsWorkloads(ctx, countedECS{client, calls}, everything.Compile(), everything.Compile(), log)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			uncancelled := &cancelAfter{}
			require.NoError(t, harvest(context.Background(), uncancelled))
			require.Greater(t, uncancelled.calls, 1)

			for at := 1; at < uncancelled.calls; at++ {
				ctx, cancel := context.WithCancel(context.Background())
				err := harvest(ctx, &cancelAfter{at: at, cancel: cancel})
				require.ErrorIsf(t, err, context.Canceled, "cancelled after %d of %d calls", at, uncancelled.calls)
			}
		})
	}
}

func TestListingECSClustersAndServicesWithACancelledContextReturnsAnError(t *testing.T) {
	client := &FakeECSClient{
		Clusters:    []ecsTypes.Cluster{{ClusterName: aws.String("prod")}},
		ServiceArns: []string{billingServiceArn},
		Services:    []ecsTypes.Service{billingService()},
	}
	everything := (&filters.ResourceFilterOptions{}).Compile()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	_, _, err := getFilteredECSClusters(cancelled, client, &[]ecsTypes.Cluster{}, everything, nil, logger.NewStandardLogger())
	require.ErrorIs(t, err, context.Canceled)

	_, _, err = getFilteredECSServicesInCluster(cancelled, client, "prod", &[]ecsTypes.Service{}, everything, nil, logger.NewStandardLogger())
	require.ErrorIs(t, err, context.Canceled)
}
