package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"time"

	"github.com/kosli-dev/cli/internal/server"
	"github.com/rjeczalik/notify"
)

// interrupted is a channel closed on the first Ctrl+C. Closing, not sending, is
// what reaches every path's watcher.
func interrupted() <-chan struct{} {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt)
	stop := make(chan struct{})
	go func() {
		<-signals
		close(stop)
	}()
	return stop
}

// watchRetry is how long a watcher waits before it sends a failed report again.
type watchRetry struct {
	first time.Duration
	max   time.Duration
}

var defaultWatchRetry = watchRetry{first: 5 * time.Second, max: 5 * time.Minute}

// wait is the wait after the given number of failures in a row: first, then
// double for each further failure, up to max.
func (r watchRetry) wait(failures int) time.Duration {
	wait := r.first
	for i := 1; i < failures && wait < r.max; i++ {
		wait *= 2
	}
	return min(wait, r.max)
}

// watchPaths watches every path the spec names until stop is closed, and calls
// report on each change. A path that cannot be watched ends the command with an
// error.
func watchPaths(ps *server.PathsSpec, stop <-chan struct{}, report func() error, retry watchRetry) {
	var wg sync.WaitGroup
	for _, artifactSpec := range ps.Artifacts {
		path := artifactSpec.Path
		wg.Go(func() {
			if err := watchPath(path, stop, report, retry); err != nil {
				logger.Error("error watching path %s: %v", path, err)
			}
		})
	}
	wg.Wait()
}

// watchPath calls report on each change under path, until stop is closed. A
// report that fails is called again on the next change or after retry's wait,
// whichever comes first.
func watchPath(path string, stop <-chan struct{}, report func() error, retry watchRetry) error {
	events := make(chan notify.EventInfo, 1)
	if err := watchRecursive(path, events); err != nil {
		return fmt.Errorf("error setting up watcher: %v", err)
	}
	defer notify.Stop(events)

	logger.Info("watching for file changes in [%s]. Press Ctrl+C to exit...", path)

	// retryDue is nil, and so never ready, unless the last report failed.
	var retryDue <-chan time.Time
	failures := 0
	tryReport := func() {
		if err := report(); err != nil {
			failures++
			wait := retry.wait(failures)
			retryDue = time.After(wait)
			// Not logger.Error, which exits.
			logger.Warn("failed to report: %v. Trying again in %s or on the next change in [%s]", err, wait, path)
			return
		}
		failures = 0
		retryDue = nil
	}

	for {
		select {
		case event := <-events:
			logger.Info("event detected: %s on %s", event.Event().String(), event.Path())

			tryReport()

			// github.com/rjeczalik/notify does not automatically watch new subdirs
			if event.Event() == notify.Create {
				info, err := os.Stat(event.Path())
				if err == nil && info.IsDir() {
					logger.Debug("new directory detected: %s. Adding to watcher.", event.Path())
					err = notify.Watch(event.Path()+"/...", events, notify.All)
					if err != nil {
						return err
					}
				}
			}
		case <-retryDue:
			logger.Info("trying the failed report again for [%s]", path)
			tryReport()
		case <-stop:
			logger.Info("\nstopping file watcher for [%s] ...", path)
			return nil
		}
	}
}

// watchRecursive sends the events under root, and under each directory in it, to events.
func watchRecursive(root string, events chan notify.EventInfo) error {
	return filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if err := notify.Watch(path+"/...", events, notify.All); err != nil {
				return fmt.Errorf("failed to watch %s: %v", path, err)
			}
			logger.Debug("watching: %s", path)
		}
		return nil
	})
}
