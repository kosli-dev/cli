package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSnapshotPathHasAHiddenGenericFlag(t *testing.T) {
	previous := global
	global = &GlobalOpts{}
	t.Cleanup(func() { global = previous })
	cmd := newSnapshotPathCmd(io.Discard)

	flag := cmd.Flags().Lookup("generic")

	require.NotNil(t, flag)
	require.True(t, flag.Hidden)
	require.Equal(t, "false", flag.DefValue)
}

// --generic --watch reports the named path once, then on each change, until stopped.
func TestSnapshotPathGenericWatchReportsUntilStopped(t *testing.T) {
	srv, fake := newFakeSnapshotServer(t)
	reporter, _, _ := newTestSnapshotReporter(t, srv.URL, false)
	dir := t.TempDir()
	file := writeWatchedFile(t, dir, "app.conf")
	o := &snapshotPathOptions{path: dir, artifactName: "app-config", watch: true, generic: true}

	runWatchUntilRecorded(t, fake, []string{file}, 2, func(stop <-chan struct{}) error {
		return o.runUntil(context.Background(), reporter, []string{"prod"}, func() <-chan struct{} { return stop })
	})

	fake.mu.Lock()
	defer fake.mu.Unlock()
	require.Equal(t, "/api/v2/environments/acme/prod/report", fake.recorded[0].path)
	require.Len(t, fake.recorded[0].body["claims"], 1)
}

// writeWatchedFile is a new file name in dir, holding v1.
func writeWatchedFile(t *testing.T, dir, name string) string {
	t.Helper()
	file := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(file, []byte("v1"), 0o600))
	return file
}

// runWatchUntilRecorded runs run with a stop channel, rewrites files until fake has
// recorded at least n requests, then closes stop and requires run to end cleanly.
func runWatchUntilRecorded(t *testing.T, fake *fakeSnapshotServer, files []string, n int, run func(stop <-chan struct{}) error) {
	t.Helper()
	stop := make(chan struct{})
	done := make(chan error)

	go func() { done <- run(stop) }()
	require.Eventually(t, func() bool {
		for _, file := range files {
			require.NoError(t, os.WriteFile(file, []byte(time.Now().String()), 0o600))
		}
		return recordedCount(fake) >= n
	}, 10*time.Second, 100*time.Millisecond)
	close(stop)

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("a watcher did not stop")
	}
}

// recordedCount is how many requests fake has recorded so far.
func recordedCount(fake *fakeSnapshotServer) int {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	return len(fake.recorded)
}
