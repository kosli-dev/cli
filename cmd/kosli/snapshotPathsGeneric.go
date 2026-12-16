package main

import "sync"

// runGeneric reports the paths file's named paths as a version 1 report, and with
// --watch again on each change, until Ctrl+C.
func (o *snapshotPathsOptions) runGeneric(args []string) error {
	return o.runGenericUntil(newSnapshotReporter(), args, interrupted)
}

// runGenericUntil is runGeneric through reporter; with --watch it watches until
// the channel stopWhen makes is closed. It is separate from runGeneric so a test
// can pass a reporter for a fake server and a stop channel it controls.
// stopWhen is called only when watching, as listening for Ctrl+C turns off its
// default exit.
func (o *snapshotPathsOptions) runGenericUntil(reporter *snapshotReporter, args []string, stopWhen func() <-chan struct{}) error {
	envName := args[0]

	ps, err := processPathSpecFile(o.pathSpecFile)
	if err != nil {
		return err
	}

	err = reportArtifactsGeneric(reporter, ps, envName)
	if err != nil {
		return err
	}

	if o.watch {
		stop := stopWhen()
		var wg sync.WaitGroup
		for _, artifactSpec := range ps.Artifacts {
			wg.Add(1)
			go func(path string) {
				defer wg.Done()
				err := watchPathGeneric(reporter, ps, path, envName, stop)
				if err != nil {
					logger.Error("error watching path %s: %v", path, err)
				}
			}(artifactSpec.Path)
		}
		wg.Wait()
	}

	return nil
}
