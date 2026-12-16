package main

import (
	"fmt"
	"os"
	"os/signal"

	"github.com/kosli-dev/cli/internal/envreport"
	"github.com/kosli-dev/cli/internal/server"
	"github.com/rjeczalik/notify"
)

// runGeneric reports the named path as a version 1 report, and with --watch again
// on each change, until Ctrl+C.
func (o *snapshotPathOptions) runGeneric(args []string) error {
	return o.runGenericUntil(newSnapshotReporter(), args, interrupted)
}

// runGenericUntil is runGeneric through reporter; with --watch it watches until
// the channel stopWhen makes is closed. It is separate from runGeneric so a test
// can pass a reporter for a fake server and a stop channel it controls.
// stopWhen is called only when watching, as listening for Ctrl+C turns off its
// default exit.
func (o *snapshotPathOptions) runGenericUntil(reporter *snapshotReporter, args []string, stopWhen func() <-chan struct{}) error {
	envName := args[0]

	ps := &server.PathsSpec{
		Version: 1,
		Artifacts: map[string]server.ArtifactPathSpec{
			o.artifactName: {
				Path:    o.path,
				Exclude: o.exclude,
			},
		},
	}

	err := reportArtifactsGeneric(reporter, ps, envName)
	if err != nil {
		return err
	}

	if o.watch {
		return watchPathGeneric(reporter, ps, o.path, envName, stopWhen())
	}

	return nil
}

// reportArtifactsGeneric reports the spec's named paths as a version 1 report: one
// workload per path, from the same fingerprinting the typed report makes.
func reportArtifactsGeneric(reporter *snapshotReporter, ps *server.PathsSpec, envName string) error {
	return reporter.reportGeneric(envName, "server", func() (any, string, error) {
		artifacts, err := server.CreatePathsArtifactsData(ps, logger)
		if err != nil {
			return nil, "", err
		}
		hostname, err := os.Hostname()
		if err != nil {
			return nil, "", err
		}
		cwd, err := os.Getwd()
		if err != nil {
			return nil, "", err
		}
		workloads := server.PathsWorkloads(ps, artifacts, hostname, cwd)
		reported := fmt.Sprintf("[%d] workloads were reported to environment %s", len(workloads), envName)
		return envreport.FullReport(workloads), reported, nil
	})
}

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

// watchPathGeneric reports the spec's named paths as a version 1 report on each
// change under path, until stop is closed. It takes stop, rather than listening for
// Ctrl+C itself as watchPath does, so a test can end it.
func watchPathGeneric(reporter *snapshotReporter, ps *server.PathsSpec, path, envName string, stop <-chan struct{}) error {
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

			err := reportArtifactsGeneric(reporter, ps, envName)
			if err != nil {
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
