package aws

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3Types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/kosli-dev/cli/internal/logger"
)

// GetS3DataFromMetadata returns what GetS3Data returns, but takes each
// object's SHA256 from the checksum S3 stores for it instead of downloading
// the object. Every contributing object needs a full-object SHA256 checksum.
// Reading one needs s3:GetObject, the same permission as a download.
//
// With skipUnusableChecksums, an object without such a checksum is left out
// with a warning instead of failing the snapshot, and the bucket is reported
// as empty when that leaves no object.
func (staticCreds *AWSStaticCreds) GetS3DataFromMetadata(ctx context.Context, bucket string, includePaths, includeRegex, excludePaths, excludeRegex []string, limits DownloadLimits, skipUnusableChecksums bool, logger *logger.Logger) ([]*S3Data, error) {
	client, err := NewS3ClientFunc(ctx, staticCreds)
	if err != nil {
		return []*S3Data{}, err
	}
	return getS3DataFromMetadataClient(ctx, client, bucket, includePaths, includeRegex, excludePaths, excludeRegex, limits, skipUnusableChecksums, logger)
}

// getS3DataFromMetadataClient harvests bucket content using the provided client,
// reading digests from stored checksums.
func getS3DataFromMetadataClient(ctx context.Context, client S3API, bucket string, includePaths, includeRegex, excludePaths, excludeRegex []string, limits DownloadLimits, skipUnusableChecksums bool, logger *logger.Logger) ([]*S3Data, error) {
	source := metadataDigests(client, bucket, logger)
	source.skipUnusable = skipUnusableChecksums
	return getS3DataWithSource(ctx, client, source, bucket, includePaths, includeRegex, excludePaths, excludeRegex, limits, logger)
}

// metadataDigests is the source that reads each object's stored SHA256 with a
// HeadObject.
func metadataDigests(client S3HeadAPI, bucket string, logger *logger.Logger) s3DigestSource {
	return s3DigestSource{
		sha256: func(ctx context.Context, _ string, object s3Object) (string, error) {
			out, err := client.HeadObject(ctx, &s3.HeadObjectInput{
				Bucket:       aws.String(bucket),
				Key:          aws.String(object.key),
				ChecksumMode: s3Types.ChecksumModeEnabled,
			})
			if err != nil {
				return "", fmt.Errorf("failed to read the checksum of object key [%s]: %w. This needs the "+
					"s3:GetObject permission, the same one downloading the object needs; an SSE-KMS object "+
					"also needs kms:GenerateDataKey and kms:Decrypt", object.key, err)
			}
			sha256, err := objectChecksumSha256(bucket, object.key, out)
			if err != nil {
				return "", err
			}
			logger.Debug("object key [%s] -- stored checksum digest: %s", object.key, sha256)
			return sha256, nil
		},
	}
}

// unusableChecksumError is a problem with one object's checksum rather than
// the connection, so the fan-out reports every such object in one run instead
// of stopping at the first.
type unusableChecksumError struct {
	msg string
}

func (e unusableChecksumError) Error() string { return e.msg }

// objectChecksumSha256 converts one HeadObject result into the hex SHA256 of
// the object's content, or explains why it cannot.
func objectChecksumSha256(bucket, key string, out *s3.HeadObjectOutput) (string, error) {
	if out.ChecksumSHA256 == nil || *out.ChecksumSHA256 == "" {
		return "", unusableChecksumError{fmt.Sprintf("object key [%s] has no SHA256 checksum, so its fingerprint "+
			"cannot be read from S3 metadata. Upload it with one: aws s3api put-object --bucket %s --key %s "+
			"--body <file> --checksum-algorithm SHA256; or fingerprint by downloading the objects instead",
			key, bucket, key)}
	}

	// A composite checksum hashes the part checksums, not the object. S3 may mark
	// it with the COMPOSITE type, the "-N" suffix or both, so either is enough.
	checksum := *out.ChecksumSHA256
	if out.ChecksumType == s3Types.ChecksumTypeComposite || hasPartCountSuffix(checksum) {
		return "", unusableChecksumError{fmt.Sprintf("object key [%s] has a multipart (composite) SHA256 checksum "+
			"[%s], which hashes the part checksums rather than the object content. Collapse it into a single "+
			"part in place: aws s3api copy-object --checksum-algorithm SHA256 --copy-source %s/%s --bucket %s "+
			"--key %s; or fingerprint by downloading the objects instead",
			key, checksum, bucket, key, bucket, key)}
	}

	sha256, err := decodeBase64Sha256(checksum)
	if err != nil {
		return "", unusableChecksumError{fmt.Sprintf("object key [%s] has an SHA256 checksum that cannot be decoded [%s]: %v",
			key, checksum, err)}
	}
	return sha256, nil
}

// hasPartCountSuffix reports whether checksum ends in a composite's "-N" part
// count. Any other "-" is left to fail decoding, rather than be reported as a
// composite that copy-object would not fix.
func hasPartCountSuffix(checksum string) bool {
	dash := strings.LastIndex(checksum, "-")
	if dash <= 0 || dash == len(checksum)-1 {
		return false
	}
	for _, r := range checksum[dash+1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// combineUnusableChecksumErrors joins the per-object errors into one, listing
// at most maxReportedS3KeyProblems of them.
func combineUnusableChecksumErrors(errs []error) error {
	// The workers finish in any order; sorting keeps the message stable.
	messages := make([]string, 0, len(errs))
	for _, err := range errs {
		messages = append(messages, err.Error())
	}
	sort.Strings(messages)

	if len(messages) == 1 {
		return errors.New(messages[0])
	}
	shown, suffix := messages, ""
	if len(shown) > maxReportedS3KeyProblems {
		shown = shown[:maxReportedS3KeyProblems]
		suffix = fmt.Sprintf("\n(and %d more)", len(messages)-maxReportedS3KeyProblems)
	}
	return fmt.Errorf("%d objects cannot be fingerprinted from S3 metadata:\n%s%s",
		len(messages), strings.Join(shown, "\n"), suffix)
}

// skippedS3ObjectsWarning names the objects a fingerprint left out, listing at
// most maxReportedS3KeyProblems of them.
func skippedS3ObjectsWarning(bucket string, fingerprint s3Fingerprint) string {
	shown, suffix := fingerprint.skipped, ""
	if len(shown) > maxReportedS3KeyProblems {
		shown = shown[:maxReportedS3KeyProblems]
		suffix = fmt.Sprintf("\n(and %d more)", len(fingerprint.skipped)-maxReportedS3KeyProblems)
	}
	return fmt.Sprintf("skipped %d of the %d objects whose checksum was read in bucket [%s]; they have no usable SHA256 "+
		"checksum, so the fingerprint does not cover them:\n[%s]%s",
		len(fingerprint.skipped), fingerprint.read, bucket, strings.Join(shown, "]\n["), suffix)
}
