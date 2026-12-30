package main

import (
	"context"
	"fmt"
	"io"

	"github.com/kosli-dev/cli/internal/aws"
	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/spf13/cobra"
)

const snapshotS3ShortDesc = `Report a snapshot of the content of an AWS S3 bucket to Kosli.`

const snapshotS3LongDesc = snapshotS3ShortDesc + awsAuthDesc + `
You can report the entire bucket content, or filter some of the content using ^--include^ / ^--exclude^ (literal prefix match) or ^--include-regex^ / ^--exclude-regex^ (Go regular expressions matched against the full object key).
In all cases, the content is reported as one artifact, named after the bucket. To report separate files/dirs within the same bucket as separate artifacts, run the command once per subset (e.g. with ^--include^), each against a different environment, since a snapshot replaces the environment's previous one.
The fingerprint is the one ^kosli fingerprint^ gives for a local copy of the reported content: ^--artifact-type file^ when a single object is reported, ^--artifact-type dir^ otherwise.
A bucket with nothing to report is not an error. Whether it holds no objects or the filters leave none, it is still reported as one artifact named after the bucket, with the fingerprint of an empty directory (^e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855^) and a timestamp of 0. When filters are what left nothing, a warning is logged, since a mistyped filter has the same effect.
Object keys are never used as local file names: by default each object is downloaded to a temporary file, hashed and removed, and the fingerprint is computed from the keys and the content digests, so any key S3 accepts can be fingerprinted on any operating system.
Keys that cannot form a directory tree are rejected and fail the snapshot, naming every key involved: a key containing a ^..^ segment, two keys that resolve to the same path (such as ^a//b^ and ^a/b^), or an object whose key is also a prefix of other objects (such as ^a^ beside ^a/b^). A legitimate key of that shape can be left out with ^--exclude-regex^ (anchor and escape it, since the pattern is a regular expression matched against the whole key); when ^--include^ or ^--include-regex^ is set, exclude filters are ignored, so narrow the include filter instead.

By default each object's SHA256 comes from downloading the object and hashing it. ^--fingerprint-source metadata^ reads the SHA256 checksum S3 stores for the object instead, which skips the download, the temporary disk and the hashing. Everything else, like the keys, the ^.kosli_ignore^ rules, the way digests combine into the fingerprint, is the same in both modes, so the fingerprint is identical and a snapshot matches the artifact you attested either way. Two conditions apply:
- Every contributing object must carry a full-object SHA256 checksum. S3 only stores one when the upload asked for it, for example ^aws s3api put-object --checksum-algorithm SHA256^. Objects without one fail the snapshot, all named in one run.
- A multipart upload gets a composite SHA256, which hashes the checksums of the parts rather than the object content, so it cannot serve as the object's fingerprint. Such an object can be collapsed into a single part in place with ^aws s3api copy-object --checksum-algorithm SHA256 --copy-source yourBucket/yourKey --bucket yourBucket --key yourKey^.
^--skip-unusable-checksums^ relaxes both conditions: an object whose SHA256 checksum is missing, composite or undecodable is left out with a warning that names it, and the snapshot is reported from the remaining objects, as if the bucket did not hold the skipped ones. Such a snapshot has a different fingerprint from an artifact attested from the full bucket content, so it does not match that artifact in Kosli until every object carries a usable checksum. When no object is left, the bucket is reported as an empty bucket.
A root ^.kosli_ignore^ is still downloaded in this mode, because its rules decide which objects contribute; the objects it excludes are never fetched and need no checksum. Reading a checksum does not need fewer permissions than downloading: AWS requires ^s3:GetObject^ for both, and an SSE-KMS encrypted object additionally needs ^kms:GenerateDataKey^ and ^kms:Decrypt^ either way.

` + kosliIgnoreDescNoExclude

const snapshotS3Example = `
# report the contents of an entire AWS S3 bucket (AWS auth provided in env variables):
export AWS_REGION=yourAWSRegion
export AWS_ACCESS_KEY_ID=yourAWSAccessKeyID
export AWS_SECRET_ACCESS_KEY=yourAWSSecretAccessKey

kosli snapshot s3 yourEnvironmentName \
	--bucket yourBucketName \
	--api-token yourAPIToken \
	--org yourOrgName

# report the contents of an entire AWS S3 bucket (AWS auth provided in flags):
kosli snapshot s3 yourEnvironmentName \
	--bucket yourBucketName \
	--aws-key-id yourAWSAccessKeyID \
	--aws-secret-key yourAWSSecretAccessKey \
	--aws-region yourAWSRegion \
	--api-token yourAPIToken \
	--org yourOrgName	

# report a subset of contents of an AWS S3 bucket (AWS auth provided in env variables):
export AWS_REGION=yourAWSRegion
export AWS_ACCESS_KEY_ID=yourAWSAccessKeyID
export AWS_SECRET_ACCESS_KEY=yourAWSSecretAccessKey

kosli snapshot s3 yourEnvironmentName \
	--bucket yourBucketName \
	--include file.txt,path/within/bucket \
	--api-token yourAPIToken \
	--org yourOrgName

# report contents of an entire AWS S3 bucket, except for some paths (AWS auth provided in env variables):
export AWS_REGION=yourAWSRegion
export AWS_ACCESS_KEY_ID=yourAWSAccessKeyID
export AWS_SECRET_ACCESS_KEY=yourAWSSecretAccessKey

kosli snapshot s3 yourEnvironmentName \
	--bucket yourBucketName \
	--exclude file.txt,path/within/bucket \
	--api-token yourAPIToken \
	--org yourOrgName

# report contents of an AWS S3 bucket, excluding all PNG files via a regex:
kosli snapshot s3 yourEnvironmentName \
	--bucket yourBucketName \
	--exclude-regex '.*\.png$' \
	--api-token yourAPIToken \
	--org yourOrgName

# report contents of an AWS S3 bucket without downloading the objects,
# using the SHA256 checksums S3 stores for them:
kosli snapshot s3 yourEnvironmentName \
	--bucket yourBucketName \
	--fingerprint-source metadata \
	--api-token yourAPIToken \
	--org yourOrgName

# report contents of an AWS S3 bucket from the stored SHA256 checksums,
# leaving out the objects that have no usable one:
kosli snapshot s3 yourEnvironmentName \
	--bucket yourBucketName \
	--fingerprint-source metadata \
	--skip-unusable-checksums \
	--api-token yourAPIToken \
	--org yourOrgName
`

const (
	fingerprintSourceContent  = "content"
	fingerprintSourceMetadata = "metadata"
)

type snapshotS3Options struct {
	bucket              string
	includePaths        []string
	includeRegex        []string
	excludePaths        []string
	excludeRegex        []string
	fingerprintSource   string
	skipUnusable        bool
	downloadConcurrency int
	downloadBudget      string
	downloadLimits      aws.DownloadLimits
	awsStaticCreds      *aws.AWSStaticCreds
	generic             bool
}

func newSnapshotS3Cmd(out io.Writer) *cobra.Command {
	o := new(snapshotS3Options)
	o.awsStaticCreds = new(aws.AWSStaticCreds)
	cmd := &cobra.Command{
		Use:     "s3 ENVIRONMENT-NAME",
		Aliases: []string{"S3"},
		Short:   snapshotS3ShortDesc,
		Long:    snapshotS3LongDesc,
		Example: snapshotS3Example,
		Args:    cobra.ExactArgs(1),
		PreRunE: func(cmd *cobra.Command, args []string) error {
			err := RequireGlobalFlags(global, []string{"Org", "ApiToken"})
			if err != nil {
				return errorBeforePrintingUsageUnlessLogin(cmd, err)
			}

			// Include flags and exclude flags are mutually exclusive
			// in every combination — choose one direction at a time.
			for _, pair := range [][]string{
				{"include", "exclude"},
				{"include", "exclude-regex"},
				{"include-regex", "exclude"},
				{"include-regex", "exclude-regex"},
			} {
				if err = MuXRequiredFlags(cmd, pair, false); err != nil {
					return err
				}
			}

			if o.fingerprintSource != fingerprintSourceContent && o.fingerprintSource != fingerprintSourceMetadata {
				return ErrorBeforePrintingUsage(cmd, fmt.Sprintf(
					"%s is not a valid fingerprint source. Valid sources are: [%s]",
					o.fingerprintSource, validS3FingerprintSources))
			}
			if err := o.validateSkipUnusable(); err != nil {
				return err
			}

			// Changed covers env vars and config too: bindFlags applies them with Flags().Set.
			return o.resolveDownloadLimits(cmd.Flags().Changed("download-concurrency"))
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return o.run(cmd.Context(), args)
		},
	}

	cmd.Flags().StringVar(&o.bucket, "bucket", "", bucketNameFlag)
	cmd.Flags().StringSliceVarP(&o.includePaths, "include", "i", []string{}, bucketPathsFlag)
	cmd.Flags().StringSliceVar(&o.includeRegex, "include-regex", []string{}, bucketPathsRegexFlag)
	cmd.Flags().StringSliceVarP(&o.excludePaths, "exclude", "x", []string{}, excludeBucketPathsFlag)
	cmd.Flags().StringSliceVar(&o.excludeRegex, "exclude-regex", []string{}, excludeBucketPathsRegexFlag)
	cmd.Flags().StringVar(&o.fingerprintSource, "fingerprint-source", fingerprintSourceContent, s3FingerprintSourceFlag)
	cmd.Flags().BoolVar(&o.skipUnusable, "skip-unusable-checksums", false, s3SkipUnusableChecksumsFlag)
	cmd.Flags().IntVar(&o.downloadConcurrency, "download-concurrency", aws.DefaultDownloadLimits.Concurrency, downloadConcurrencyFlag)
	cmd.Flags().StringVar(&o.downloadBudget, "download-budget", defaultDownloadBudget, downloadBudgetFlag)
	addAWSAuthFlags(cmd, o.awsStaticCreds)
	addDryRunFlag(cmd)
	addGenericFlag(cmd, &o.generic)

	err := RequireFlags(cmd, []string{"bucket"})
	if err != nil {
		logger.Error("failed to configure required flags: %v", err)
	}

	return cmd
}

func (o *snapshotS3Options) run(ctx context.Context, args []string) error {
	if o.generic {
		return o.runGeneric(ctx, args)
	}
	envName := args[0]
	return newSnapshotReporter().reportGenericOrTyped(ctx, envName, "S3", func() (snapshotReports, error) {
		s3Data, err := o.harvest(ctx)
		if err != nil {
			return snapshotReports{}, err
		}
		return snapshotReports{
			generic:  envreport.FullReport(aws.S3Workloads(s3Data)),
			typed:    &aws.S3EnvRequest{Artifacts: s3Data},
			reported: fmt.Sprintf("bucket %s was reported to environment %s", o.bucket, envName),
		}, nil
	})
}

func (o *snapshotS3Options) harvest(ctx context.Context) ([]*aws.S3Data, error) {
	if o.fingerprintSource == fingerprintSourceMetadata {
		return o.awsStaticCreds.GetS3DataFromMetadata(ctx, o.bucket, o.includePaths, o.includeRegex, o.excludePaths, o.excludeRegex,
			o.downloadLimits, o.skipUnusable, logger)
	}
	return o.awsStaticCreds.GetS3Data(ctx, o.bucket, o.includePaths, o.includeRegex, o.excludePaths, o.excludeRegex, o.downloadLimits, logger)
}

func (o *snapshotS3Options) validateSkipUnusable() error {
	if o.skipUnusable && o.fingerprintSource != fingerprintSourceMetadata {
		return fmt.Errorf("--skip-unusable-checksums can only be used with --fingerprint-source %s", fingerprintSourceMetadata)
	}
	return nil
}

// defaultDownloadBudget is aws.DefaultDownloadLimits.BytesInFlight as the flag
// spells it; a test keeps the two equal.
const defaultDownloadBudget = "512M"

func (o *snapshotS3Options) resolveDownloadLimits(concurrencySet bool) error {
	if o.downloadConcurrency < 1 {
		return fmt.Errorf("--download-concurrency must be at least 1, got %d", o.downloadConcurrency)
	}
	budget, err := parseByteSize(o.downloadBudget)
	if err != nil {
		return fmt.Errorf("invalid --download-budget: %w", err)
	}
	concurrency := o.downloadConcurrency
	if o.fingerprintSource == fingerprintSourceMetadata && !concurrencySet {
		concurrency = aws.DefaultMetadataConcurrency
	}
	o.downloadLimits = aws.DownloadLimits{Concurrency: concurrency, BytesInFlight: budget}
	return nil
}
