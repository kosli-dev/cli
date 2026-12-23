package main

import (
	"context"
	"io"
	"testing"

	"github.com/kosli-dev/cli/internal/gke"
	"github.com/stretchr/testify/require"
)

// executeSnapshotWith runs a kosli snapshot command line, as a dry run, with ctx.
func executeSnapshotWith(t *testing.T, ctx context.Context, args ...string) error {
	t.Helper()
	args = append(args, "--dry-run", "--host", "http://localhost:1", "--org", "acme", "--api-token", "secret")
	cmd, err := newRootCmd(io.Discard, io.Discard, args)
	require.NoError(t, err)
	cmd.SetArgs(args)
	return cmd.ExecuteContext(ctx)
}

type listingContextKey struct{}

// contextRecordingGKE records the context its pods were listed with.
type contextRecordingGKE struct{ listedWith *context.Context }

func (c contextRecordingGKE) ListPods(ctx context.Context, _ string) ([]gke.Pod, error) {
	*c.listedWith = ctx
	return nil, nil
}

func TestSnapshotGKEListsPodsWithTheCommandsContext(t *testing.T) {
	for name, args := range map[string][]string{
		"typed":   {"snapshot", "gke", "prod", "--project", "acme-prod"},
		"generic": {"snapshot", "gke", "prod", "--project", "acme-prod", "--generic"},
	} {
		t.Run(name, func(t *testing.T) {
			var connectedWith, listedWith context.Context
			original := newGKEClient
			t.Cleanup(func() { newGKEClient = original })
			newGKEClient = func(ctx context.Context) (gkePodLister, error) {
				connectedWith = ctx
				return contextRecordingGKE{listedWith: &listedWith}, nil
			}
			ctx := context.WithValue(context.Background(), listingContextKey{}, "the command's")

			require.NoError(t, executeSnapshotWith(t, ctx, args...))

			require.NotNil(t, connectedWith)
			require.Equal(t, "the command's", connectedWith.Value(listingContextKey{}))
			require.NotNil(t, listedWith)
			require.Equal(t, "the command's", listedWith.Value(listingContextKey{}))
		})
	}
}

// The Docker client refuses a cancelled context before it reaches the daemon,
// so this needs none running.
func TestSnapshotDockerCancelledFailsListingItsContainers(t *testing.T) {
	for name, args := range map[string][]string{
		"typed":   {"snapshot", "docker", "prod"},
		"generic": {"snapshot", "docker", "prod", "--generic"},
	} {
		t.Run(name, func(t *testing.T) {
			cancelled, cancel := context.WithCancel(context.Background())
			cancel()

			err := executeSnapshotWith(t, cancelled, args...)

			require.ErrorIs(t, err, context.Canceled)
		})
	}
}
