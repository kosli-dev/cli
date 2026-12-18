package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const reloadDebounce = 200 * time.Millisecond

// pathsFileWatch is a running `snapshot paths --watch` on a paths file the test rewrites.
type pathsFileWatch struct {
	t        *testing.T
	fake     *fakeSnapshotServer
	generic  bool
	specFile string
	stop     chan struct{}
	done     chan error
}

// pathsFileContent is a paths file naming each of dirs as an artifact.
func pathsFileContent(dirs ...string) string {
	content := "version: 1\nartifacts:\n"
	for i, dir := range dirs {
		content += fmt.Sprintf("  artifact-%d:\n    path: %s\n", i, dir)
	}
	return content
}

// startPathsFileWatch watches a paths file holding content and returns once
// the first report was sent.
func startPathsFileWatch(t *testing.T, generic bool, content string) *pathsFileWatch {
	t.Helper()
	srv, fake := newFakeSnapshotServer(t)
	reporter, _, _ := newTestSnapshotReporter(t, srv.URL, false)
	w := &pathsFileWatch{
		t: t, fake: fake, generic: generic,
		specFile: filepath.Join(t.TempDir(), "paths.yml"),
		stop:     make(chan struct{}),
		done:     make(chan error, 1),
	}
	w.write(content)
	o := &snapshotPathsOptions{pathSpecFile: w.specFile, watch: true, generic: generic, watchDebounce: reloadDebounce}
	go func() {
		w.done <- o.runUntil(reporter, []string{"prod"}, func() <-chan struct{} { return w.stop })
	}()
	t.Cleanup(w.stopAndWait)
	require.Eventually(t, func() bool { return recordedCount(fake) >= 1 }, 10*time.Second, 20*time.Millisecond)
	return w
}

func (w *pathsFileWatch) write(content string) {
	w.t.Helper()
	require.NoError(w.t, os.WriteFile(w.specFile, []byte(content), 0o600))
}

func (w *pathsFileWatch) stopAndWait() {
	select {
	case <-w.stop:
		return
	default:
	}
	close(w.stop)
	select {
	case err := <-w.done:
		require.NoError(w.t, err)
	case <-time.After(5 * time.Second):
		w.t.Fatal("the watcher did not stop")
	}
}

// lastReportedArtifacts is how many artifacts the latest report names.
func (w *pathsFileWatch) lastReportedArtifacts() int {
	w.fake.mu.Lock()
	defer w.fake.mu.Unlock()
	key := "artifacts"
	if w.generic {
		key = "claims"
	}
	artifacts, _ := w.fake.recorded[len(w.fake.recorded)-1].body[key].([]any)
	return len(artifacts)
}

// eventually runs change every few quiet windows until reached holds. The watch
// is set up after the first report, so a change made only once could be missed.
func (w *pathsFileWatch) eventually(change func(), reached func() bool) {
	w.t.Helper()
	require.Eventually(w.t, func() bool {
		if reached() {
			return true
		}
		change()
		return false
	}, 20*time.Second, 3*reloadDebounce)
}

// settle waits until no report is on its way and returns the number sent so far.
func (w *pathsFileWatch) settle() int {
	time.Sleep(3 * reloadDebounce)
	return recordedCount(w.fake)
}

func (w *pathsFileWatch) requireNoReportAfter(sent int) {
	w.t.Helper()
	require.Never(w.t, func() bool { return recordedCount(w.fake) > sent }, 4*reloadDebounce, 20*time.Millisecond)
}

func forTypedAndGeneric(t *testing.T, test func(t *testing.T, generic bool)) {
	for _, generic := range []bool{false, true} {
		t.Run(fmt.Sprintf("generic=%t", generic), func(t *testing.T) { test(t, generic) })
	}
}

func TestSnapshotPathsWatchReportsAnArtifactAddedToThePathsFile(t *testing.T) {
	forTypedAndGeneric(t, func(t *testing.T, generic bool) {
		configDir, binDir := t.TempDir(), t.TempDir()
		w := startPathsFileWatch(t, generic, pathsFileContent(configDir))

		w.eventually(
			func() { w.write(pathsFileContent(configDir, binDir)) },
			func() bool { return w.lastReportedArtifacts() == 2 },
		)

		sent := w.settle()
		w.eventually(
			func() { writeWatchedFile(t, binDir, "app") },
			func() bool { return recordedCount(w.fake) > sent },
		)
		require.Equal(t, 2, w.lastReportedArtifacts())
	})
}

func TestSnapshotPathsWatchDropsAnArtifactRemovedFromThePathsFile(t *testing.T) {
	forTypedAndGeneric(t, func(t *testing.T, generic bool) {
		configDir, binDir := t.TempDir(), t.TempDir()
		w := startPathsFileWatch(t, generic, pathsFileContent(configDir, binDir))

		w.eventually(
			func() { w.write(pathsFileContent(configDir)) },
			func() bool { return w.lastReportedArtifacts() == 1 },
		)

		sent := w.settle()
		writeWatchedFile(t, binDir, "app")
		w.requireNoReportAfter(sent)
	})
}

func TestSnapshotPathsWatchKeepsTheLastValidPathsFile(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content func(configDir string) string
	}{
		{"a file that does not parse", func(string) string { return "version: 1\nartifacts: [\n" }},
		{"a file naming a path that does not exist", func(configDir string) string {
			return pathsFileContent(configDir, filepath.Join(configDir, "missing"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forTypedAndGeneric(t, func(t *testing.T, generic bool) {
				configDir := t.TempDir()
				w := startPathsFileWatch(t, generic, pathsFileContent(configDir))
				// A report after a change shows the watch is set up, so the edit below is seen.
				w.eventually(
					func() { writeWatchedFile(t, configDir, "app.conf") },
					func() bool { return recordedCount(w.fake) >= 2 },
				)

				sent := w.settle()
				w.write(tc.content(configDir))
				require.Eventually(t, func() bool { return recordedCount(w.fake) > sent }, 10*time.Second, 20*time.Millisecond)
				require.Equal(t, 1, w.lastReportedArtifacts())

				sent = w.settle()
				w.eventually(
					func() { writeWatchedFile(t, configDir, "app.conf") },
					func() bool { return recordedCount(w.fake) > sent },
				)
				require.Equal(t, 1, w.lastReportedArtifacts())
			})
		})
	}
}

func TestSnapshotPathsWatchDoesNotReportAChangeNextToThePathsFile(t *testing.T) {
	forTypedAndGeneric(t, func(t *testing.T, generic bool) {
		configDir := t.TempDir()
		w := startPathsFileWatch(t, generic, pathsFileContent(configDir))
		w.eventually(
			func() { writeWatchedFile(t, configDir, "app.conf") },
			func() bool { return recordedCount(w.fake) >= 2 },
		)

		sent := w.settle()
		writeWatchedFile(t, filepath.Dir(w.specFile), "notes.txt")
		w.requireNoReportAfter(sent)
	})
}
