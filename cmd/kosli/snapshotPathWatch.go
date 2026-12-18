package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kosli-dev/cli/internal/server"
	"github.com/rjeczalik/notify"
)

const defaultWatchDebounce = 2 * time.Second

// interrupted is a channel closed on the first Ctrl+C.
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

// watchTiming is when a watch reports.
type watchTiming struct {
	// debounce is how long the watched paths must be unchanged before a change
	// is reported, so that a burst of changes is one report.
	debounce time.Duration
	retry    watchRetry
}

func defaultWatchTiming(debounce time.Duration) watchTiming {
	return watchTiming{debounce: debounce, retry: watchRetry{first: 5 * time.Second, max: 5 * time.Minute}}
}

func validateWatchDebounce(debounce time.Duration) error {
	if debounce < 0 {
		return fmt.Errorf("--watch-debounce must not be negative, got %s", debounce)
	}
	return nil
}

// watchRetry is how long a watch waits before it sends a failed report again.
type watchRetry struct {
	first time.Duration
	max   time.Duration
}

// wait is the wait after the given number of failures in a row: first, then
// double for each further failure, up to max.
func (r watchRetry) wait(failures int) time.Duration {
	wait := r.first
	for i := 1; i < failures && wait < r.max; i++ {
		wait *= 2
	}
	return min(wait, r.max)
}

// specPaths is the paths the spec names, each once.
func specPaths(ps *server.PathsSpec) []string {
	paths := make([]string, 0, len(ps.Artifacts))
	for _, artifactSpec := range ps.Artifacts {
		paths = append(paths, artifactSpec.Path)
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

// watchPaths calls report after each change under paths, until stop is closed.
func watchPaths(paths []string, stop <-chan struct{}, report func() error, timing watchTiming) error {
	watch, err := startPathsWatch(paths)
	if err != nil {
		return err
	}
	defer watch.close()
	return watch.run(stop, report, timing)
}

// pathsWatch is the changes under a set of paths, as one stream: a report
// covers every path, so which one changed does not matter.
type pathsWatch struct {
	paths  []string
	events chan notify.EventInfo
}

// startPathsWatch watches paths. Changes made after it returns are seen.
func startPathsWatch(paths []string) (*pathsWatch, error) {
	// notify drops an event when the channel is full. One buffered event is
	// enough to know that something changed while a report was being sent;
	// the rest of the buffer is for the directories created meanwhile, which
	// have to be seen to be watched.
	watch := &pathsWatch{paths: paths, events: make(chan notify.EventInfo, 1024)}
	for _, path := range paths {
		if err := watchRecursive(path, watch.events); err != nil {
			watch.close()
			return nil, fmt.Errorf("error setting up watcher for path %s: %v", path, err)
		}
	}
	return watch, nil
}

func (w *pathsWatch) close() {
	notify.Stop(w.events)
}

// run calls report once the paths have been unchanged for timing.debounce after
// a change, until stop is closed. A report that fails is called again after the
// next change or after timing.retry's wait, whichever comes first.
func (w *pathsWatch) run(stop <-chan struct{}, report func() error, timing watchTiming) error {
	watched := strings.Join(w.paths, ", ")
	logger.Info("watching for file changes in [%s]. Press Ctrl+C to exit...", watched)

	quiet := time.NewTimer(timing.debounce)
	quiet.Stop()
	defer quiet.Stop()

	// retryDue is nil, and so never ready, unless the last report failed.
	var retryDue <-chan time.Time
	failures := 0
	tryReport := func() {
		if err := report(); err != nil {
			failures++
			wait := timing.retry.wait(failures)
			retryDue = time.After(wait)
			// Not logger.Error, which exits.
			logger.Warn("failed to report: %v. Trying again in %s or after the next change", err, wait)
			return
		}
		failures = 0
		retryDue = nil
	}

	for {
		select {
		case event := <-w.events:
			logger.Debug("event detected: %s on %s", event.Event().String(), event.Path())

			// github.com/rjeczalik/notify does not automatically watch new subdirs
			if event.Event() == notify.Create {
				info, err := os.Stat(event.Path())
				if err == nil && info.IsDir() {
					logger.Debug("new directory detected: %s. Adding to watcher.", event.Path())
					err = notify.Watch(event.Path()+"/...", w.events, notify.All)
					if err != nil {
						return err
					}
				}
			}

			quiet.Reset(timing.debounce)
		case <-quiet.C:
			logger.Info("change detected in [%s], reporting", watched)
			tryReport()
		case <-retryDue:
			logger.Info("trying the failed report again")
			tryReport()
		case <-stop:
			logger.Info("\nstopping file watcher for [%s] ...", watched)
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
