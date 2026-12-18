package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sync"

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

// watchPaths watches every path the spec names until stop is closed, and calls
// report on each change. A path whose watcher fails is logged and no longer
// watched; the others go on.
func watchPaths(ps *server.PathsSpec, stop <-chan struct{}, report func() error) {
	var wg sync.WaitGroup
	for _, artifactSpec := range ps.Artifacts {
		path := artifactSpec.Path
		wg.Go(func() {
			if err := watchPath(path, stop, report); err != nil {
				logger.Error("error watching path %s: %v", path, err)
			}
		})
	}
	wg.Wait()
}

// watchPath calls report on each change under path, until stop is closed or
// report fails.
func watchPath(path string, stop <-chan struct{}, report func() error) error {
	events := make(chan notify.EventInfo, 1)
	if err := watchRecursive(path, events); err != nil {
		return fmt.Errorf("error setting up watcher: %v", err)
	}
	defer notify.Stop(events)

	logger.Info("watching for file changes in [%s]. Press Ctrl+C to exit...", path)

	for {
		select {
		case event := <-events:
			logger.Info("event detected: %s on %s", event.Event().String(), event.Path())

			if err := report(); err != nil {
				return err
			}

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
