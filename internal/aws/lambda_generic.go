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

// LambdaReports are the two reports of one scan: a version 1 workload and the
// typed report's artifact, per function.
type LambdaReports struct {
	Workloads  []envreport.Workload
	LambdaData []*LambdaData
}

// GetLambdaReports lists the functions the filter keeps.
func (staticCreds *AWSStaticCreds) GetLambdaReports(ctx context.Context, filter *filters.ResourceFilterOptions, logger *logger.Logger) (LambdaReports, error) {
	client, err := NewLambdaClientFunc(ctx, staticCreds)
	if err != nil {
		return LambdaReports{}, err
	}
	return lambdaReports(ctx, client, filter.Compile(), logger)
}

// lambdaReports warns when the filter leaves out every function. The listing
// holds all that both reports need, so no function is fetched again on its own.
func lambdaReports(ctx context.Context, client LambdaAPI, filter *filters.CompiledResourceFilter, logger *logger.Logger) (LambdaReports, error) {
	functions, listed, err := getFilteredLambdaFuncs(ctx, client, nil, &[]types.FunctionConfiguration{}, filter)
	if err != nil {
		return LambdaReports{}, err
	}
	filter.WarnIfLeftOutAll(listed, len(*functions), "lambda functions", logger)
	reports := LambdaReports{Workloads: []envreport.Workload{}, LambdaData: []*LambdaData{}}
	for _, function := range *functions {
		typed, err := processOneLambdaFunc(aws.ToString(function.LastModified), aws.ToString(function.CodeSha256), aws.ToString(function.FunctionName), function.PackageType)
		if err != nil {
			return LambdaReports{}, err
		}
		reports.Workloads = append(reports.Workloads, lambdaWorkload(function, typed))
		reports.LambdaData = append(reports.LambdaData, typed)
	}
	return reports, nil
}

// lambdaWorkload is one function running its package as a single artifact, its
// version the instance. The sha and start time are the typed report's, so the two
// cannot disagree on how AWS's values are read. The version is always $LATEST, the
// only one a listing returns unless asked for all.
func lambdaWorkload(function types.FunctionConfiguration, typed *LambdaData) envreport.Workload {
	name := aws.ToString(function.FunctionName)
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
	}
}
