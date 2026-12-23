package main

import (
	"context"
	"io"
	"testing"

	"github.com/kosli-dev/cli/internal/aws"
	"github.com/stretchr/testify/require"
)

type commandContextKey struct{}

// runWithMarkedContext runs a kosli command line with a context that carries a
// marker, so a test can tell whether the context AWS was called with is the
// command's.
func runWithMarkedContext(t *testing.T, ctx context.Context, args ...string) error {
	t.Helper()
	args = append(args, "--dry-run", "--host", "http://localhost:1", "--org", "acme", "--api-token", "secret",
		"--aws-key-id", "key", "--aws-secret-key", "secret", "--aws-region", "eu-west-1")
	cmd, err := newRootCmd(io.Discard, io.Discard, args)
	require.NoError(t, err)
	cmd.SetArgs(args)
	return cmd.ExecuteContext(context.WithValue(ctx, commandContextKey{}, "the command's"))
}

func TestSnapshotLambdaAndS3CallAWSWithTheCommandsContext(t *testing.T) {
	for name, args := range map[string][]string{
		"lambda":                  {"snapshot", "lambda", "prod"},
		"lambda generic":          {"snapshot", "lambda", "prod", "--generic"},
		"s3":                      {"snapshot", "s3", "prod", "--bucket", "releases"},
		"s3 generic":              {"snapshot", "s3", "prod", "--bucket", "releases", "--generic"},
		"s3 from object metadata": {"snapshot", "s3", "prod", "--bucket", "releases", "--fingerprint-source", "metadata"},
	} {
		t.Run(name, func(t *testing.T) {
			var calledWith context.Context
			aws.NewLambdaClientFunc = func(ctx context.Context, _ *aws.AWSStaticCreds) (aws.LambdaAPI, error) {
				calledWith = ctx
				return &aws.FakeLambdaClient{}, nil
			}
			aws.NewS3ClientFunc = func(ctx context.Context, _ *aws.AWSStaticCreds) (aws.S3API, error) {
				calledWith = ctx
				return &aws.FakeS3Client{Bucket: "releases"}, nil
			}
			t.Cleanup(aws.ResetLambdaClientFactory)
			t.Cleanup(aws.ResetS3ClientFactory)

			require.NoError(t, runWithMarkedContext(t, context.Background(), args...))

			require.NotNil(t, calledWith)
			require.Equal(t, "the command's", calledWith.Value(commandContextKey{}))
		})
	}
}

// snapshot ecs has no fake client, so it is run with a context that is
// already cancelled, which the AWS client refuses before it sends anything.
func TestSnapshotECSCancelledFailsBeforeAnythingIsSent(t *testing.T) {
	for name, args := range map[string][]string{
		"typed":   {"snapshot", "ecs", "prod"},
		"generic": {"snapshot", "ecs", "prod", "--generic"},
	} {
		t.Run(name, func(t *testing.T) {
			cancelled, cancel := context.WithCancel(context.Background())
			cancel()

			err := runWithMarkedContext(t, cancelled, args...)

			require.ErrorContains(t, err, "context canceled")
		})
	}
}
