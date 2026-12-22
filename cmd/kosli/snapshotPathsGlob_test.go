package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/server"
	"github.com/stretchr/testify/require"
)

// appDirs makes one directory per name under a new directory, each holding an
// app file with its own content and a log file, and returns the new directory.
func appDirs(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		addAppDir(t, dir, name)
	}
	return dir
}

func addAppDir(t *testing.T, dir, name string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, name, "logs"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name, "app"), []byte(name), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name, "logs", "out.log"), []byte("noise"), 0o600))
}

// reportedOnce is what a one-off `snapshot paths` on a paths file holding
// content sends: the reported artifacts or claims, each as JSON, in a fixed order.
func reportedOnce(t *testing.T, generic bool, content string) ([]string, error) {
	t.Helper()
	srv, fake := newFakeSnapshotServer(t)
	reporter, _, _ := newTestSnapshotReporter(t, srv.URL, false)
	specFile := filepath.Join(t.TempDir(), "paths.yml")
	require.NoError(t, os.WriteFile(specFile, []byte(content), 0o600))
	o := &snapshotPathsOptions{pathSpecFile: specFile, generic: generic}

	if err := o.runUntil(context.Background(), reporter, []string{"prod"}, nil); err != nil {
		return nil, err
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	require.Len(t, fake.recorded, 1)
	key := "artifacts"
	if generic {
		key = "claims"
	}
	items, _ := fake.recorded[0].body[key].([]any)
	reported := []string{}
	for _, item := range items {
		encoded, err := json.Marshal(item)
		require.NoError(t, err)
		reported = append(reported, string(encoded))
	}
	slices.Sort(reported)
	return reported, nil
}

func TestSnapshotPathsReportsOneArtifactPerGlobMatch(t *testing.T) {
	forTypedAndGeneric(t, func(t *testing.T, generic bool) {
		apps := appDirs(t, "billing", "portal")
		literal := "version: 1\nartifacts:\n" +
			"  billing:\n    path: " + filepath.Join(apps, "billing") + "\n    exclude: [logs]\n" +
			"  portal:\n    path: " + filepath.Join(apps, "portal") + "\n    exclude: [logs]\n"
		glob := "version: 1\nartifacts:\n  apps:\n    path: " + filepath.Join(apps, "*") + "\n    exclude: [logs]\n"

		fromLiteral, err := reportedOnce(t, generic, literal)
		require.NoError(t, err)
		fromGlob, err := reportedOnce(t, generic, glob)
		require.NoError(t, err)

		require.Len(t, fromGlob, 2)
		require.Equal(t, fromLiteral, fromGlob)
	})
}

func TestSnapshotPathsFailsWhenAGlobMatchesNothing(t *testing.T) {
	forTypedAndGeneric(t, func(t *testing.T, generic bool) {
		apps, empty := appDirs(t, "billing"), t.TempDir()
		content := "version: 1\nartifacts:\n" +
			"  apps:\n    path: " + filepath.Join(apps, "*") + "\n" +
			"  others:\n    path: " + filepath.Join(empty, "*") + "\n"

		_, err := reportedOnce(t, generic, content)

		require.ErrorContains(t, err, "no matches found for path "+filepath.Join(empty, "*"))
	})
}

func TestSnapshotPathsExpandsAGlobInEveryPathsFileFormat(t *testing.T) {
	for _, format := range []string{"yml", "json", "toml"} {
		t.Run(format, func(t *testing.T) {
			paths, err := loadPaths("testdata/paths-files/glob-pathsfile."+format, failOnUnmatched("glob-pathsfile."+format))

			require.NoError(t, err)
			require.Equal(t, map[string]server.ArtifactPathSpec{
				"billing": {Path: "testdata/paths-files/apps/billing", Exclude: []string{"logs/*"}},
				"portal":  {Path: "testdata/paths-files/apps/portal", Exclude: []string{"logs/*"}},
			}, paths.spec.Artifacts)
		})
	}
}

func globPathsFile(patterns ...string) string {
	content := "version: 1\nartifacts:\n"
	for i, pattern := range patterns {
		content += fmt.Sprintf("  entry-%d:\n    path: %s\n    exclude: [logs]\n", i, pattern)
	}
	return content
}

// startGlobWatch watches a paths file holding patterns. With active, it returns
// once a change to that file was reported, which shows the watch is set up.
func startGlobWatch(t *testing.T, generic bool, active string, patterns ...string) *pathsFileWatch {
	t.Helper()
	w := startPathsFileWatch(t, generic, globPathsFile(patterns...))
	if active != "" {
		w.eventually(
			func() { require.NoError(t, os.WriteFile(active, []byte(time.Now().String()), 0o600)) },
			func() bool { return recordedCount(w.fake) >= 2 },
		)
	}
	return w
}

func TestSnapshotPathsWatchReportsANewGlobMatch(t *testing.T) {
	forTypedAndGeneric(t, func(t *testing.T, generic bool) {
		apps := appDirs(t, "billing")
		w := startGlobWatch(t, generic, filepath.Join(apps, "billing", "app"), filepath.Join(apps, "*"))

		w.settle()
		addAppDir(t, apps, "portal")
		require.Eventually(t, func() bool { return w.lastReportedArtifacts() == 2 }, 10*time.Second, 20*time.Millisecond)

		sent := w.settle()
		require.NoError(t, os.WriteFile(filepath.Join(apps, "portal", "app"), []byte("v2"), 0o600))
		require.Eventually(t, func() bool { return recordedCount(w.fake) > sent }, 10*time.Second, 20*time.Millisecond)
		require.Equal(t, 2, w.lastReportedArtifacts())
	})
}

func TestSnapshotPathsWatchDropsARemovedGlobMatch(t *testing.T) {
	forTypedAndGeneric(t, func(t *testing.T, generic bool) {
		apps := appDirs(t, "billing", "portal")
		w := startGlobWatch(t, generic, filepath.Join(apps, "billing", "app"), filepath.Join(apps, "*"))

		w.settle()
		require.NoError(t, os.RemoveAll(filepath.Join(apps, "portal")))

		require.Eventually(t, func() bool { return w.lastReportedArtifacts() == 1 }, 10*time.Second, 20*time.Millisecond)
	})
}

func TestSnapshotPathsWatchDoesNotReportAChangeThatMatchesNoGlob(t *testing.T) {
	forTypedAndGeneric(t, func(t *testing.T, generic bool) {
		apps := appDirs(t, "app-billing")
		w := startGlobWatch(t, generic, filepath.Join(apps, "app-billing", "app"), filepath.Join(apps, "app-*"))

		sent := w.settle()
		addAppDir(t, apps, "scratch")
		writeWatchedFile(t, apps, "notes.txt")

		w.requireNoReportAfter(sent)
	})
}

func TestSnapshotPathsWatchStartsBeforeAGlobMatches(t *testing.T) {
	forTypedAndGeneric(t, func(t *testing.T, generic bool) {
		apps := t.TempDir()
		w := startGlobWatch(t, generic, "", filepath.Join(apps, "*"))
		require.Equal(t, 0, w.lastReportedArtifacts())

		w.eventually(
			func() { addAppDir(t, apps, "billing") },
			func() bool { return w.lastReportedArtifacts() == 1 },
		)
	})
}

func TestSnapshotPathsWatchKeepsRunningWhenGlobMatchesCollide(t *testing.T) {
	forTypedAndGeneric(t, func(t *testing.T, generic bool) {
		opt, srv := appDirs(t, "billing"), appDirs(t, "portal")
		app := filepath.Join(opt, "billing", "app")
		w := startGlobWatch(t, generic, app, filepath.Join(opt, "*"), filepath.Join(srv, "*"))

		w.settle()
		addAppDir(t, srv, "billing")
		sent := w.settle()

		w.eventually(
			func() { require.NoError(t, os.WriteFile(app, []byte(time.Now().String()), 0o600)) },
			func() bool { return recordedCount(w.fake) > sent },
		)
		require.Equal(t, 2, w.lastReportedArtifacts())
	})
}

func TestSnapshotPathsWatchFailsWhenAGlobsDirectoryIsMissing(t *testing.T) {
	srv, _ := newFakeSnapshotServer(t)
	reporter, _, _ := newTestSnapshotReporter(t, srv.URL, false)
	specFile := filepath.Join(t.TempDir(), "paths.yml")
	missing := filepath.Join(t.TempDir(), "missing")
	require.NoError(t, os.WriteFile(specFile, []byte(globPathsFile(filepath.Join(missing, "*"))), 0o600))
	o := &snapshotPathsOptions{pathSpecFile: specFile, watch: true, watchDebounce: reloadDebounce}
	done := make(chan error, 1)
	stop := make(chan struct{})
	defer close(stop)

	go func() {
		done <- o.runUntil(context.Background(), reporter, []string{"prod"}, func() <-chan struct{} { return stop })
	}()

	select {
	case err := <-done:
		require.ErrorContains(t, err, missing)
	case <-time.After(5 * time.Second):
		t.Fatal("the watch started without the directory its pattern is expanded under")
	}
}

func TestSnapshotPathsWatchSkipsAnUnreadableDirectoryNextToTheMatches(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read every directory")
	}
	apps := appDirs(t, "app-billing")
	locked := filepath.Join(apps, "locked")
	require.NoError(t, os.Mkdir(locked, 0o000))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })

	w := startGlobWatch(t, false, filepath.Join(apps, "app-billing", "app"), filepath.Join(apps, "app-*"))

	w.settle()
	addAppDir(t, apps, "app-portal")
	require.Eventually(t, func() bool { return w.lastReportedArtifacts() == 2 }, 10*time.Second, 20*time.Millisecond)
}

// A match can appear inside a directory that was itself created while watching.
func TestSnapshotPathsWatchReportsAGlobMatchInANewDirectory(t *testing.T) {
	forTypedAndGeneric(t, func(t *testing.T, generic bool) {
		apps, services := appDirs(t, "billing"), t.TempDir()
		w := startGlobWatch(t, generic, filepath.Join(apps, "billing", "app"),
			filepath.Join(apps, "*"), filepath.Join(services, "*", "current"))

		w.settle()
		require.NoError(t, os.Mkdir(filepath.Join(services, "portal"), 0o700))
		w.settle()
		addAppDir(t, filepath.Join(services, "portal"), "current")

		require.Eventually(t, func() bool { return w.lastReportedArtifacts() == 2 }, 10*time.Second, 20*time.Millisecond)
	})
}

func TestUnmatchedPatternsAreNewOnlyWhenTheyWereMatchedBefore(t *testing.T) {
	seen := &unmatchedPatterns{}

	require.Equal(t, []string{"/opt/a/*", "/opt/b/*"}, seen.newIn([]string{"/opt/a/*", "/opt/b/*"}))
	require.Empty(t, seen.newIn([]string{"/opt/a/*", "/opt/b/*"}))
	require.Empty(t, seen.newIn([]string{"/opt/a/*"}))
	// It matched at the last load, so that it stopped matching is news again.
	require.Equal(t, []string{"/opt/b/*"}, seen.newIn([]string{"/opt/a/*", "/opt/b/*"}))
}
