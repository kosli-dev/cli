package main

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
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

// A retry falls due while the report after a change is on its way. When the
// stop cuts that report short, the retry and the stop are both waiting.
func TestPathsWatchStoppedWithARetryDueDoesNotRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		artifacts, err := watchedArtifacts([]server.ArtifactPathSpec{{Path: t.TempDir()}})
		require.NoError(t, err)
		watch := &pathsWatch{artifacts: artifacts, events: make(chan notify.EventInfo, 1)}
		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		var reports atomic.Int32
		report := func() error {
			if reports.Add(1) == 1 {
				return errors.New("network unreachable")
			}
			<-ctx.Done()
			return ctx.Err()
		}
		done := make(chan error, 1)
		go func() { done <- watch.run(ctx, report, defaultWatchTiming(defaultWatchDebounce)) }()

		watch.events <- writeEvent{path: artifacts[0].root}
		time.Sleep(defaultWatchDebounce)
		synctest.Wait()
		require.EqualValues(t, 1, reports.Load())
		watch.events <- writeEvent{path: artifacts[0].root}
		time.Sleep(time.Hour)
		require.EqualValues(t, 2, reports.Load())
		stop()

		require.NoError(t, <-done)
		require.EqualValues(t, 2, reports.Load())
	})
}
