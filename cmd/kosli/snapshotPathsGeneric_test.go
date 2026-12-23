package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSnapshotPathsHasAHiddenGenericFlag(t *testing.T) {
	previous := global
	global = &GlobalOpts{}
	t.Cleanup(func() { global = previous })
	cmd := newSnapshotPathsCmd(io.Discard)

	flag := cmd.Flags().Lookup("generic")

	require.NotNil(t, flag)
	require.True(t, flag.Hidden)
	require.Equal(t, "false", flag.DefValue)
}

// --generic --watch reports every named path once, then on each change, until
// stopped, when every path's watcher ends.
func TestSnapshotPathsGenericWatchReportsUntilStopped(t *testing.T) {
	srv, fake := newFakeSnapshotServer(t)
	reporter, _, _ := newTestSnapshotReporter(t, srv.URL, false)
	configDir, binDir := t.TempDir(), t.TempDir()
	configFile := writeWatchedFile(t, configDir, "app.conf")
	binFile := writeWatchedFile(t, binDir, "app")
	specFile := filepath.Join(t.TempDir(), "paths.yml")
	spec := fmt.Sprintf("version: 1\nartifacts:\n  app-config:\n    path: %s\n  app-binary:\n    path: %s\n", configDir, binDir)
	require.NoError(t, os.WriteFile(specFile, []byte(spec), 0o600))
	o := &snapshotPathsOptions{pathSpecFile: specFile, watch: true, generic: true}

	runWatchUntilRecorded(t, fake, []string{configFile, binFile}, 3, func(stop <-chan struct{}) error {
		return o.runUntil(context.Background(), reporter, []string{"prod"}, func() <-chan struct{} { return stop })
	})

	fake.mu.Lock()
	defer fake.mu.Unlock()
	require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
	require.Len(t, fake.recorded[0].body["claims"], 2)
}
