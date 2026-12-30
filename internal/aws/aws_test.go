package aws

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"regexp"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/kosli-dev/cli/internal/filters"
	"github.com/kosli-dev/cli/internal/logger"
	"github.com/kosli-dev/cli/internal/testHelpers"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type AWSTestSuite struct {
	suite.Suite
}

func (suite *AWSTestSuite) TestFormatLambdaLastModified() {
	for _, t := range []struct {
		name         string
		lastModified string
		want         time.Time
		wantErr      bool
	}{
		{
			name:         "valid last modified get converted",
			lastModified: "2023-01-22T15:04:05.000+0000",
		},
		{
			name:         "invalid format causes an error",
			lastModified: "2023-01-22",
			wantErr:      true,
		},
	} {
		suite.Run(t.name, func() {
			got, err := formatLambdaLastModified(t.lastModified)
			require.False(suite.T(), (err != nil) != t.wantErr,
				"formatLambdaLastModified() error = %v, wantErr %v", err, t.wantErr)
			if !t.wantErr {
				date, err := time.Parse("2006-01-02T15:04:05.000+0000", t.lastModified)
				require.NoError(suite.T(), err)
				require.Equal(suite.T(), date, got)
			}
		})
	}
}

func (suite *AWSTestSuite) TestDecodeLambdaFingerprint() {
	for _, t := range []struct {
		name              string
		base64Fingerprint string
		wantFingerprint   string
		wantErr           bool
	}{
		{
			name:              "valid base64 fingerprint gets decoded and converted",
			base64Fingerprint: "16ikLdccyKitxEizXiYBnXQUOkf2Y49MagwOKmTykdg=",
			wantFingerprint:   "d7a8a42dd71cc8a8adc448b35e26019d74143a47f6638f4c6a0c0e2a64f291d8",
		},
		{
			name:              "invalid base64 string causes an error",
			base64Fingerprint: "2023-01-22",
			wantErr:           true,
		},
	} {
		suite.Run(t.name, func() {
			got, err := decodeBase64Sha256(t.base64Fingerprint)
			require.False(suite.T(), (err != nil) != t.wantErr,
				"decodeBase64Sha256() error = %v, wantErr %v", err, t.wantErr)
			if !t.wantErr {
				require.Equal(suite.T(), t.wantFingerprint, got)
			}
		})
	}
}

func (suite *AWSTestSuite) TestProcessOneLambdaFunc() {
	const (
		base64Fingerprint = "16ikLdccyKitxEizXiYBnXQUOkf2Y49MagwOKmTykdg="
		hexFingerprint    = "d7a8a42dd71cc8a8adc448b35e26019d74143a47f6638f4c6a0c0e2a64f291d8"
		lastModified      = "2024-01-15T10:30:00.000+0000"
		functionName      = "my-func"
	)
	for _, t := range []struct {
		name            string
		packageType     types.PackageType
		codeSha256      string
		wantFingerprint string
		wantErr         bool
	}{
		{
			name:            "a Zip function fingerprint is decoded from base64",
			packageType:     types.PackageTypeZip,
			codeSha256:      base64Fingerprint,
			wantFingerprint: hexFingerprint,
		},
		{
			name:            "an Image function fingerprint is used as reported",
			packageType:     types.PackageTypeImage,
			codeSha256:      hexFingerprint,
			wantFingerprint: hexFingerprint,
		},
		{
			name:            "a package type the SDK does not know yet is not decoded",
			packageType:     types.PackageType("Wasm"),
			codeSha256:      hexFingerprint,
			wantFingerprint: hexFingerprint,
		},
		{
			name:        "a Zip function with a non-base64 fingerprint causes an error",
			packageType: types.PackageTypeZip,
			codeSha256:  "2023-01-22",
			wantErr:     true,
		},
	} {
		suite.Run(t.name, func() {
			got, err := processOneLambdaFunc(lastModified, t.codeSha256, functionName, t.packageType)
			require.False(suite.T(), (err != nil) != t.wantErr,
				"processOneLambdaFunc() error = %v, wantErr %v", err, t.wantErr)
			if !t.wantErr {
				require.Equal(suite.T(), t.wantFingerprint, got.Digests[functionName])
				want, err := time.Parse("2006-01-02T15:04:05.000+0000", lastModified)
				require.NoError(suite.T(), err)
				require.Equal(suite.T(), want.Unix(), got.LastModifiedTimestamp)
			}
		})
	}
}

func (suite *AWSTestSuite) TestNewEcsTaskData() {
	taskARN := ""
	cluster := "foo"
	service := "bar"
	digests := map[string]string{}
	time := time.Now()
	expected := &EcsTaskData{
		TaskArn:   taskARN,
		Cluster:   cluster,
		Service:   service,
		Digests:   digests,
		StartedAt: time.Unix(),
	}
	got := NewEcsTaskData(taskARN, cluster, service, digests, time)
	require.Equal(suite.T(), expected, got)
}

func (suite *AWSTestSuite) TestGetConfigOptFns() {
	for _, t := range []struct {
		name         string
		creds        *AWSStaticCreds
		wantedLength int
	}{
		{
			name:         "no creds provided results in an empty list of OptFns",
			creds:        &AWSStaticCreds{},
			wantedLength: 0,
		},
		{
			name: "specifying the region results in one OptFns",
			creds: &AWSStaticCreds{
				Region: "eu-central-1",
			},
			wantedLength: 1,
		},
		{
			name: "specifying the region and only one auth value results in one OptFns",
			creds: &AWSStaticCreds{
				Region:      "eu-central-1",
				AccessKeyID: "ssss",
			},
			wantedLength: 1,
		},
		{
			name: "specifying the region and both auth value results in two OptFns",
			creds: &AWSStaticCreds{
				Region:          "eu-central-1",
				AccessKeyID:     "ssss",
				SecretAccessKey: "sssss",
			},
			wantedLength: 2,
		},
		{
			name: "specifying the both auth value results in one OptFns",
			creds: &AWSStaticCreds{
				AccessKeyID:     "ssss",
				SecretAccessKey: "sssss",
			},
			wantedLength: 1,
		},
	} {
		suite.Run(t.name, func() {
			got := t.creds.GetConfigOptFns()
			require.Len(suite.T(), got, t.wantedLength)
		})
	}
}

func (suite *AWSTestSuite) TestNewAWSConfigFromEnvOrFlags() {
	for _, t := range []struct {
		name        string
		creds       *AWSStaticCreds
		checkRegion bool
		checkAuth   bool
		wantErr     bool
	}{
		{
			name:  "not providing creds still produces a config",
			creds: &AWSStaticCreds{},
		},
		{
			name: "a provided region is configured in the returned config",
			creds: &AWSStaticCreds{
				Region: "eu-central-1",
			},
			checkRegion: true,
		},
		{
			name: "a provided region and auth are configured in the returned config",
			creds: &AWSStaticCreds{
				Region:          "eu-central-1",
				AccessKeyID:     "ssss",
				SecretAccessKey: "ssss",
			},
			checkRegion: true,
			checkAuth:   true,
		},
	} {
		suite.Run(t.name, func() {
			config, err := t.creds.NewAWSConfigFromEnvOrFlags(context.Background())
			require.False(suite.T(), (err != nil) != t.wantErr,
				"NewAWSConfigFromEnvOrFlags(context.Background()) error = %v, wantErr %v", err, t.wantErr)
			if !t.wantErr {
				require.NotNil(suite.T(), config)
				if t.checkRegion {
					require.Equal(suite.T(), config.Region, t.creds.Region)
				}
				if t.checkAuth {
					c, err := config.Credentials.Retrieve(context.TODO())
					require.NoError(suite.T(), err)
					require.Equal(suite.T(), c.AccessKeyID, t.creds.AccessKeyID)
					require.Equal(suite.T(), c.SecretAccessKey, t.creds.SecretAccessKey)
				}
			}
		})
	}
}

func (suite *AWSTestSuite) TestAWSClients() {
	for _, t := range []struct {
		name    string
		creds   *AWSStaticCreds
		wantErr bool
	}{
		{
			name:  "not providing creds still produces valid clients",
			creds: &AWSStaticCreds{},
		},
		{
			name: "a provided region can produce valid clients",
			creds: &AWSStaticCreds{
				Region: "eu-central-1",
			},
		},
		{
			name: "a provided region and auth can produce clients",
			creds: &AWSStaticCreds{
				Region:          "eu-central-1",
				AccessKeyID:     "ssss",
				SecretAccessKey: "ssss",
			},
		},
	} {
		suite.Run(t.name, func() {
			s3Client, err := t.creds.NewS3Client(context.Background())
			require.False(suite.T(), (err != nil) != t.wantErr,
				"NewS3Client(context.Background()) error = %v, wantErr %v", err, t.wantErr)
			if !t.wantErr {
				require.NotNil(suite.T(), s3Client)
			}

			lambdaClient, err := t.creds.NewLambdaClient(context.Background())
			require.False(suite.T(), (err != nil) != t.wantErr,
				"NewLambdaClient(context.Background()) error = %v, wantErr %v", err, t.wantErr)
			if !t.wantErr {
				require.NotNil(suite.T(), lambdaClient)
			}

			ecsClient, err := t.creds.NewECSClient(context.Background())
			require.False(suite.T(), (err != nil) != t.wantErr,
				"NewECSClient(context.Background()) error = %v, wantErr %v", err, t.wantErr)
			if !t.wantErr {
				require.NotNil(suite.T(), ecsClient)
			}
		})
	}
}

// The tests below make actual calls to AWS API.
// Some test cases test failing the requests and others test passing them
// The passing cases require AWS creds to be exported in the env, otherwise,
// they are skipped
// All cases will run in CI

// TestGetLambdaReports is a smoke test for the real AWS integration.
// Filtering logic and fingerprint processing are covered by fake-backed tests
// (TestGetFilteredLambdaFuncs, TestLambdaReports).
// These cases prove the real SDK wiring works, and that a real listing holds
// what fetching each function gives.
func (suite *AWSTestSuite) TestGetLambdaReports() {
	type expectedFunction struct {
		name        string
		fingerprint string
	}
	for _, t := range []struct {
		name              string
		requireEnvVars    bool
		creds             *AWSStaticCreds
		filter            *filters.ResourceFilterOptions
		expectedFunctions []expectedFunction
		wantErr           bool
	}{
		{
			name: "invalid credentials causes an error",
			creds: &AWSStaticCreds{
				Region:          "eu-central-1",
				AccessKeyID:     "ssss",
				SecretAccessKey: "ssss",
			},
			filter:  &filters.ResourceFilterOptions{IncludeNames: []string{"cli-tests"}},
			wantErr: true,
		},
		{
			name: "can get zip package lambda function data",
			creds: &AWSStaticCreds{
				Region: "eu-central-1",
			},
			filter: &filters.ResourceFilterOptions{IncludeNames: []string{"cli-tests"}},
			expectedFunctions: []expectedFunction{{name: "cli-tests",
				fingerprint: "321e3c38e91262e5c72df4bd405e9b177b6f4d750e1af0b78ca2e2b85d6f91b4"}},
			requireEnvVars: true,
		},
		{
			name: "can get image package lambda function data",
			creds: &AWSStaticCreds{
				Region: "eu-central-1",
			},
			filter: &filters.ResourceFilterOptions{IncludeNames: []string{"cli-tests-docker"}},
			expectedFunctions: []expectedFunction{{name: "cli-tests-docker",
				fingerprint: "81c39092d135020659861cec366f275aba0340cd9644e1856baca6f8a3d296f9"}},
			requireEnvVars: true,
		},
	} {
		suite.Run(t.name, func() {
			skipIfCredsUnset(suite.T(), t.requireEnvVars, t.creds)
			reports, err := t.creds.GetLambdaReports(context.Background(), t.filter, logger.NewStandardLogger())
			require.False(suite.T(), (err != nil) != t.wantErr,
				"GetLambdaReports(context.Background()) error = %v, wantErr %v", err, t.wantErr)
			if !t.wantErr {
				data := reports.LambdaData
				fetched, err := t.creds.GetLambdaPackageData(context.Background(), t.filter, logger.NewStandardLogger())
				require.NoError(suite.T(), err)
				require.ElementsMatch(suite.T(), fetched, data)
				require.Len(suite.T(), reports.Workloads, len(t.expectedFunctions))
				require.Len(suite.T(), data, len(t.expectedFunctions))
				for _, expected := range t.expectedFunctions {
					found := false
					for _, item := range data {
						if fingerprint, ok := item.Digests[expected.name]; ok && fingerprint == expected.fingerprint {
							found = true
							break
						}
					}
					require.True(suite.T(), found, "expected function %s with fingerprint %s not found", expected.name, expected.fingerprint)
				}
			}
		})
	}
}

// TestGetS3Data is a smoke test for the real AWS integration.
// Path and regex filtering, fingerprinting and naming, pagination and error
// propagation are covered by fake-backed tests (TestGetS3DataFromClient,
// TestGetS3DataFromClientFilterEquivalence). These cases prove the real SDK
// wiring works.
func (suite *AWSTestSuite) TestGetS3Data() {
	for _, t := range []struct {
		name            string
		requireEnvVars  bool // indicates that a test case needs real credentials from env vars
		creds           *AWSStaticCreds
		bucketName      string
		includePaths    []string
		excludePaths    []string
		wantFingerprint string
		wantErr         bool
	}{
		{
			name: "invalid credentials causes an error",
			creds: &AWSStaticCreds{
				Region:          "eu-central-1",
				AccessKeyID:     "ssss",
				SecretAccessKey: "ssss",
			},
			bucketName: "kosli-cli-public",
			wantErr:    true,
		},
		{
			name: "providing wrong region causes an error",
			creds: &AWSStaticCreds{
				Region: "ap-south-1",
			},
			bucketName:     "kosli-cli-public",
			requireEnvVars: true,
			wantErr:        true,
		},
		{
			name: "can get S3 bucket data from entire bucket",
			creds: &AWSStaticCreds{
				Region: "eu-central-1",
			},
			bucketName:     "kosli-cli-public",
			requireEnvVars: true,
		},
		{
			name: "can get S3 bucket data. includePaths is a file",
			creds: &AWSStaticCreds{
				Region: "eu-central-1",
			},
			bucketName:      "kosli-cli-public",
			includePaths:    []string{"README.md"},
			requireEnvVars:  true,
			wantFingerprint: "77b1b4df1eb620e05ce365e9e84d37a7e04fde8a66251c121773d013dfba0ee6",
		},
	} {
		suite.Run(t.name, func() {
			skipIfCredsUnset(suite.T(), t.requireEnvVars, t.creds)
			data, err := t.creds.GetS3Data(context.Background(), t.bucketName, t.includePaths, nil, t.excludePaths, nil, DefaultDownloadLimits, logger.NewStandardLogger())
			require.False(suite.T(), (err != nil) != t.wantErr,
				"GetS3Data(context.Background()) error = %v, wantErr %v", err, t.wantErr)
			if !t.wantErr {
				if t.wantFingerprint == "" {
					require.Contains(suite.T(), data[0].Digests, t.bucketName)
				} else {
					require.Equal(suite.T(), t.wantFingerprint, data[0].Digests[t.bucketName])
				}
			}
		})
	}
}

func (suite *AWSTestSuite) TestShouldExcludePath() {
	mustCompile := func(patterns []string) []*regexp.Regexp {
		compiled, err := compilePathRegex(patterns)
		require.NoError(suite.T(), err)
		return compiled
	}
	for _, t := range []struct {
		name         string
		key          string
		includePaths []string
		includeRegex []string
		excludePaths []string
		excludeRegex []string
		wantExclude  bool
	}{
		{
			name: "no filters set => include everything",
			key:  "images/foo.png",
		},
		{
			name:         "literal exclude prefix excludes matching key",
			key:          "logs/app.log",
			excludePaths: []string{"logs/"},
			wantExclude:  true,
		},
		{
			name:         "literal exclude prefix leaves non-matching key included",
			key:          "data/x.csv",
			excludePaths: []string{"logs/"},
		},
		{
			name:         "regex exclude matches by pattern",
			key:          "images/foo.png",
			excludeRegex: []string{`.*\.png$`},
			wantExclude:  true,
		},
		{
			name:         "regex exclude does not match non-png",
			key:          "images/foo.jpg",
			excludeRegex: []string{`.*\.png$`},
		},
		{
			name:         "multiple exclude regex patterns OR together — first matches",
			key:          "images/foo.png",
			excludeRegex: []string{`.*\.png$`, `.*\.gif$`},
			wantExclude:  true,
		},
		{
			name:         "multiple exclude regex patterns OR together — second matches",
			key:          "images/foo.gif",
			excludeRegex: []string{`.*\.png$`, `.*\.gif$`},
			wantExclude:  true,
		},
		{
			name:         "multiple exclude regex patterns OR together — none matches",
			key:          "images/foo.jpg",
			excludeRegex: []string{`.*\.png$`, `.*\.gif$`},
		},
		{
			name:         "multiple include regex patterns OR together — any match keeps the key",
			key:          "data/file.csv",
			includeRegex: []string{`.*\.json$`, `.*\.csv$`},
		},
		{
			name:         "regex include matches by pattern",
			key:          "data/file.csv",
			includeRegex: []string{`.*\.csv$`},
		},
		{
			name:         "regex include excludes anything that does not match",
			key:          "data/file.txt",
			includeRegex: []string{`.*\.csv$`},
			wantExclude:  true,
		},
		{
			name:         "literal and regex combine within exclude — either match wins",
			key:          "images/foo.png",
			excludePaths: []string{"logs/"},
			excludeRegex: []string{`.*\.png$`},
			wantExclude:  true,
		},
		{
			name:         "literal and regex combine within include — either match keeps the key",
			key:          "data/file.csv",
			includePaths: []string{"README.md"},
			includeRegex: []string{`.*\.csv$`},
		},
	} {
		suite.Run(t.name, func() {
			got := shouldExcludePath(t.key, t.includePaths, mustCompile(t.includeRegex), t.excludePaths, mustCompile(t.excludeRegex))
			require.Equal(suite.T(), t.wantExclude, got)
		})
	}
}

func (suite *AWSTestSuite) TestCompilePathRegex() {
	for _, t := range []struct {
		name     string
		patterns []string
		wantErr  bool
		wantLen  int
	}{
		{name: "nil input returns nil", patterns: nil, wantLen: 0},
		{name: "empty input returns nil", patterns: []string{}, wantLen: 0},
		{name: "valid patterns compile", patterns: []string{`.*\.png$`, `^logs/`}, wantLen: 2},
		{name: "invalid pattern returns an error", patterns: []string{`[invalid`}, wantErr: true},
		{name: "one invalid pattern in a list returns an error", patterns: []string{`.*\.png$`, `[invalid`}, wantErr: true},
	} {
		suite.Run(t.name, func() {
			got, err := compilePathRegex(t.patterns)
			require.Equal(suite.T(), t.wantErr, err != nil,
				"compilePathRegex() error = %v, wantErr %v", err, t.wantErr)
			if !t.wantErr {
				require.Len(suite.T(), got, t.wantLen)
			}
		})
	}
}

func (suite *AWSTestSuite) TestGetEcsReports() {
	for _, t := range []struct {
		name                 string
		requireEnvVars       bool // indicates that a test case needs real credentials from env vars
		creds                *AWSStaticCreds
		clusterFilter        *filters.ResourceFilterOptions
		serviceFilter        *filters.ResourceFilterOptions
		minNumberOfArtifacts int
		wantErr              bool
	}{
		{
			name: "invalid credentials causes an error",
			creds: &AWSStaticCreds{
				Region:          "eu-central-1",
				AccessKeyID:     "ssss",
				SecretAccessKey: "ssss",
			},
			clusterFilter: &filters.ResourceFilterOptions{IncludeNames: []string{"merkely"}},
			wantErr:       true,
		},
		{
			name: "can get ECS data without any filters",
			creds: &AWSStaticCreds{
				Region: "eu-central-1",
			},
			minNumberOfArtifacts: 1,
			requireEnvVars:       true,
		},
		{
			name: "can get ECS data with cluster name alone",
			creds: &AWSStaticCreds{
				Region: "eu-central-1",
			},
			clusterFilter:        &filters.ResourceFilterOptions{IncludeNames: []string{"merkely"}},
			minNumberOfArtifacts: 1,
			requireEnvVars:       true,
		},
		{
			name: "providing the wrong region finds 0 artifacts",
			creds: &AWSStaticCreds{
				Region: "ap-south-1",
			},
			clusterFilter:        &filters.ResourceFilterOptions{IncludeNames: []string{"merkely"}},
			minNumberOfArtifacts: 0,
			requireEnvVars:       true,
		},
		{
			name: "can get ECS data with exclude names",
			creds: &AWSStaticCreds{
				Region: "eu-central-1",
			},
			clusterFilter:        &filters.ResourceFilterOptions{ExcludeNames: []string{"slackapp"}},
			minNumberOfArtifacts: 1,
			requireEnvVars:       true,
		},
		{
			name: "can get ECS data with exclude names regex",
			creds: &AWSStaticCreds{
				Region: "eu-central-1",
			},
			clusterFilter:        &filters.ResourceFilterOptions{ExcludeNamesRegex: []string{"slack.*"}},
			minNumberOfArtifacts: 1,
			requireEnvVars:       true,
		},
		{
			name: "can get ECS data with cluster names regex",
			creds: &AWSStaticCreds{
				Region: "eu-central-1",
			},
			clusterFilter:        &filters.ResourceFilterOptions{IncludeNamesRegex: []string{"^merk.*"}},
			minNumberOfArtifacts: 1,
			requireEnvVars:       true,
		},
		{
			name: "can get ECS data with service names",
			creds: &AWSStaticCreds{
				Region: "eu-central-1",
			},
			clusterFilter:        &filters.ResourceFilterOptions{IncludeNames: []string{"merkely"}},
			serviceFilter:        &filters.ResourceFilterOptions{IncludeNames: []string{"kosli"}},
			minNumberOfArtifacts: 1,
			requireEnvVars:       true,
		},
		{
			name: "can get ECS data with service names regex",
			creds: &AWSStaticCreds{
				Region: "eu-central-1",
			},
			clusterFilter:        &filters.ResourceFilterOptions{IncludeNames: []string{"merkely"}},
			serviceFilter:        &filters.ResourceFilterOptions{IncludeNamesRegex: []string{"^kos.*"}},
			minNumberOfArtifacts: 1,
			requireEnvVars:       true,
		},
		{
			name: "can get ECS data with service names regex",
			creds: &AWSStaticCreds{
				Region: "eu-central-1",
			},
			clusterFilter:        &filters.ResourceFilterOptions{IncludeNames: []string{"merkely"}},
			serviceFilter:        &filters.ResourceFilterOptions{IncludeNamesRegex: []string{"^kos.*"}},
			minNumberOfArtifacts: 1,
			requireEnvVars:       true,
		},
		{
			name: "can get ECS data with exclude service names",
			creds: &AWSStaticCreds{
				Region: "eu-central-1",
			},
			clusterFilter:        &filters.ResourceFilterOptions{IncludeNames: []string{"merkely"}},
			serviceFilter:        &filters.ResourceFilterOptions{ExcludeNames: []string{"kosli"}},
			minNumberOfArtifacts: 0,
			requireEnvVars:       true,
		},
		{
			name: "can get ECS data with exclude service names regex",
			creds: &AWSStaticCreds{
				Region: "eu-central-1",
			},
			clusterFilter:        &filters.ResourceFilterOptions{IncludeNames: []string{"merkely"}},
			serviceFilter:        &filters.ResourceFilterOptions{ExcludeNamesRegex: []string{"^kos.*"}},
			minNumberOfArtifacts: 0,
			requireEnvVars:       true,
		},
	} {
		suite.Run(t.name, func() {
			skipIfCredsUnset(suite.T(), t.requireEnvVars, t.creds)
			if t.clusterFilter == nil {
				t.clusterFilter = new(filters.ResourceFilterOptions)
			}
			if t.serviceFilter == nil {
				t.serviceFilter = new(filters.ResourceFilterOptions)
			}
			reports, err := t.creds.GetEcsReports(context.Background(), t.clusterFilter, t.serviceFilter, logger.NewStandardLogger())
			require.False(suite.T(), (err != nil) != t.wantErr,
				"GetEcsReports(context.Background()) error = %v, wantErr %v", err, t.wantErr)
			if !t.wantErr {
				require.GreaterOrEqual(suite.T(), len(reports.TasksData), t.minNumberOfArtifacts)
			}
		})
	}
}

// helper to build a FakeLambdaClient with named functions for testing
func fakeLambdaClientWithFunctions(names ...string) *FakeLambdaClient {
	fns := make([]types.FunctionConfiguration, len(names))
	lastModified := "2024-01-15T10:30:00.000+0000"
	codeSha256 := "abc123"
	for i, name := range names {
		n := name
		fns[i] = types.FunctionConfiguration{
			FunctionName: &n,
			CodeSha256:   &codeSha256,
			LastModified: &lastModified,
			PackageType:  types.PackageTypeZip,
		}
	}
	return &FakeLambdaClient{Functions: fns}
}

func functionNames(result *[]types.FunctionConfiguration) []string {
	names := make([]string, len(*result))
	for i, f := range *result {
		names[i] = *f.FunctionName
	}
	return names
}

func (suite *AWSTestSuite) TestGetFilteredLambdaFuncs() {
	for _, t := range []struct {
		name          string
		functions     []string
		filter        *filters.ResourceFilterOptions
		pageSize      int
		expectedNames []string
		wantErr       bool
	}{
		{
			name:          "no filter returns all functions",
			functions:     []string{"alpha", "beta", "gamma"},
			filter:        &filters.ResourceFilterOptions{},
			expectedNames: []string{"alpha", "beta", "gamma"},
		},
		{
			name:          "empty function list returns empty result",
			functions:     []string{},
			filter:        &filters.ResourceFilterOptions{},
			expectedNames: []string{},
		},
		{
			name:          "IncludeNames filters to matching functions",
			functions:     []string{"alpha", "beta", "gamma"},
			filter:        &filters.ResourceFilterOptions{IncludeNames: []string{"beta"}},
			expectedNames: []string{"beta"},
		},
		{
			name:          "IncludeNames with multiple names",
			functions:     []string{"alpha", "beta", "gamma"},
			filter:        &filters.ResourceFilterOptions{IncludeNames: []string{"alpha", "gamma"}},
			expectedNames: []string{"alpha", "gamma"},
		},
		{
			name:          "IncludeNamesRegex filters by pattern",
			functions:     []string{"alpha", "beta", "gamma"},
			filter:        &filters.ResourceFilterOptions{IncludeNamesRegex: []string{"^a.*"}},
			expectedNames: []string{"alpha"},
		},
		{
			name:          "ExcludeNames removes matching functions",
			functions:     []string{"alpha", "beta", "gamma"},
			filter:        &filters.ResourceFilterOptions{ExcludeNames: []string{"beta"}},
			expectedNames: []string{"alpha", "gamma"},
		},
		{
			name:          "ExcludeNamesRegex removes matching pattern",
			functions:     []string{"alpha", "beta", "gamma"},
			filter:        &filters.ResourceFilterOptions{ExcludeNamesRegex: []string{"^[bg].*"}},
			expectedNames: []string{"alpha"},
		},
		{
			name:      "combined ExcludeNames and ExcludeNamesRegex",
			functions: []string{"alpha", "beta", "gamma", "delta"},
			filter: &filters.ResourceFilterOptions{
				ExcludeNames:      []string{"alpha"},
				ExcludeNamesRegex: []string{"^d.*"},
			},
			expectedNames: []string{"beta", "gamma"},
		},
		{
			name:          "multi-page results with filtering across pages",
			functions:     []string{"alpha", "beta", "gamma", "delta"},
			filter:        &filters.ResourceFilterOptions{IncludeNamesRegex: []string{"^[ag].*"}},
			pageSize:      2,
			expectedNames: []string{"alpha", "gamma"},
		},
		{
			name:          "multi-page results without filtering",
			functions:     []string{"alpha", "beta", "gamma"},
			filter:        &filters.ResourceFilterOptions{},
			pageSize:      1,
			expectedNames: []string{"alpha", "beta", "gamma"},
		},
		{
			name:      "invalid regex causes an error",
			functions: []string{"alpha"},
			filter:    &filters.ResourceFilterOptions{IncludeNamesRegex: []string{"invalid["}},
			wantErr:   true,
		},
		{
			// an invalid pattern is only reported once filtering a function reaches it,
			// so functions settled by ExcludeNames are filtered without error
			name:      "invalid regex behind an excluded literal name is not reached",
			functions: []string{"alpha"},
			filter: &filters.ResourceFilterOptions{
				ExcludeNames:      []string{"alpha"},
				ExcludeNamesRegex: []string{"invalid["},
			},
			expectedNames: []string{},
		},
		{
			name:      "invalid regex is reported once a function does not match the excluded literal name",
			functions: []string{"alpha", "beta"},
			filter: &filters.ResourceFilterOptions{
				ExcludeNames:      []string{"alpha"},
				ExcludeNamesRegex: []string{"invalid["},
			},
			wantErr: true,
		},
	} {
		suite.Run(t.name, func() {
			client := fakeLambdaClientWithFunctions(t.functions...)
			if t.pageSize > 0 {
				client.PageSize = t.pageSize
			}
			compiledFilter := t.filter.Compile()

			result, _, err := getFilteredLambdaFuncs(context.Background(), client, nil, &[]types.FunctionConfiguration{}, compiledFilter)
			if t.wantErr {
				require.Error(suite.T(), err)
				return
			}
			require.NoError(suite.T(), err)
			require.ElementsMatch(suite.T(), t.expectedNames, functionNames(result))
		})
	}
}

func (suite *AWSTestSuite) TestGetLambdaPackageDataFromClient() {
	// base64-encoded SHA256 that decodes to a known hex fingerprint
	zipCodeSha256 := "Mh48OOkSYuXHLfS9QF6bF3tvTXUOGvC3jKLiuF1vkbQ="
	expectedZipFingerprint := "321e3c38e91262e5c72df4bd405e9b177b6f4d750e1af0b78ca2e2b85d6f91b4"
	// Image package types use the raw CodeSha256 (not base64-decoded)
	imageCodeSha256 := "e908950659e56bb886acbb0ecf9b8f38bf6e0382ede71095e166269ee4db601e"
	lastModified := "2024-01-15T10:30:00.000+0000"

	for _, t := range []struct {
		name                string
		client              *FakeLambdaClient
		filter              *filters.ResourceFilterOptions
		expectedDigests     map[string]string // functionName -> fingerprint
		wantErr             bool
		wantErrMsgSubstring string
	}{
		{
			name: "single Zip function returns decoded fingerprint",
			client: func() *FakeLambdaClient {
				fnName := "zip-func"
				return &FakeLambdaClient{Functions: []types.FunctionConfiguration{
					{FunctionName: &fnName, CodeSha256: &zipCodeSha256, LastModified: &lastModified, PackageType: types.PackageTypeZip},
				}}
			}(),
			filter:          &filters.ResourceFilterOptions{},
			expectedDigests: map[string]string{"zip-func": expectedZipFingerprint},
		},
		{
			name: "single Image function returns raw CodeSha256",
			client: func() *FakeLambdaClient {
				fnName := "image-func"
				return &FakeLambdaClient{Functions: []types.FunctionConfiguration{
					{FunctionName: &fnName, CodeSha256: &imageCodeSha256, LastModified: &lastModified, PackageType: types.PackageTypeImage},
				}}
			}(),
			filter:          &filters.ResourceFilterOptions{},
			expectedDigests: map[string]string{"image-func": imageCodeSha256},
		},
		{
			name: "multiple functions processed concurrently",
			client: func() *FakeLambdaClient {
				fn1 := "zip-func"
				fn2 := "image-func"
				return &FakeLambdaClient{Functions: []types.FunctionConfiguration{
					{FunctionName: &fn1, CodeSha256: &zipCodeSha256, LastModified: &lastModified, PackageType: types.PackageTypeZip},
					{FunctionName: &fn2, CodeSha256: &imageCodeSha256, LastModified: &lastModified, PackageType: types.PackageTypeImage},
				}}
			}(),
			filter: &filters.ResourceFilterOptions{},
			expectedDigests: map[string]string{
				"zip-func":   expectedZipFingerprint,
				"image-func": imageCodeSha256,
			},
		},
		{
			name: "empty function list returns empty result",
			client: &FakeLambdaClient{
				Functions: []types.FunctionConfiguration{},
			},
			filter:          &filters.ResourceFilterOptions{},
			expectedDigests: map[string]string{},
		},
		{
			name: "GetFunctionConfiguration error propagates",
			client: func() *FakeLambdaClient {
				fnName := "will-fail"
				return &FakeLambdaClient{
					Functions: []types.FunctionConfiguration{
						{FunctionName: &fnName, CodeSha256: &zipCodeSha256, LastModified: &lastModified, PackageType: types.PackageTypeZip},
					},
					GetFunctionConfigurationErr: fmt.Errorf("simulated AWS error"),
				}
			}(),
			filter:  &filters.ResourceFilterOptions{},
			wantErr: true,
		},
	} {
		suite.Run(t.name, func() {
			data, err := getLambdaPackageDataFromClient(context.Background(), t.client, t.filter, logger.NewStandardLogger())
			if t.wantErr {
				require.Error(suite.T(), err)
				return
			}
			require.NoError(suite.T(), err)

			gotDigests := map[string]string{}
			for _, d := range data {
				for name, fp := range d.Digests {
					gotDigests[name] = fp
				}
			}
			require.Equal(suite.T(), t.expectedDigests, gotDigests)
		})
	}
}

func (suite *AWSTestSuite) TestGetLambdaPackageDataFromClientWarnsWhenFiltersLeaveOutEveryFunction() {
	const warning = "the include/exclude filters left out all 3 lambda functions"
	for _, t := range []struct {
		name     string
		filter   *filters.ResourceFilterOptions
		wantWarn bool
	}{
		{name: "warns when no function across the pages matches", filter: &filters.ResourceFilterOptions{IncludeNames: []string{"alhpa"}}, wantWarn: true},
		{name: "no warning when a function on a later page matches", filter: &filters.ResourceFilterOptions{IncludeNames: []string{"gamma"}}},
		{name: "no warning without a filter", filter: &filters.ResourceFilterOptions{}},
	} {
		suite.Run(t.name, func() {
			client := fakeLambdaClientWithFunctions("alpha", "beta", "gamma")
			client.PageSize = 2
			// the fake's CodeSha256 is not base64, which only an Image package accepts
			for i := range client.Functions {
				client.Functions[i].PackageType = types.PackageTypeImage
			}
			var warnings bytes.Buffer
			_, err := getLambdaPackageDataFromClient(context.Background(), client, t.filter, logger.NewLogger(io.Discard, &warnings, false))
			require.NoError(suite.T(), err)
			if t.wantWarn {
				require.Contains(suite.T(), warnings.String(), warning)
				return
			}
			require.NotContains(suite.T(), warnings.String(), warning)
		})
	}
}

// Fixture object bodies for the fake-backed S3 tests, with the SHA-256 of each
// body. digest.FileSha256 is a plain SHA-256 of the file content, so a
// single-object bucket fingerprints to the digest of its body.
const (
	fakeReadmeBody       = "# readme\n"
	fakeReadmeSha256     = "4b2b418bbeeb44157535c731f489f6e1dc506a2acd39171ca9afef9f5d17aa7d"
	fakeTemplateBody     = "key: value\n"
	fakeTemplateSha256   = "0ddd3d77338ca222ab064e214bbec3a4547e9d33801912eaacc7b4b4e27e1a91"
	fakeNotesBody        = "some notes\n"
	fakeS3TestBucketName = "test-bucket"
)

func (suite *AWSTestSuite) TestGetS3DataFromClient() {
	earlier := time.Date(2024, 1, 15, 10, 30, 0, 0, time.UTC)
	later := time.Date(2024, 3, 20, 8, 0, 0, 0, time.UTC)
	muchLater := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)

	for _, t := range []struct {
		name             string
		objects          map[string][]byte
		lastModified     map[string]time.Time
		pageSize         int
		includePaths     []string
		includeRegex     []string
		excludePaths     []string
		excludeRegex     []string
		listErr          error
		downloadErr      error
		wantFingerprint  string // only asserted when set
		wantLastModified int64  // only asserted when non-zero
		wantErr          bool
		wantErrMsg       string
	}{
		{
			name: "a single object is fingerprinted as a file and named after the bucket",
			objects: map[string][]byte{
				"README.md": []byte(fakeReadmeBody),
			},
			wantFingerprint: fakeReadmeSha256,
		},
		{
			name: "a single nested object is still fingerprinted as a file",
			objects: map[string][]byte{
				"dummy/dummy_2/template.yml": []byte(fakeTemplateBody),
			},
			wantFingerprint: fakeTemplateSha256,
		},
		{
			name: "multiple objects are fingerprinted as a directory named after the bucket",
			objects: map[string][]byte{
				"README.md": []byte(fakeReadmeBody),
				"notes.txt": []byte(fakeNotesBody),
				"a/b/c.yml": []byte(fakeTemplateBody),
			},
		},
		{
			name: "folder markers are skipped, leaving a single file",
			objects: map[string][]byte{
				"dummy/":          nil,
				"dummy/dummy_2/":  nil,
				"dummy/README.md": []byte(fakeReadmeBody),
			},
			wantFingerprint: fakeReadmeSha256,
		},
		{
			name: "objects spread over several pages are all downloaded",
			objects: map[string][]byte{
				"README.md": []byte(fakeReadmeBody),
				"notes.txt": []byte(fakeNotesBody),
				"other.yml": []byte(fakeTemplateBody),
			},
			pageSize: 1,
		},
		{
			name: "includePaths selects a single object",
			objects: map[string][]byte{
				"README.md": []byte(fakeReadmeBody),
				"notes.txt": []byte(fakeNotesBody),
			},
			includePaths:    []string{"README.md"},
			wantFingerprint: fakeReadmeSha256,
		},
		{
			name: "includePaths matches a nested path by prefix",
			objects: map[string][]byte{
				"README.md":                  []byte(fakeReadmeBody),
				"dummy/dummy_2/template.yml": []byte(fakeTemplateBody),
			},
			includePaths:    []string{"dummy/dummy_2"},
			wantFingerprint: fakeTemplateSha256,
		},
		{
			name: "a leading slash in includePaths is ignored",
			objects: map[string][]byte{
				"README.md":                  []byte(fakeReadmeBody),
				"dummy/dummy_2/template.yml": []byte(fakeTemplateBody),
			},
			includePaths:    []string{"/dummy/dummy_2"},
			wantFingerprint: fakeTemplateSha256,
		},
		{
			name: "includeRegex selects matching objects",
			objects: map[string][]byte{
				"README.md": []byte(fakeReadmeBody),
				"notes.txt": []byte(fakeNotesBody),
			},
			includeRegex:    []string{`.*\.md$`},
			wantFingerprint: fakeReadmeSha256,
		},
		{
			name: "excludePaths removes matching objects",
			objects: map[string][]byte{
				"README.md": []byte(fakeReadmeBody),
				"notes.txt": []byte(fakeNotesBody),
			},
			excludePaths:    []string{"notes.txt"},
			wantFingerprint: fakeReadmeSha256,
		},
		{
			name: "excludeRegex removes matching objects",
			objects: map[string][]byte{
				"README.md": []byte(fakeReadmeBody),
				"notes.txt": []byte(fakeNotesBody),
			},
			excludeRegex:    []string{`.*\.txt$`},
			wantFingerprint: fakeReadmeSha256,
		},
		{
			name: "the reported timestamp is the newest matched object",
			objects: map[string][]byte{
				"README.md": []byte(fakeReadmeBody),
				"notes.txt": []byte(fakeNotesBody),
			},
			lastModified: map[string]time.Time{
				"README.md": earlier,
				"notes.txt": later,
			},
			wantLastModified: later.Unix(),
		},
		{
			name: "objects filtered out do not affect the reported timestamp",
			objects: map[string][]byte{
				"README.md": []byte(fakeReadmeBody),
				"notes.txt": []byte(fakeNotesBody),
				"skip.txt":  []byte(fakeNotesBody),
			},
			lastModified: map[string]time.Time{
				"README.md": earlier,
				"notes.txt": later,
				"skip.txt":  muchLater,
			},
			excludePaths:     []string{"skip.txt"},
			wantLastModified: later.Unix(),
		},
		{
			name: "an invalid include regex is an error",
			objects: map[string][]byte{
				"README.md": []byte(fakeReadmeBody),
			},
			includeRegex: []string{"invalid["},
			wantErr:      true,
			wantErrMsg:   "invalid path regex pattern",
		},
		{
			name: "an invalid exclude regex is an error",
			objects: map[string][]byte{
				"README.md": []byte(fakeReadmeBody),
			},
			excludeRegex: []string{"invalid["},
			wantErr:      true,
			wantErrMsg:   "invalid path regex pattern",
		},
		{
			name: "a listing error propagates",
			objects: map[string][]byte{
				"README.md": []byte(fakeReadmeBody),
			},
			listErr: fmt.Errorf("simulated AWS listing error"),
			wantErr: true,
		},
		{
			name: "a download error propagates",
			objects: map[string][]byte{
				"README.md": []byte(fakeReadmeBody),
			},
			downloadErr: fmt.Errorf("simulated AWS download error"),
			wantErr:     true,
		},
	} {
		suite.Run(t.name, func() {
			client := &FakeS3Client{
				Bucket:            fakeS3TestBucketName,
				Objects:           t.objects,
				LastModified:      t.lastModified,
				PageSize:          t.pageSize,
				ListObjectsV2Err:  t.listErr,
				DownloadObjectErr: t.downloadErr,
			}

			data, err := getS3DataFromClient(context.Background(), client, fakeS3TestBucketName, t.includePaths,
				t.includeRegex, t.excludePaths, t.excludeRegex, DefaultDownloadLimits, logger.NewStandardLogger())

			if t.wantErr {
				require.Error(suite.T(), err)
				if t.wantErrMsg != "" {
					require.Contains(suite.T(), err.Error(), t.wantErrMsg)
				}
				return
			}
			require.NoError(suite.T(), err)
			require.Len(suite.T(), data, 1)

			require.Len(suite.T(), data[0].Digests, 1, "the bucket is the only artifact")
			require.Contains(suite.T(), data[0].Digests, fakeS3TestBucketName)
			require.NotEmpty(suite.T(), data[0].Digests[fakeS3TestBucketName])
			if t.wantFingerprint != "" {
				require.Equal(suite.T(), t.wantFingerprint, data[0].Digests[fakeS3TestBucketName])
			}
			if t.wantLastModified != 0 {
				require.Equal(suite.T(), t.wantLastModified, data[0].LastModifiedTimestamp)
			}
		})
	}
}

// fakeEmptyBucketSha256 is the fingerprint of an empty directory, which a
// bucket with nothing to fingerprint is reported with.
const fakeEmptyBucketSha256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// A bucket with nothing to fingerprint is still the one artifact of the
// snapshot, whether it lists no objects or the filters leave none. Only the
// log line tells the two apart, since a filter that leaves nothing may be
// mistyped.
func (suite *AWSTestSuite) TestGetS3DataFromClientReportsNothingToFingerprintAsAnEmptyBucket() {
	readme := map[string][]byte{"README.md": []byte(fakeReadmeBody)}
	const (
		emptyBucketLog = "bucket [" + fakeS3TestBucketName + "] holds no objects; reporting it as an empty bucket\n"
		filteredLog    = "[warning] no object in bucket [" + fakeS3TestBucketName + "] matches the include and exclude filters (or the bucket is empty); reporting it as an empty bucket\n"
	)
	for _, t := range []struct {
		name         string
		objects      map[string][]byte
		includePaths []string
		includeRegex []string
		excludePaths []string
		excludeRegex []string
		wantInfo     string
		wantWarning  string
	}{
		{name: "no objects at all", objects: map[string][]byte{}, wantInfo: emptyBucketLog},
		{name: "only folder markers", objects: map[string][]byte{"dummy/": nil, "dummy/dummy_2/": nil}, wantInfo: emptyBucketLog},
		{name: "--include matches nothing", objects: readme, includePaths: []string{"non-existing.md"}, wantWarning: filteredLog},
		{name: "--include-regex matches nothing", objects: readme, includeRegex: []string{`.*\.yml$`}, wantWarning: filteredLog},
		{name: "--exclude removes everything", objects: readme, excludePaths: []string{"README.md"}, wantWarning: filteredLog},
		{name: "--exclude-regex removes everything", objects: readme, excludeRegex: []string{`.*\.md$`}, wantWarning: filteredLog},
		{name: "an empty bucket with a filter set", objects: map[string][]byte{}, includePaths: []string{"README.md"}, wantWarning: filteredLog},
	} {
		suite.Run(t.name, func() {
			client := &FakeS3Client{Bucket: fakeS3TestBucketName, Objects: t.objects}
			var info, warnings bytes.Buffer

			data, err := getS3DataFromClient(context.Background(), client, fakeS3TestBucketName, t.includePaths, t.includeRegex,
				t.excludePaths, t.excludeRegex, DefaultDownloadLimits, logger.NewLogger(&info, &warnings, false))

			require.NoError(suite.T(), err)
			require.Equal(suite.T(), []*S3Data{{
				Digests:               map[string]string{fakeS3TestBucketName: fakeEmptyBucketSha256},
				LastModifiedTimestamp: 0,
			}}, data)
			require.Equal(suite.T(), t.wantInfo, info.String())
			require.Equal(suite.T(), t.wantWarning, warnings.String())
		})
	}
}

// TestGetS3DataFromClientFilterEquivalence asserts that filtering a bucket down
// to a subset produces the same fingerprint as a bucket that only ever held
// that subset. This pins down what the filters select without hardcoding
// directory digests, which the include/exclude cases in TestGetS3DataFromClient
// cannot do once more than one object survives filtering.
func (suite *AWSTestSuite) TestGetS3DataFromClientFilterEquivalence() {
	allObjects := map[string][]byte{
		"README.md":                  []byte(fakeReadmeBody),
		"notes.txt":                  []byte(fakeNotesBody),
		"dummy/dummy_2/template.yml": []byte(fakeTemplateBody),
	}

	fingerprint := func(objects map[string][]byte, includePaths, includeRegex, excludePaths, excludeRegex []string) string {
		client := &FakeS3Client{Bucket: fakeS3TestBucketName, Objects: objects}
		data, err := getS3DataFromClient(context.Background(), client, fakeS3TestBucketName, includePaths,
			includeRegex, excludePaths, excludeRegex, DefaultDownloadLimits, logger.NewStandardLogger())
		require.NoError(suite.T(), err)
		require.Len(suite.T(), data, 1)
		require.Len(suite.T(), data[0].Digests, 1)
		for _, digest := range data[0].Digests {
			return digest
		}
		return ""
	}

	for _, t := range []struct {
		name           string
		includePaths   []string
		includeRegex   []string
		excludePaths   []string
		excludeRegex   []string
		expectedSubset map[string][]byte
	}{
		{
			name:         "includePaths keeps only the named prefix",
			includePaths: []string{"dummy"},
			expectedSubset: map[string][]byte{
				"dummy/dummy_2/template.yml": []byte(fakeTemplateBody),
			},
		},
		{
			name:         "excludePaths drops only the named prefix",
			excludePaths: []string{"dummy"},
			expectedSubset: map[string][]byte{
				"README.md": []byte(fakeReadmeBody),
				"notes.txt": []byte(fakeNotesBody),
			},
		},
		{
			name:         "includeRegex keeps every matching key",
			includeRegex: []string{`.*\.(md|txt)$`},
			expectedSubset: map[string][]byte{
				"README.md": []byte(fakeReadmeBody),
				"notes.txt": []byte(fakeNotesBody),
			},
		},
		{
			name:         "excludeRegex drops every matching key",
			excludeRegex: []string{`^dummy/.*`},
			expectedSubset: map[string][]byte{
				"README.md": []byte(fakeReadmeBody),
				"notes.txt": []byte(fakeNotesBody),
			},
		},
	} {
		suite.Run(t.name, func() {
			filtered := fingerprint(allObjects, t.includePaths, t.includeRegex, t.excludePaths, t.excludeRegex)
			unfiltered := fingerprint(t.expectedSubset, nil, nil, nil, nil)
			require.Equal(suite.T(), unfiltered, filtered,
				"filtering the full bucket should fingerprint identically to a bucket holding only the expected subset")
		})
	}
}

func (suite *AWSTestSuite) TestGetS3DataFromClientRejectsKeysWithDotDotSegments() {
	trustedBody := []byte("trusted release content\n")
	attackerBody := []byte("attacker controlled content\n")

	poisoned := &FakeS3Client{
		Bucket: fakeS3TestBucketName,
		Objects: map[string][]byte{
			"protected/release.bin":                      trustedBody,
			"uploads/user-a/../../protected/release.bin": attackerBody,
		},
	}

	_, err := getS3DataFromClient(context.Background(), poisoned, fakeS3TestBucketName, nil, nil, nil, nil, DefaultDownloadLimits, logger.NewStandardLogger())
	require.Error(suite.T(), err, "a key containing a \"..\" segment must fail the snapshot instead of silently overwriting another object's download")
	require.Contains(suite.T(), err.Error(), "uploads/user-a/../../protected/release.bin")
}

// Neither key holds a ".." segment; both fold onto one virtual path.
func (suite *AWSTestSuite) TestGetS3DataFromClientCollidingKeysAreAnError() {
	client := &FakeS3Client{
		Bucket: fakeS3TestBucketName,
		Objects: map[string][]byte{
			"a//b": []byte(fakeReadmeBody),
			"a/b":  []byte(fakeTemplateBody),
		},
	}

	_, err := getS3DataFromClient(context.Background(), client, fakeS3TestBucketName, nil, nil, nil, nil, DefaultDownloadLimits, logger.NewStandardLogger())
	require.Error(suite.T(), err)
	require.Contains(suite.T(), err.Error(), "[a//b]", "the error must name both colliding keys")
	require.Contains(suite.T(), err.Error(), "[a/b]", "the error must name both colliding keys")
	require.Contains(suite.T(), err.Error(), "--exclude-regex")
}

// An object "a" alongside the prefix "a/" is legal in S3 and impossible in a
// directory tree.
func (suite *AWSTestSuite) TestGetS3DataFromClientObjectAndPrefixCollideAreAnError() {
	client := &FakeS3Client{
		Bucket: fakeS3TestBucketName,
		Objects: map[string][]byte{
			"a":   []byte(fakeReadmeBody),
			"a/b": []byte(fakeTemplateBody),
		},
	}

	_, err := getS3DataFromClient(context.Background(), client, fakeS3TestBucketName, nil, nil, nil, nil, DefaultDownloadLimits, logger.NewStandardLogger())
	require.Error(suite.T(), err)
	require.Contains(suite.T(), err.Error(), "object key [a]", "the error must name the object")
	require.Contains(suite.T(), err.Error(), "object key [a/b]", "the error must name an object under the prefix")
	require.Contains(suite.T(), err.Error(), "--exclude-regex")
}

// Equal fingerprints mean the odd-shaped keys landed on the same paths as the
// plain ones.
func (suite *AWSTestSuite) TestGetS3DataFromClientKeepsTodaysLayoutForUnusualKeys() {
	unusualBody := []byte("unusual key content\n")
	otherBody := []byte("other content\n")
	thirdBody := []byte("third content\n")

	unusual := &FakeS3Client{
		Bucket: fakeS3TestBucketName,
		Objects: map[string][]byte{
			"/lead.txt": unusualBody,
			"a//b":      otherBody,
			"./c.txt":   thirdBody,
			`d\e.txt`:   []byte(fakeNotesBody),
		},
	}
	today := &FakeS3Client{
		Bucket: fakeS3TestBucketName,
		Objects: map[string][]byte{
			"lead.txt": unusualBody,
			"a/b":      otherBody,
			"c.txt":    thirdBody,
			`d\e.txt`:  []byte(fakeNotesBody),
		},
	}

	unusualData, err := getS3DataFromClient(context.Background(), unusual, fakeS3TestBucketName, nil, nil, nil, nil, DefaultDownloadLimits, logger.NewStandardLogger())
	require.NoError(suite.T(), err)
	todayData, err := getS3DataFromClient(context.Background(), today, fakeS3TestBucketName, nil, nil, nil, nil, DefaultDownloadLimits, logger.NewStandardLogger())
	require.NoError(suite.T(), err)
	require.Len(suite.T(), unusualData, 1)
	require.Len(suite.T(), todayData, 1)

	require.Equal(suite.T(), todayData[0].Digests, unusualData[0].Digests,
		"odd-shaped keys accepted by the containment rule must still fingerprint identically to the plain keys they land on")
}

func skipIfCredsUnset(T *testing.T, requireEnvVars bool, creds *AWSStaticCreds) {
	if requireEnvVars {
		// skips the test case if it requires env vars and they are not set
		testHelpers.SkipIfEnvVarUnset(T, []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"})
	}
}

// In order for 'go test' to run this suite, we need to create
// a normal test function and pass our suite to suite.Run
func TestAWSTestSuite(t *testing.T) {
	suite.Run(t, new(AWSTestSuite))
}
