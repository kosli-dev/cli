package main

import (
	"context"
	"errors"
	"testing"

	"github.com/kosli-dev/cli/internal/filters"
	"github.com/stretchr/testify/require"
)

// The Cloud Run client resolves images with requests of its own, so it has to
// be built with the command's context for those to be cancellable.
func TestSnapshotCloudRunBuildsItsClientWithTheCommandContext(t *testing.T) {
	saved := newCloudRunClient
	defer func() { newCloudRunClient = saved }()
	type key struct{}
	var got context.Context
	newCloudRunClient = func(ctx context.Context, _ bool) (cloudRunLister, error) {
		got = ctx
		return nil, errors.New("stop here")
	}
	ctx := context.WithValue(context.Background(), key{}, "the command's context")

	_, _, err := (&snapshotCloudRunOptions{resourceFilter: new(filters.ResourceFilterOptions)}).selected(ctx)

	require.EqualError(t, err, "stop here")
	require.Equal(t, "the command's context", got.Value(key{}))
}
