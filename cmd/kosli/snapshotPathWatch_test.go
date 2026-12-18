package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// --watch reports the named path once, then on each change, until stopped.
func TestSnapshotPathWatchReportsUntilStopped(t *testing.T) {
	srv, fake := newFakeSnapshotServer(t)
	reporter, _, _ := newTestSnapshotReporter(t, srv.URL, false)
	dir := t.TempDir()
	file := writeWatchedFile(t, dir, "app.conf")
	o := &snapshotPathOptions{path: dir, artifactName: "app-config", watch: true}

	runWatchUntilRecorded(t, fake, []string{file}, 2, func(stop <-chan struct{}) error {
		return o.runUntil(reporter, []string{"prod"}, func() <-chan struct{} { return stop })
	})

	fake.mu.Lock()
	defer fake.mu.Unlock()
	require.Equal(t, "/api/v2/environments/acme/prod/report/server", fake.recorded[0].path)
	require.Len(t, fake.recorded[0].body["artifacts"], 1)
}

// --watch reports every named path once, then on each change, until stopped,
// when every path's watcher ends.
func TestSnapshotPathsWatchReportsUntilStopped(t *testing.T) {
	srv, fake := newFakeSnapshotServer(t)
	reporter, _, _ := newTestSnapshotReporter(t, srv.URL, false)
	configDir, binDir := t.TempDir(), t.TempDir()
	configFile := writeWatchedFile(t, configDir, "app.conf")
	binFile := writeWatchedFile(t, binDir, "app")
	specFile := filepath.Join(t.TempDir(), "paths.yml")
	spec := fmt.Sprintf("version: 1\nartifacts:\n  app-config:\n    path: %s\n  app-binary:\n    path: %s\n", configDir, binDir)
	require.NoError(t, os.WriteFile(specFile, []byte(spec), 0o600))
	o := &snapshotPathsOptions{pathSpecFile: specFile, watch: true}

	runWatchUntilRecorded(t, fake, []string{configFile, binFile}, 3, func(stop <-chan struct{}) error {
		return o.runUntil(reporter, []string{"prod"}, func() <-chan struct{} { return stop })
	})

	fake.mu.Lock()
	defer fake.mu.Unlock()
	require.Equal(t, "/api/v2/environments/acme/prod/report/server", fake.recorded[0].path)
	require.Len(t, fake.recorded[0].body["artifacts"], 2)
}
