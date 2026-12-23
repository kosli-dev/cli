package aws

import (
	"context"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/filters"
	"github.com/kosli-dev/cli/internal/logger"
)

// This file is the snapshot lambda --generic path only. Nothing here is called
// by the legacy path, so the report today's command sends cannot change.

// GetLambdaWorkloads is the version 1 workload of every function the filter
// keeps, for snapshot lambda --generic.
func (staticCreds *AWSStaticCreds) GetLambdaWorkloads(ctx context.Context, filter *filters.ResourceFilterOptions, logger *logger.Logger) ([]envreport.Workload, error) {
	client, err := NewLambdaClientFunc(ctx, staticCreds)
	if err != nil {
		return nil, err
	}
	return lambdaWorkloads(ctx, client, filter.Compile(), logger)
}

// lambdaWorkloads is the version 1 workload of every function the filter keeps,
// warning, as the legacy path does, when it leaves out every one. The listing holds
// all a workload needs, so no function is fetched again on its own.
func lambdaWorkloads(ctx context.Context, client LambdaAPI, filter *filters.CompiledResourceFilter, logger *logger.Logger) ([]envreport.Workload, error) {
	functions, listed, err := getFilteredLambdaFuncs(ctx, client, nil, &[]types.FunctionConfiguration{}, filter)
	if err != nil {
		return nil, err
	}
	filter.WarnIfLeftOutAll(listed, len(*functions), "lambda functions", logger)
	workloads := []envreport.Workload{}
	for _, function := range *functions {
		workload, err := lambdaWorkload(function)
		if err != nil {
			return nil, err
		}
		workloads = append(workloads, workload)
	}
	return workloads, nil
}

// lambdaWorkload is one function running its package as a single artifact, its
// version the instance. The sha and start time are the typed report's, so the two
// cannot disagree on how AWS's values are read. The version is always $LATEST, the
// only one a listing returns unless asked for all.
func lambdaWorkload(function types.FunctionConfiguration) (envreport.Workload, error) {
	name := aws.ToString(function.FunctionName)
	typed, err := processOneLambdaFunc(aws.ToString(function.LastModified), aws.ToString(function.CodeSha256), name, function.PackageType)
	if err != nil {
		return envreport.Workload{}, err
	}
	sha := typed.Digests[name]
	return envreport.Workload{
		ID:   aws.ToString(function.FunctionArn),
		Name: name,
		Kind: "function",
		Components: []envreport.Component{{
			Name:     name,
			Artifact: envreport.Artifact{Name: name, Fingerprint: &sha},
		}},
		Instances: []envreport.Instance{{
			ID:        aws.ToString(function.Version),
			StartedAt: envreport.UTCTime(time.Unix(typed.LastModifiedTimestamp, 0)),
		}},
	}, nil
}
