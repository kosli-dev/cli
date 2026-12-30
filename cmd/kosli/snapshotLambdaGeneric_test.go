package main

import (
	"context"
	"fmt"
	"io"
	"testing"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/kosli-dev/cli/internal/aws"
	"github.com/kosli-dev/cli/internal/filters"
	log "github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/require"
)

func TestSnapshotLambdaHasAHiddenGenericFlag(t *testing.T) {
	previous := global
	global = &GlobalOpts{}
	t.Cleanup(func() { global = previous })
	cmd := newSnapshotLambdaCmd(io.Discard)

	flag := cmd.Flags().Lookup("generic")

	require.NotNil(t, flag)
	require.True(t, flag.Hidden)
	require.Equal(t, "false", flag.DefValue)
}

func (suite *SnapshotLambdaTestSuite) TestSnapshotLambdaGenericCmd() {
	envName := "snapshot-lambda-generic-only-env"
	CreateEnv(global.Org, envName, "lambda", suite.T())
	useFakeLambdaFunctions()
	runTestCmd(suite.T(), []cmdTestCase{
		{
			name:   "snapshot lambda --generic reports a workload per function",
			cmd:    fmt.Sprintf(`snapshot lambda %s --generic %s`, envName, suite.defaultKosliArguments),
			golden: "[2] workloads were reported to environment " + envName + "\n",
		},
		{
			name:       "the snapshot holds one artifact per function",
			cmd:        fmt.Sprintf(`get snapshot %s --output json %s`, envName, suite.defaultKosliArguments),
			goldenJson: []jsonCheck{{"artifacts", "length:2"}},
		},
	})
}

// The generic report of the functions a typed report has just recorded has the same
// fingerprints, so the server records no second snapshot. --generic never falls
// back, so its success shows that the server takes the generic route.
func (suite *SnapshotLambdaTestSuite) TestSnapshotLambdaCmdAfterTypedAddsNoSnapshot() {
	envName := "snapshot-lambda-after-typed-env"
	CreateEnv(global.Org, envName, "lambda", suite.T())
	useFakeLambdaFunctions()
	lambdaData, err := new(aws.AWSStaticCreds).GetLambdaPackageData(context.Background(), &filters.ResourceFilterOptions{}, log.NewLogger(io.Discard, io.Discard, false))
	suite.Require().NoError(err)
	sendTypedReport(suite.T(), envName, "lambda", &aws.LambdaEnvRequest{Artifacts: lambdaData})

	runTestCmd(suite.T(), []cmdTestCase{
		{
			name:   "snapshot lambda reports the same functions",
			cmd:    fmt.Sprintf(`snapshot lambda %s %s`, envName, suite.defaultKosliArguments),
			golden: "2 lambda functions were reported to environment " + envName + "\n",
		},
		{
			name:   "snapshot lambda --generic reports the same functions",
			cmd:    fmt.Sprintf(`snapshot lambda %s --generic %s`, envName, suite.defaultKosliArguments),
			golden: "[2] workloads were reported to environment " + envName + "\n",
		},
		{
			name:       "the typed report's snapshot holds both functions",
			cmd:        fmt.Sprintf(`get snapshot %s#1 --output json %s`, envName, suite.defaultKosliArguments),
			goldenJson: []jsonCheck{{"artifacts", "length:2"}},
		},
		{
			wantError: true,
			name:      "the environment has only the typed report's snapshot",
			cmd:       fmt.Sprintf(`get snapshot %s#2 %s`, envName, suite.defaultKosliArguments),
			golden: "Error: Org: 'docs-cmd-test-user'. Snapshot '" + envName + "#2' resolves to '" +
				envName + "#2'. len(snapshots) == 1. Indexes are 1-based\n",
		},
	})
}

// useFakeLambdaFunctions makes lambda clients created during the test list a zip
// function and an image function, with the ARN and version AWS gives each.
func useFakeLambdaFunctions() {
	function := func(name, sha string, packageType types.PackageType) types.FunctionConfiguration {
		return types.FunctionConfiguration{
			FunctionName: awssdk.String(name),
			FunctionArn:  awssdk.String("arn:aws:lambda:eu-west-1:123456789012:function:" + name),
			Version:      awssdk.String("$LATEST"),
			PackageType:  packageType,
			CodeSha256:   awssdk.String(sha),
			LastModified: awssdk.String("2025-11-24T16:00:00.000+0000"),
		}
	}
	client := &aws.FakeLambdaClient{Functions: []types.FunctionConfiguration{
		function("invoice-mailer", "dmt9/3Vn0qE4zsxWiTFJLYp6lome9cGFfART5995HT0=", types.PackageTypeZip),
		function("thumbnailer", "e908950659e56bb886acbb0ecf9b8f38bf6e0382ede71095e166269ee4db601e", types.PackageTypeImage),
	}}
	aws.NewLambdaClientFunc = func(_ context.Context, _ *aws.AWSStaticCreds) (aws.LambdaAPI, error) {
		return client, nil
	}
}
