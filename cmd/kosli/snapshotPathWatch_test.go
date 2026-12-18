package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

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

// failingReport is a report that fails its first failures calls and counts all of them.
type failingReport struct {
	mu       sync.Mutex
	calls    int
	failures int
}

func (r *failingReport) report() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.calls <= r.failures {
		return errors.New("network unreachable")
	}
	return nil
}

func (r *failingReport) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

// startWatch runs watchPath on dir and returns what ends it: closing stop and
// requiring a clean return.
func startWatch(t *testing.T, dir string, report func() error, retry watchRetry) (stopAndWait func()) {
	t.Helper()
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- watchPath(dir, stop, report, retry) }()
	return func() {
		t.Helper()
		close(stop)
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("the watcher did not stop")
		}
	}
}

func TestWatchPathKeepsWatchingAfterAFailedReport(t *testing.T) {
	dir := t.TempDir()
	file := writeWatchedFile(t, dir, "app.conf")
	report := &failingReport{failures: 1}
	stopAndWait := startWatch(t, dir, report.report, watchRetry{first: time.Hour, max: time.Hour})

	require.Eventually(t, func() bool {
		require.NoError(t, os.WriteFile(file, []byte(time.Now().String()), 0o600))
		return report.count() >= 2
	}, 10*time.Second, 100*time.Millisecond)

	stopAndWait()
}

func TestWatchPathTriesAFailedReportAgainWithoutAChange(t *testing.T) {
	dir := t.TempDir()
	file := writeWatchedFile(t, dir, "app.conf")
	// More failures than one write has events, so only retries can get past them.
	report := &failingReport{failures: 20}
	stopAndWait := startWatch(t, dir, report.report, watchRetry{first: time.Millisecond, max: 5 * time.Millisecond})

	// The watch is set up asynchronously, so write until the first report is seen.
	require.Eventually(t, func() bool {
		if report.count() == 0 {
			require.NoError(t, os.WriteFile(file, []byte(time.Now().String()), 0o600))
		}
		return report.count() > report.failures
	}, 10*time.Second, 20*time.Millisecond)

	stopAndWait()
}

func TestWatchRetryDoublesTheWaitUpToItsMax(t *testing.T) {
	retry := watchRetry{first: 5 * time.Second, max: time.Minute}

	require.Equal(t, 5*time.Second, retry.wait(1))
	require.Equal(t, 10*time.Second, retry.wait(2))
	require.Equal(t, 40*time.Second, retry.wait(4))
	require.Equal(t, time.Minute, retry.wait(5))
	require.Equal(t, time.Minute, retry.wait(500))
}
