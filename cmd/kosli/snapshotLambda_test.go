package main

import (
	"context"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/kosli-dev/cli/internal/aws"
	"github.com/stretchr/testify/suite"
)

// Define the suite, and absorb the built-in basic suite
// functionality from testify - including a T() method which
// returns the current testing context
type SnapshotLambdaTestSuite struct {
	suite.Suite
	defaultKosliArguments string
	envName               string
	zipFunctionName       string
	imageFunctionName     string
}

func (suite *SnapshotLambdaTestSuite) SetupTest() {
	suite.envName = "snapshot-lambda-env"
	suite.zipFunctionName = "cli-tests"
	suite.imageFunctionName = "cli-tests-docker"
	global = &GlobalOpts{
		ApiToken: "eyJ0eXAiOiJKV1QiLCJhbGciOiJIUzI1NiJ9.eyJpZCI6ImNkNzg4OTg5In0.e8i_lA_QrEhFncb05Xw6E_tkCHU9QfcY4OLTVUCHffY",
		Org:      "docs-cmd-test-user",
		Host:     "http://localhost:8001",
	}
	suite.defaultKosliArguments = fmt.Sprintf(" --host %s --org %s --api-token %s", global.Host, global.Org, global.ApiToken)

	CreateEnv(global.Org, suite.envName, "lambda", suite.T())

	// Inject fake Lambda client so tests run without AWS credentials.
	// The fake is seeded with two functions matching the names used in test cases.
	zipCodeSha256 := "Mh48OOkSYuXHLfS9QF6bF3tvTXUOGvC3jKLiuF1vkbQ="
	imageCodeSha256 := "e908950659e56bb886acbb0ecf9b8f38bf6e0382ede71095e166269ee4db601e"
	lastModified := "2024-01-15T10:30:00.000+0000"
	zipName := suite.zipFunctionName
	imageName := suite.imageFunctionName
	aws.NewLambdaClientFunc = func(_ context.Context, _ *aws.AWSStaticCreds) (aws.LambdaAPI, error) {
		return &aws.FakeLambdaClient{
			Functions: []types.FunctionConfiguration{
				{
					FunctionName: &zipName,
					CodeSha256:   &zipCodeSha256,
					LastModified: &lastModified,
					PackageType:  types.PackageTypeZip,
				},
				{
					FunctionName: &imageName,
					CodeSha256:   &imageCodeSha256,
					LastModified: &lastModified,
					PackageType:  types.PackageTypeImage,
				},
			},
		}, nil
	}
}

func (suite *SnapshotLambdaTestSuite) TearDownTest() {
	aws.ResetLambdaClientFactory()
}

func (suite *SnapshotLambdaTestSuite) TestSnapshotLambdaCmd() {
	tests := []cmdTestCase{
		{
			name:   "snapshot lambda works with deprecated --function-name for Zip package type",
			cmd:    fmt.Sprintf(`snapshot lambda %s %s --function-name %s`, suite.envName, suite.defaultKosliArguments, suite.zipFunctionName),
			golden: fmt.Sprintf("Flag --function-name has been deprecated, use --function-names instead\n1 lambda functions were reported to environment %s\n", suite.envName),
		},
		{
			name:   "snapshot lambda works with --function-names for Zip package type",
			cmd:    fmt.Sprintf(`snapshot lambda %s %s --function-names %s`, suite.envName, suite.defaultKosliArguments, suite.zipFunctionName),
			golden: fmt.Sprintf("1 lambda functions were reported to environment %s\n", suite.envName),
		},
		{
			name:   "snapshot lambda works with --function-names taking a list of functions",
			cmd:    fmt.Sprintf(`snapshot lambda %s %s --function-names %s,%s`, suite.envName, suite.defaultKosliArguments, suite.zipFunctionName, suite.imageFunctionName),
			golden: fmt.Sprintf("2 lambda functions were reported to environment %s\n", suite.envName),
		},
		{
			name:   "snapshot lambda works with --function-names for Image package type",
			cmd:    fmt.Sprintf(`snapshot lambda %s %s --function-names %s`, suite.envName, suite.defaultKosliArguments, suite.imageFunctionName),
			golden: fmt.Sprintf("1 lambda functions were reported to environment %s\n", suite.envName),
		},
		{
			name:   "snapshot lambda works with --function-names and deprecated --function-version which is ignored",
			cmd:    fmt.Sprintf(`snapshot lambda %s %s --function-names %s --function-version 317`, suite.envName, suite.defaultKosliArguments, suite.zipFunctionName),
			golden: fmt.Sprintf("Flag --function-version has been deprecated, --function-version is no longer supported. It will be removed in a future release.\n1 lambda functions were reported to environment %s\n", suite.envName),
		},
		{
			name:        "snapshot lambda without --function-names will report all lambdas",
			cmd:         fmt.Sprintf(`snapshot lambda %s %s`, suite.envName, suite.defaultKosliArguments),
			goldenRegex: fmt.Sprintf("[0-9]+ lambda functions were reported to environment %s\n", suite.envName),
		},
		{
			wantError: true,
			name:      "snapshot lambda fails when both of --function-name and --function-names are set",
			cmd:       fmt.Sprintf(`snapshot lambda %s --function-name foo --function-names foo %s`, suite.envName, suite.defaultKosliArguments),
			golden:    "Flag --function-name has been deprecated, use --function-names instead\nError: only one of --function-name, --function-names, --exclude is allowed\n",
		},
		{
			wantError: true,
			name:      "snapshot lambda fails if no args are set",
			cmd:       fmt.Sprintf(`snapshot lambda %s`, suite.defaultKosliArguments),
			golden:    "Error: accepts 1 arg(s), received 0\n",
		},
		{
			wantError: true,
			name:      "snapshot lambda fails two args are set",
			cmd:       fmt.Sprintf(`snapshot lambda %s xxx %s --function-names %s`, suite.envName, suite.defaultKosliArguments, suite.zipFunctionName),
			golden:    "Error: accepts 1 arg(s), received 2\n",
		},
		{
			wantError: true,
			name:      "snapshot lambda fails if both --function-names and --exclude are set",
			cmd:       fmt.Sprintf(`snapshot lambda %s %s --function-names %s --exclude function1`, suite.envName, suite.defaultKosliArguments, suite.zipFunctionName),
			golden:    "Error: only one of --function-name, --function-names, --exclude is allowed\n",
		},
		{
			wantError: true,
			name:      "snapshot lambda fails if both --function-names and --exclude-regex are set",
			cmd:       fmt.Sprintf(`snapshot lambda %s %s --function-names %s --exclude-regex function1`, suite.envName, suite.defaultKosliArguments, suite.zipFunctionName),
			golden:    "Error: only one of --function-name, --function-names, --exclude-regex is allowed\n",
		},
		{
			name:        "snapshot lambda works if both --exclude and --exclude-regex are set",
			cmd:         fmt.Sprintf(`snapshot lambda %s %s --exclude %s --exclude-regex function1`, suite.envName, suite.defaultKosliArguments, suite.zipFunctionName),
			goldenRegex: fmt.Sprintf("[0-9]+ lambda functions were reported to environment %s\n", suite.envName),
		},
		{
			wantError: true,
			name:      "snapshot lambda fails if --exclude-regex is an invalid regex, even when --exclude leaves out every function",
			cmd:       fmt.Sprintf(`snapshot lambda %s %s --exclude %s,%s --exclude-regex "[oops"`, suite.envName, suite.defaultKosliArguments, suite.zipFunctionName, suite.imageFunctionName),
			golden:    "Error: invalid --exclude-regex pattern '[oops': error parsing regexp: missing closing ]: `[oops`\n",
		},
		{
			wantError: true,
			name:      "snapshot lambda fails if --function-names-regex is an invalid regex",
			cmd:       fmt.Sprintf(`snapshot lambda %s %s --function-names-regex "[oops"`, suite.envName, suite.defaultKosliArguments),
			golden:    "Error: invalid --function-names-regex pattern '[oops': error parsing regexp: missing closing ]: `[oops`\n",
		},
	}

	for _, t := range tests {
		runTestCmd(suite.T(), []cmdTestCase{t})
	}
}

// In order for 'go test' to run this suite, we need to create
// a normal test function and pass our suite to suite.Run
func TestSnapshotLambdaTestSuite(t *testing.T) {
	suite.Run(t, new(SnapshotLambdaTestSuite))
}
