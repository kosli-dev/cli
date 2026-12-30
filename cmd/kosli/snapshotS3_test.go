package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"testing"

	s3Types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/kosli-dev/cli/internal/aws"
	log "github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/suite"
)

// Define the suite, and absorb the built-in basic suite
// functionality from testify - including a T() method which
// returns the current testing context
type SnapshotS3TestSuite struct {
	suite.Suite
	defaultKosliArguments string
	envName               string
	bucketName            string
}

func (suite *SnapshotS3TestSuite) SetupTest() {
	suite.envName = "snapshot-s3-env"
	suite.bucketName = "kosli-cli-public"
	global = &GlobalOpts{
		ApiToken: "eyJ0eXAiOiJKV1QiLCJhbGciOiJIUzI1NiJ9.eyJpZCI6ImNkNzg4OTg5In0.e8i_lA_QrEhFncb05Xw6E_tkCHU9QfcY4OLTVUCHffY",
		Org:      "docs-cmd-test-user",
		Host:     "http://localhost:8001",
	}
	suite.defaultKosliArguments = fmt.Sprintf(" --host %s --org %s --api-token %s", global.Host, global.Org, global.ApiToken)

	CreateEnv(global.Org, suite.envName, "S3", suite.T())

	// Inject a fake S3 client so tests run without AWS credentials.
	// The fake is seeded with the objects the test cases filter on.
	bucketName := suite.bucketName
	objects := map[string][]byte{
		"README.md":                  []byte("# kosli cli public\n"),
		"dummy/dummy_2/template.yml": []byte("key: value\n"),
	}
	// Only README.md has a stored checksum, so the metadata cases can cover both outcomes.
	readmeSum := sha256.Sum256(objects["README.md"])
	aws.NewS3ClientFunc = func(_ context.Context, _ *aws.AWSStaticCreds) (aws.S3API, error) {
		return &aws.FakeS3Client{
			Bucket:  bucketName,
			Objects: objects,
			Checksums: map[string]aws.FakeS3Checksum{
				"README.md": {SHA256: base64.StdEncoding.EncodeToString(readmeSum[:]), Type: s3Types.ChecksumTypeFullObject},
			},
		}, nil
	}
}

func (suite *SnapshotS3TestSuite) TearDownTest() {
	aws.ResetS3ClientFactory()
}

func (suite *SnapshotS3TestSuite) TestSnapshotS3Cmd() {
	tests := []cmdTestCase{
		{
			name:   "snapshot s3 works with --bucket",
			cmd:    fmt.Sprintf(`snapshot s3 %s %s --bucket %s`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden: "bucket " + suite.bucketName + " was reported to environment " + suite.envName + "\n",
		},
		{
			wantError: true,
			name:      "snapshot s3 fails without --bucket",
			cmd:       fmt.Sprintf(`snapshot s3 %s %s`, suite.envName, suite.defaultKosliArguments),
			golden:    "Error: required flag(s) \"bucket\" not set\n",
		},
		{
			wantError: true,
			name:      "snapshot s3 fails if no args are set",
			cmd:       fmt.Sprintf(`snapshot s3 %s`, suite.defaultKosliArguments),
			golden:    "Error: accepts 1 arg(s), received 0\n",
		},
		{
			wantError: true,
			name:      "snapshot s3 fails two args are set",
			cmd:       fmt.Sprintf(`snapshot s3 %s xxx %s --bucket %s`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden:    "Error: accepts 1 arg(s), received 2\n",
		},
		{
			wantError: true,
			name:      "snapshot s3 fails if --include and --exclude are set",
			cmd:       fmt.Sprintf(`snapshot s3 %s %s --bucket %s --include foo --exclude bar`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden:    "Error: only one of --include, --exclude is allowed\n",
		},
		{
			wantError: true,
			name:      "snapshot s3 fails if --include and --exclude-regex are set",
			cmd:       fmt.Sprintf(`snapshot s3 %s %s --bucket %s --include foo --exclude-regex bar`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden:    "Error: only one of --include, --exclude-regex is allowed\n",
		},
		{
			wantError: true,
			name:      "snapshot s3 fails if --include-regex and --exclude are set",
			cmd:       fmt.Sprintf(`snapshot s3 %s %s --bucket %s --include-regex foo --exclude bar`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden:    "Error: only one of --include-regex, --exclude is allowed\n",
		},
		{
			wantError: true,
			name:      "snapshot s3 fails if --include-regex and --exclude-regex are set",
			cmd:       fmt.Sprintf(`snapshot s3 %s %s --bucket %s --include-regex foo --exclude-regex bar`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden:    "Error: only one of --include-regex, --exclude-regex is allowed\n",
		},
		{
			name:   "can snapshot a subset of files/dirs using --include",
			cmd:    fmt.Sprintf(`snapshot s3 %s %s --bucket %s --include README.md`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden: "bucket kosli-cli-public was reported to environment snapshot-s3-env\n",
		},
		{
			name: "reports an empty bucket, with a warning, when --include does not match any file or dir",
			cmd:  fmt.Sprintf(`snapshot s3 %s %s --bucket %s --include non-existing.md`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden: "[warning] no object in bucket [kosli-cli-public] matches the include and exclude filters (or the bucket is empty); reporting it as an empty bucket\n" +
				"bucket kosli-cli-public was reported to environment snapshot-s3-env\n",
		},
		{
			name: "reports an empty bucket, with a warning, when --exclude-regex removes every file",
			cmd:  fmt.Sprintf(`snapshot s3 %s %s --bucket %s --exclude-regex '.*'`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden: "[warning] no object in bucket [kosli-cli-public] matches the include and exclude filters (or the bucket is empty); reporting it as an empty bucket\n" +
				"bucket kosli-cli-public was reported to environment snapshot-s3-env\n",
		},
		{
			name:   "can snapshot entire bucket except a subset of files/dirs using --exclude",
			cmd:    fmt.Sprintf(`snapshot s3 %s %s --bucket %s --exclude dummy`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden: "bucket kosli-cli-public was reported to environment snapshot-s3-env\n",
		},
		{
			name:   "download limits can be set, with a bare number read as megabytes",
			cmd:    fmt.Sprintf(`snapshot s3 %s %s --bucket %s --download-concurrency 2 --download-budget 64`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden: "bucket kosli-cli-public was reported to environment snapshot-s3-env\n",
		},
		{
			name:   "the download budget takes a unit suffix",
			cmd:    fmt.Sprintf(`snapshot s3 %s %s --bucket %s --download-budget 2GB`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden: "bucket kosli-cli-public was reported to environment snapshot-s3-env\n",
		},
		{
			wantError: true,
			name:      "snapshot s3 fails if --download-concurrency is below 1",
			cmd:       fmt.Sprintf(`snapshot s3 %s %s --bucket %s --download-concurrency 0`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden:    "Error: --download-concurrency must be at least 1, got 0\n",
		},
		{
			wantError: true,
			name:      "snapshot s3 fails if --download-budget is not a size",
			cmd:       fmt.Sprintf(`snapshot s3 %s %s --bucket %s --download-budget large`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden:    "Error: invalid --download-budget: \"large\" is not a size: expected a number with an optional K, M, G or T unit, e.g. 512M\n",
		},
		{
			wantError: true,
			name:      "snapshot s3 fails if --download-budget is zero",
			cmd:       fmt.Sprintf(`snapshot s3 %s %s --bucket %s --download-budget 0`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden:    "Error: invalid --download-budget: size \"0\" must be at least 1 byte\n",
		},
		{
			name:   "--fingerprint-source metadata fingerprints from the stored checksum",
			cmd:    fmt.Sprintf(`snapshot s3 %s %s --bucket %s --include README.md --fingerprint-source metadata`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden: "bucket kosli-cli-public was reported to environment snapshot-s3-env\n",
		},
		{
			name:   "--fingerprint-source content is the default behaviour",
			cmd:    fmt.Sprintf(`snapshot s3 %s %s --bucket %s --fingerprint-source content`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden: "bucket kosli-cli-public was reported to environment snapshot-s3-env\n",
		},
		{
			wantError: true,
			name:      "--fingerprint-source rejects an unknown value",
			cmd:       fmt.Sprintf(`snapshot s3 %s %s --bucket %s --fingerprint-source etag`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden:    "Error: etag is not a valid fingerprint source. Valid sources are: [content, metadata]\nUsage: kosli snapshot s3 ENVIRONMENT-NAME [flags]\n",
		},
		{
			wantError: true,
			name:      "--fingerprint-source metadata fails on an object with no stored checksum",
			cmd:       fmt.Sprintf(`snapshot s3 %s %s --bucket %s --include dummy --fingerprint-source metadata`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden:    "Error: object key [dummy/dummy_2/template.yml] has no SHA256 checksum, so its fingerprint cannot be read from S3 metadata. Upload it with one: aws s3api put-object --bucket kosli-cli-public --key dummy/dummy_2/template.yml --body <file> --checksum-algorithm SHA256; or fingerprint by downloading the objects instead\n",
		},
		{
			name: "--skip-unusable-checksums reports the objects that have a stored checksum",
			cmd:  fmt.Sprintf(`snapshot s3 %s %s --bucket %s --fingerprint-source metadata --skip-unusable-checksums`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden: "[warning] skipped 1 of the 2 objects whose checksum was read in bucket [kosli-cli-public]; they have no usable SHA256 checksum, so the fingerprint does not cover them:\n[dummy/dummy_2/template.yml]\n" +
				"bucket kosli-cli-public was reported to environment snapshot-s3-env\n",
		},
		{
			name: "--skip-unusable-checksums reports an empty bucket when no object has a stored checksum",
			cmd:  fmt.Sprintf(`snapshot s3 %s %s --bucket %s --include dummy --fingerprint-source metadata --skip-unusable-checksums`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden: "[warning] skipped 1 of the 1 objects whose checksum was read in bucket [kosli-cli-public]; they have no usable SHA256 checksum, so the fingerprint does not cover them:\n[dummy/dummy_2/template.yml]\n" +
				"[warning] no object in bucket [kosli-cli-public] is left to fingerprint; reporting it as an empty bucket\n" +
				"bucket kosli-cli-public was reported to environment snapshot-s3-env\n",
		},
		{
			wantError: true,
			name:      "--skip-unusable-checksums fails without --fingerprint-source metadata",
			cmd:       fmt.Sprintf(`snapshot s3 %s %s --bucket %s --skip-unusable-checksums`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden:    "Error: --skip-unusable-checksums can only be used with --fingerprint-source metadata\n",
		},
	}

	for _, t := range tests {
		runTestCmd(suite.T(), []cmdTestCase{t})
	}
}

// Also confirms the server accepts the empty-directory fingerprint and the
// zero timestamp an empty bucket is reported with.
func (suite *SnapshotS3TestSuite) TestSnapshotS3CmdOnAnEmptyBucket() {
	suite.useEmptyBucket()

	tests := []cmdTestCase{
		{
			name: "snapshot s3 reports an empty bucket",
			cmd:  fmt.Sprintf(`snapshot s3 %s %s --bucket %s`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden: "bucket [kosli-cli-public] holds no objects; reporting it as an empty bucket\n" +
				"bucket kosli-cli-public was reported to environment snapshot-s3-env\n",
		},
		{
			name: "snapshot s3 reports an empty bucket with --fingerprint-source metadata",
			cmd:  fmt.Sprintf(`snapshot s3 %s %s --bucket %s --fingerprint-source metadata`, suite.envName, suite.defaultKosliArguments, suite.bucketName),
			golden: "bucket [kosli-cli-public] holds no objects; reporting it as an empty bucket\n" +
				"bucket kosli-cli-public was reported to environment snapshot-s3-env\n",
		},
	}

	for _, t := range tests {
		runTestCmd(suite.T(), []cmdTestCase{t})
	}
}

// The server stores the bucket a generic report sends as one artifact named by the bucket.
func (suite *SnapshotS3TestSuite) TestSnapshotS3GenericCmd() {
	envName := "snapshot-s3-generic-only-env"
	CreateEnv(global.Org, envName, "S3", suite.T())

	tests := []cmdTestCase{
		{
			name:   "snapshot s3 --generic reports the bucket as one workload",
			cmd:    fmt.Sprintf(`snapshot s3 %s %s --bucket %s --generic`, envName, suite.defaultKosliArguments, suite.bucketName),
			golden: "[1] workloads were reported to environment " + envName + "\n",
		},
		{
			name: "the snapshot holds one artifact, named by the bucket",
			cmd:  fmt.Sprintf(`get snapshot %s --output json %s`, envName, suite.defaultKosliArguments),
			goldenJson: []jsonCheck{
				{"artifacts", "length:1"},
				{"artifacts.[0].name", suite.bucketName},
			},
		},
	}

	for _, t := range tests {
		runTestCmd(suite.T(), []cmdTestCase{t})
	}
}

// The generic report of the bucket a typed report has just recorded has the same
// fingerprint, so the server records no second snapshot. --generic never falls
// back, so its success shows that the server takes the generic route.
func (suite *SnapshotS3TestSuite) TestSnapshotS3CmdAfterTypedAddsNoSnapshot() {
	envName := "snapshot-s3-after-typed-env"
	CreateEnv(global.Org, envName, "S3", suite.T())
	suite.sendTypedBucketReport(envName)

	tests := []cmdTestCase{
		{
			name:   "snapshot s3 reports the same bucket",
			cmd:    fmt.Sprintf(`snapshot s3 %s %s --bucket %s`, envName, suite.defaultKosliArguments, suite.bucketName),
			golden: "bucket " + suite.bucketName + " was reported to environment " + envName + "\n",
		},
		{
			name:   "snapshot s3 --generic reports the same bucket",
			cmd:    fmt.Sprintf(`snapshot s3 %s %s --bucket %s --generic`, envName, suite.defaultKosliArguments, suite.bucketName),
			golden: "[1] workloads were reported to environment " + envName + "\n",
		},
		{
			wantError: true,
			name:      "the environment has only the typed report's snapshot",
			cmd:       fmt.Sprintf(`get snapshot %s#2 %s`, envName, suite.defaultKosliArguments),
			golden: "Error: Org: 'docs-cmd-test-user'. Snapshot '" + envName + "#2' resolves to '" +
				envName + "#2'. len(snapshots) == 1. Indexes are 1-based\n",
		},
	}

	for _, t := range tests {
		runTestCmd(suite.T(), []cmdTestCase{t})
	}
}

// The server stores an empty bucket a generic report sends as one artifact, named by the
// bucket, with the empty-directory fingerprint.
func (suite *SnapshotS3TestSuite) TestSnapshotS3GenericCmdOnAnEmptyBucket() {
	envName := "snapshot-s3-generic-empty-env"
	CreateEnv(global.Org, envName, "S3", suite.T())
	suite.useEmptyBucket()

	tests := []cmdTestCase{
		{
			name: "snapshot s3 --generic reports an empty bucket as one workload",
			cmd:  fmt.Sprintf(`snapshot s3 %s %s --bucket %s --generic`, envName, suite.defaultKosliArguments, suite.bucketName),
			golden: "bucket [kosli-cli-public] holds no objects; reporting it as an empty bucket\n" +
				"[1] workloads were reported to environment " + envName + "\n",
		},
		{
			name: "the snapshot holds the empty bucket's one artifact",
			cmd:  fmt.Sprintf(`get snapshot %s --output json %s`, envName, suite.defaultKosliArguments),
			goldenJson: []jsonCheck{
				{"artifacts", "length:1"},
				{"artifacts.[0].name", suite.bucketName},
				{"artifacts.[0].fingerprint", emptyDirectorySha},
			},
		},
	}

	for _, t := range tests {
		runTestCmd(suite.T(), []cmdTestCase{t})
	}
}

// The generic report of an empty bucket a typed report has just recorded has the same
// fingerprint, so the server records no second snapshot.
func (suite *SnapshotS3TestSuite) TestSnapshotS3CmdOnAnEmptyBucketAfterTypedAddsNoSnapshot() {
	envName := "snapshot-s3-empty-after-typed-env"
	CreateEnv(global.Org, envName, "S3", suite.T())
	suite.useEmptyBucket()
	suite.sendTypedBucketReport(envName)
	emptyLine := "bucket [kosli-cli-public] holds no objects; reporting it as an empty bucket\n"

	tests := []cmdTestCase{
		{
			name:   "snapshot s3 reports the same empty bucket",
			cmd:    fmt.Sprintf(`snapshot s3 %s %s --bucket %s`, envName, suite.defaultKosliArguments, suite.bucketName),
			golden: emptyLine + "bucket " + suite.bucketName + " was reported to environment " + envName + "\n",
		},
		{
			name:   "snapshot s3 --generic reports the same empty bucket",
			cmd:    fmt.Sprintf(`snapshot s3 %s %s --bucket %s --generic`, envName, suite.defaultKosliArguments, suite.bucketName),
			golden: emptyLine + "[1] workloads were reported to environment " + envName + "\n",
		},
		{
			wantError: true,
			name:      "the environment has only the typed report's snapshot",
			cmd:       fmt.Sprintf(`get snapshot %s#2 %s`, envName, suite.defaultKosliArguments),
			golden: "Error: Org: 'docs-cmd-test-user'. Snapshot '" + envName + "#2' resolves to '" +
				envName + "#2'. len(snapshots) == 1. Indexes are 1-based\n",
		},
	}

	for _, t := range tests {
		runTestCmd(suite.T(), []cmdTestCase{t})
	}
}

// sendTypedBucketReport reports the suite's bucket to envName by the typed
// route alone.
func (suite *SnapshotS3TestSuite) sendTypedBucketReport(envName string) {
	s3Data, err := new(aws.AWSStaticCreds).GetS3Data(context.Background(), suite.bucketName, nil, nil, nil, nil,
		aws.DefaultDownloadLimits, log.NewLogger(io.Discard, io.Discard, false))
	suite.Require().NoError(err)
	sendTypedReport(suite.T(), envName, "S3", &aws.S3EnvRequest{Artifacts: s3Data})
}

// useEmptyBucket makes the fake S3 bucket hold only a folder marker, which lists as no objects.
func (suite *SnapshotS3TestSuite) useEmptyBucket() {
	bucketName := suite.bucketName
	aws.NewS3ClientFunc = func(_ context.Context, _ *aws.AWSStaticCreds) (aws.S3API, error) {
		return &aws.FakeS3Client{Bucket: bucketName, Objects: map[string][]byte{"dummy/": nil}}, nil
	}
}

// The fingerprint of a bucket with no objects: the sha256 of an empty directory.
const emptyDirectorySha = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// In order for 'go test' to run this suite, we need to create
// a normal test function and pass our suite to suite.Run
func TestSnapshotS3TestSuite(t *testing.T) {
	suite.Run(t, new(SnapshotS3TestSuite))
}
