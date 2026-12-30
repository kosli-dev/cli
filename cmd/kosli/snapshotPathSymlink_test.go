package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/server"
	"github.com/rjeczalik/notify"
	"github.com/stretchr/testify/require"
)

// startPathWatch runs `snapshot path --watch` on path and returns once the
// first report was sent.
func startPathWatch(t *testing.T, generic bool, path string) *pathsFileWatch {
	t.Helper()
	srv, fake := newFakeSnapshotServer(t)
	reporter, _, _ := newTestSnapshotReporter(t, srv.URL, false)
	w := &pathsFileWatch{t: t, fake: fake, done: make(chan error, 1)}
	w.ctx, w.stop = context.WithCancel(context.Background())
	o := &snapshotPathOptions{path: path, artifactName: "app", watch: true, generic: generic, watchDebounce: reloadDebounce}
	go func() {
		w.done <- o.runWith(w.ctx, reporter, []string{"prod"})
	}()
	t.Cleanup(w.stopAndWait)
	require.Eventually(t, func() bool { return recordedCount(fake) >= 1 }, 10*time.Second, 20*time.Millisecond)
	return w
}

// fingerprintOf is the fingerprint a report gives the artifact at path.
func fingerprintOf(t *testing.T, path string) string {
	t.Helper()
	spec := &server.PathsSpec{Version: 1, Artifacts: map[string]server.ArtifactPathSpec{"app": {Path: path}}}
	artifacts, err := server.CreatePathsArtifactsData(spec, logger)
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	return artifacts[0].Digests["app"]
}

// lastReportHas reports whether the latest report names fingerprint.
func (w *pathsFileWatch) lastReportHas(fingerprint string) bool {
	w.fake.mu.Lock()
	defer w.fake.mu.Unlock()
	body, err := json.Marshal(w.fake.recorded[len(w.fake.recorded)-1].body)
	require.NoError(w.t, err)
	return strings.Contains(string(body), fingerprint)
}

// requireReportOf waits for a report naming the fingerprint path has now,
// without changing anything meanwhile.
func (w *pathsFileWatch) requireReportOf(path string) {
	w.t.Helper()
	fingerprint := fingerprintOf(w.t, path)
	require.Eventually(w.t, func() bool { return w.lastReportHas(fingerprint) }, 20*time.Second, 20*time.Millisecond,
		"no report named the fingerprint of %s", path)
}

// releases is a directory holding the releases v1 and v2 of an app, and a
// current link pointing at v1.
func releases(t *testing.T) (v1, v2, current string) {
	t.Helper()
	dir := t.TempDir()
	v1, v2 = filepath.Join(dir, "releases", "v1"), filepath.Join(dir, "releases", "v2")
	for _, release := range []string{v1, v2} {
		require.NoError(t, os.MkdirAll(release, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(release, "app"), []byte(filepath.Base(release)), 0o600))
	}
	current = filepath.Join(dir, "current")
	require.NoError(t, os.Symlink(v1, current))
	return v1, v2, current
}

func TestSnapshotPathWatchReportsARepointedSymlinkedDirectory(t *testing.T) {
	forTypedAndGeneric(t, func(t *testing.T, generic bool) {
		_, v2, current := releases(t)
		w := startPathWatch(t, generic, current)

		replaceSymlink(t, v2, current)

		w.requireReportOf(current)
	})
}

func TestSnapshotPathWatchWatchesTheNewTargetOfARepointedSymlink(t *testing.T) {
	forTypedAndGeneric(t, func(t *testing.T, generic bool) {
		v1, v2, current := releases(t)
		w := startPathWatch(t, generic, current)
		// A report still on its way from start-up would name v2 before the link
		// was followed.
		w.settle()
		replaceSymlink(t, v2, current)
		w.requireReportOf(current)

		sent := w.settle()
		writeWatchedFile(t, v1, "late-fix")
		w.requireNoReportAfter(sent)

		writeWatchedFile(t, v2, "hotfix")
		w.requireReportOf(current)
	})
}

func TestSnapshotPathWatchReportsARepointedSymlinkToAFile(t *testing.T) {
	forTypedAndGeneric(t, func(t *testing.T, generic bool) {
		v1, v2, _ := releases(t)
		current := filepath.Join(t.TempDir(), "app")
		require.NoError(t, os.Symlink(filepath.Join(v1, "app"), current))
		w := startPathWatch(t, generic, current)

		replaceSymlink(t, filepath.Join(v2, "app"), current)

		w.requireReportOf(filepath.Join(v2, "app"))
	})
}

func TestSnapshotPathWatchReportsARepointedSymlinkFurtherUpThePath(t *testing.T) {
	forTypedAndGeneric(t, func(t *testing.T, generic bool) {
		v1, v2, current := releases(t)
		for _, release := range []string{v1, v2} {
			require.NoError(t, os.Mkdir(filepath.Join(release, "bin"), 0o700))
			writeWatchedFile(t, filepath.Join(release, "bin"), filepath.Base(release))
		}
		w := startPathWatch(t, generic, filepath.Join(current, "bin"))

		replaceSymlink(t, v2, current)

		w.requireReportOf(filepath.Join(v2, "bin"))
	})
}

func TestSnapshotPathWatchKeepsRunningWhileASymlinkIsMissing(t *testing.T) {
	forTypedAndGeneric(t, func(t *testing.T, generic bool) {
		_, v2, current := releases(t)
		w := startPathWatch(t, generic, current)

		require.NoError(t, os.Remove(current))
		// Long enough for the missing link to be noticed and reported on.
		select {
		case err := <-w.done:
			t.Fatalf("the watcher stopped: %v", err)
		case <-time.After(2*time.Second + 2*reloadDebounce):
		}
		require.NoError(t, os.Symlink(v2, current))

		w.requireReportOf(current)
	})
}

func TestSnapshotPathsWatchReportsARepointedSymlinkedArtifact(t *testing.T) {
	forTypedAndGeneric(t, func(t *testing.T, generic bool) {
		_, v2, current := releases(t)
		w := startPathsFileWatch(t, generic, "version: 1\nartifacts:\n  app:\n    path: "+current+"\n")

		replaceSymlink(t, v2, current)

		w.requireReportOf(current)
	})
}

func TestPathsWatchCountsARepointedPathOnce(t *testing.T) {
	_, v2, current := releases(t)
	watch, err := startPathsWatch([]server.ArtifactPathSpec{{Path: current}})
	require.NoError(t, err)
	defer watch.close()
	require.False(t, watch.repointed())

	replaceSymlink(t, v2, current)

	require.True(t, watch.repointed())
	require.False(t, watch.repointed())
}

// Without cgo, macOS often gives no event for a link swapped by a rename, so
// nothing is ever sent on this watch's events before the swap is found.
func TestPathsWatchReloadsAPathsFileWhoseLinkIsSwappedWithoutAnEvent(t *testing.T) {
	v1, v2, _ := releases(t)
	link := filepath.Join(t.TempDir(), "paths.yml")
	require.NoError(t, os.Symlink(filepath.Join(v1, "app"), link))
	target, err := filepath.EvalSymlinks(link)
	require.NoError(t, err)
	reloads, reports := make(chan bool, 8), make(chan struct{}, 8)
	watch := &pathsWatch{
		events:   make(chan notify.EventInfo, 8),
		specFile: target, specLink: link, specTarget: target,
		reload: func(always bool) (bool, error) {
			reloads <- always
			return true, nil
		},
	}
	defer watch.close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- watch.run(ctx, func() error { reports <- struct{}{}; return nil },
			watchTiming{debounce: 20 * time.Millisecond, repointCheck: 20 * time.Millisecond})
	}()

	replaceSymlink(t, filepath.Join(v2, "app"), link)

	select {
	case always := <-reloads:
		require.True(t, always, "the paths file itself was not taken to have changed")
	case <-time.After(2 * time.Second):
		t.Error("the paths file was not loaded again")
	}
	// Many checks later, the one swap is still one reload and one report.
	time.Sleep(200 * time.Millisecond)
	cancel()
	require.NoError(t, <-done)
	require.Empty(t, reloads)
	require.Len(t, reports, 1)
}
