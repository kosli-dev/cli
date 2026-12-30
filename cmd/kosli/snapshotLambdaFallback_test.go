package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/kosli-dev/cli/internal/aws"
	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/filters"
	log "github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/require"
)

func TestSnapshotLambdaSendsTheTypedReportWhenTheGenericRouteIsForbidden(t *testing.T) {
	useFakeLambdaFunctions()
	t.Cleanup(aws.ResetLambdaClientFactory)
	server, fake := newFakeSnapshotServer(t)
	fake.statusByPath = map[string]int{"/api/v2/environments/acme/prod/report": http.StatusForbidden}

	out, err := runAWSSnapshot(t, server.URL, "lambda", "prod", "--function-names", "invoice-mailer")

	require.NoError(t, err)
	require.Equal(t, "1 lambda functions were reported to environment prod\n", out)
	require.Len(t, fake.recorded, 2)
	require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
	// The hex form of the base64 sha useFakeLambdaFunctions gives invoice-mailer.
	sha := "766b7dff7567d2a138cecc568931492d8a7a96899ef5c1857c0453e7df791d3d"
	require.Equal(t, genericReportOf(map[string]any{
		"id":   "arn:aws:lambda:eu-west-1:123456789012:function:invoice-mailer",
		"name": "invoice-mailer",
		"kind": "function",
		"components": []any{map[string]any{
			"name":     "invoice-mailer",
			"artifact": map[string]any{"name": "invoice-mailer", "fingerprint": sha},
		}},
		"instances": []any{map[string]any{"id": "$LATEST", "started_at": "2025-11-24T16:00:00Z"}},
	}), fake.recorded[0].body)
	require.Equal(t, "/api/v2/environments/acme/prod/report/lambda", fake.recorded[1].path)
	require.Equal(t, map[string]any{"artifacts": []any{map[string]any{
		"digests":           map[string]any{"invoice-mailer": sha},
		"creationTimestamp": float64(1764000000),
	}}}, fake.recorded[1].body)
}

// The server stores the functions a generic report sends as one artifact each.
func (suite *SnapshotLambdaTestSuite) TestSnapshotLambdaGenericReport() {
	envName := "snapshot-lambda-generic-only-env"
	CreateEnv(global.Org, envName, "lambda", suite.T())
	useFakeLambdaFunctions()
	sendGenericReport(suite.T(), envName, "lambda", envreport.FullReport(suite.lambdaReports().Workloads))

	runTestCmd(suite.T(), []cmdTestCase{
		{
			name:       "the snapshot holds one artifact per function",
			cmd:        fmt.Sprintf(`get snapshot %s --output json %s`, envName, suite.defaultKosliArguments),
			goldenJson: []jsonCheck{{"artifacts", "length:2"}},
		},
	})
}

// The generic report of the functions a typed report has just recorded has the same
// fingerprints, so the server records no second snapshot. sendGenericReport never
// falls back, so its success shows that the server takes the generic route.
func (suite *SnapshotLambdaTestSuite) TestSnapshotLambdaCmdAfterTypedAddsNoSnapshot() {
	envName := "snapshot-lambda-after-typed-env"
	CreateEnv(global.Org, envName, "lambda", suite.T())
	useFakeLambdaFunctions()
	reports := suite.lambdaReports()
	sendTypedReport(suite.T(), envName, "lambda", &aws.LambdaEnvRequest{Artifacts: reports.LambdaData})
	sendGenericReport(suite.T(), envName, "lambda", envreport.FullReport(reports.Workloads))

	runTestCmd(suite.T(), []cmdTestCase{
		{
			name:   "snapshot lambda reports the same functions",
			cmd:    fmt.Sprintf(`snapshot lambda %s %s`, envName, suite.defaultKosliArguments),
			golden: "2 lambda functions were reported to environment " + envName + "\n",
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

// lambdaReports is what a scan of every function finds.
func (suite *SnapshotLambdaTestSuite) lambdaReports() aws.LambdaReports {
	reports, err := new(aws.AWSStaticCreds).GetLambdaReports(context.Background(), &filters.ResourceFilterOptions{}, log.NewLogger(io.Discard, io.Discard, false))
	suite.Require().NoError(err)
	return reports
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
