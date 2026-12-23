package main

import (
	"bytes"
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kosli-dev/cli/internal/server"
	"github.com/rjeczalik/notify"
	"github.com/stretchr/testify/require"
)

func TestWatchPathsStoppedDuringItsFirstReportReturnsNoError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	reports := 0
	report := func(*server.PathsSpec) error {
		reports++
		cancel()
		return ctx.Err()
	}

	err := watchPaths(ctx, watchedPaths{spec: pathsSpecOf(t.TempDir())}, nil, report, defaultWatchTiming(reloadDebounce))

	require.NoError(t, err)
	require.Equal(t, 1, reports)
}

func TestPathsWatchStoppedDuringAReportDoesNotCallItAFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var warnings bytes.Buffer
		errOut := logger.ErrOut
		logger.SetErrOut(&warnings)
		t.Cleanup(func() { logger.SetErrOut(errOut) })

		artifacts, err := watchedArtifacts([]server.ArtifactPathSpec{{Path: t.TempDir()}})
		require.NoError(t, err)
		watch := &pathsWatch{artifacts: artifacts, events: make(chan notify.EventInfo, 1)}
		ctx, cancel := context.WithCancel(context.Background())
		reports := 0
		report := func() error {
			reports++
			cancel()
			return ctx.Err()
		}
		done := make(chan error, 1)
		go func() { done <- watch.run(ctx, report, defaultWatchTiming(defaultWatchDebounce)) }()

		watch.events <- writeEvent{path: artifacts[0].root}
		time.Sleep(time.Hour)

		require.NoError(t, <-done)
		require.Equal(t, 1, reports)
		require.NotContains(t, warnings.String(), "failed to report")
	})
}
