package aws

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/filters"
	"github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/require"
)

// invoiceMailer is a zip function as ListFunctions returns it, its sha in base64.
func invoiceMailer() types.FunctionConfiguration {
	return types.FunctionConfiguration{
		FunctionName: aws.String("invoice-mailer"),
		FunctionArn:  aws.String("arn:aws:lambda:eu-west-1:123456789012:function:invoice-mailer"),
		Version:      aws.String("$LATEST"),
		PackageType:  types.PackageTypeZip,
		CodeSha256:   aws.String("dmt9/3Vn0qE4zsxWiTFJLYp6lome9cGFfART5995HT0="),
		LastModified: aws.String("2025-11-24T16:00:00.000+0000"),
	}
}

func TestLambdaWorkload(t *testing.T) {
	t.Run("a function is a workload running its package, its version the instance", func(t *testing.T) {
		typed := &LambdaData{
			Digests:               map[string]string{"invoice-mailer": "766b7dff7567d2a138cecc568931492d8a7a96899ef5c1857c0453e7df791d3d"},
			LastModifiedTimestamp: 1764000000,
		}

		actual, err := json.Marshal(lambdaWorkload(invoiceMailer(), typed))

		require.NoError(t, err)
		require.JSONEq(t, `{
			"id": "arn:aws:lambda:eu-west-1:123456789012:function:invoice-mailer",
			"name": "invoice-mailer",
			"kind": "function",
			"components": [{
				"name": "invoice-mailer",
				"artifact": {
					"name": "invoice-mailer",
					"fingerprint": "766b7dff7567d2a138cecc568931492d8a7a96899ef5c1857c0453e7df791d3d"
				}
			}],
			"instances": [{"id": "$LATEST", "started_at": "2025-11-24T16:00:00Z"}]
		}`, string(actual))
	})
}

// thumbnailerSha is an image function's sha, which AWS gives in hex, not base64.
const thumbnailerSha = "e908950659e56bb886acbb0ecf9b8f38bf6e0382ede71095e166269ee4db601e"

// acmeFunctions is a client listing three functions, two to a page.
func acmeFunctions() *FakeLambdaClient {
	importer := invoiceMailer()
	importer.FunctionName = aws.String("invoice-importer")
	thumbnailer := invoiceMailer()
	thumbnailer.FunctionName = aws.String("thumbnailer")
	thumbnailer.PackageType = types.PackageTypeImage
	thumbnailer.CodeSha256 = aws.String(thumbnailerSha)
	return &FakeLambdaClient{
		Functions: []types.FunctionConfiguration{invoiceMailer(), importer, thumbnailer},
		PageSize:  2,
	}
}

func TestLambdaReports(t *testing.T) {
	t.Run("the functions the filter keeps are sent, from every page", func(t *testing.T) {
		filter := &filters.ResourceFilterOptions{ExcludeNames: []string{"invoice-importer"}}
		var warnings bytes.Buffer

		reports, err := lambdaReports(context.Background(), acmeFunctions(), filter.Compile(), logger.NewLogger(io.Discard, &warnings, false))

		require.NoError(t, err)
		shas := map[string]string{}
		for _, workload := range reports.Workloads {
			shas[workload.Name] = *workload.Components[0].Artifact.Fingerprint
		}
		require.Equal(t, map[string]string{
			"invoice-mailer": "766b7dff7567d2a138cecc568931492d8a7a96899ef5c1857c0453e7df791d3d",
			"thumbnailer":    thumbnailerSha,
		}, shas)
		require.Empty(t, warnings.String())
	})

	t.Run("the typed report is the one fetching each function again gives", func(t *testing.T) {
		filter := &filters.ResourceFilterOptions{ExcludeNames: []string{"invoice-importer"}}
		log := logger.NewStandardLogger()
		fetched, err := getLambdaPackageDataFromClient(context.Background(), acmeFunctions(), filter, log)
		require.NoError(t, err)

		reports, err := lambdaReports(context.Background(), acmeFunctions(), filter.Compile(), log)

		require.NoError(t, err)
		require.Len(t, reports.LambdaData, 2)
		require.ElementsMatch(t, fetched, reports.LambdaData)
	})

	t.Run("a filter that leaves out every function warns, and sends none", func(t *testing.T) {
		filter := &filters.ResourceFilterOptions{IncludeNames: []string{"invoice-mialer"}}
		var warnings bytes.Buffer

		reports, err := lambdaReports(context.Background(), acmeFunctions(), filter.Compile(), logger.NewLogger(io.Discard, &warnings, false))

		require.NoError(t, err)
		require.Equal(t, LambdaReports{Workloads: []envreport.Workload{}, LambdaData: []*LambdaData{}}, reports)
		require.Contains(t, warnings.String(), "the include/exclude filters left out all 3 lambda functions")
	})

	for _, tc := range []struct {
		name    string
		spoil   func(function *types.FunctionConfiguration)
		wantErr string
	}{
		{
			name:    "a sha that is not base64",
			spoil:   func(f *types.FunctionConfiguration) { f.CodeSha256 = aws.String("not-base64") },
			wantErr: "illegal base64 data",
		},
		{
			name:    "a modified time in another format",
			spoil:   func(f *types.FunctionConfiguration) { f.LastModified = aws.String("2025-11-24") },
			wantErr: `parsing time "2025-11-24"`,
		},
	} {
		t.Run(tc.name+" fails the snapshot, rather than leaving its function out", func(t *testing.T) {
			client := acmeFunctions()
			tc.spoil(&client.Functions[0])

			reports, err := lambdaReports(context.Background(), client, (&filters.ResourceFilterOptions{}).Compile(), logger.NewStandardLogger())

			require.ErrorContains(t, err, tc.wantErr)
			require.Equal(t, LambdaReports{}, reports)
		})
	}
}
