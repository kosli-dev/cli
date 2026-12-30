package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/server"
	"github.com/stretchr/testify/require"
)

const reloadDebounce = 200 * time.Millisecond

// pathsFileWatch is a running `snapshot paths --watch` on a paths file the test rewrites.
type pathsFileWatch struct {
	t        *testing.T
	fake     *fakeSnapshotServer
	specFile string
	// ctx is the watch's context, and stop cancels it.
	ctx  context.Context
	stop context.CancelFunc
	done chan error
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
	specFile := filepath.Join(t.TempDir(), "paths.yml")
	require.NoError(t, os.WriteFile(specFile, []byte(content), 0o600))
	return startWatchOnPathsFile(t, generic, specFile)
}

// startWatchOnPathsFile watches the existing paths file specFile and returns
// once the first report was sent.
func startWatchOnPathsFile(t *testing.T, generic bool, specFile string) *pathsFileWatch {
	t.Helper()
	srv, fake := newFakeSnapshotServer(t)
	reporter, _, _ := newTestSnapshotReporter(t, srv.URL, false)
	w := &pathsFileWatch{
		t: t, fake: fake,
		specFile: specFile,
		done:     make(chan error, 1),
	}
	w.ctx, w.stop = context.WithCancel(context.Background())
	o := &snapshotPathsOptions{pathSpecFile: w.specFile, watch: true, generic: generic, watchDebounce: reloadDebounce}
	go func() {
		w.done <- o.runWith(w.ctx, reporter, []string{"prod"})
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
	case <-w.ctx.Done():
		return
	default:
	}
	w.stop()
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
	return len(w.fake.recorded[len(w.fake.recorded)-1].reported())
}

// eventually runs change every few quiet windows until reached holds.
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

// replaceSymlink points link at target the way a deployment does: by renaming a
// new link over the old one, so that the link never goes missing.
func replaceSymlink(t *testing.T, target, link string) {
	t.Helper()
	next := link + ".next"
	require.NoError(t, os.Symlink(target, next))
	require.NoError(t, os.Rename(next, link))
}

func TestSnapshotPathsWatchReloadsAPathsFileBehindARepointedSymlink(t *testing.T) {
	for _, tc := range []struct {
		name string
		// layout gives the paths file to watch and the link to re-point, which
		// first leads to the file in v1 and is then pointed at the one in v2.
		layout func(t *testing.T, dir string) (specFile, link, v2Target string)
	}{
		{"the paths file is the link", func(t *testing.T, dir string) (string, string, string) {
			link := filepath.Join(dir, "paths.yml")
			require.NoError(t, os.Symlink(filepath.Join(dir, "v1", "paths.yml"), link))
			return link, link, filepath.Join(dir, "v2", "paths.yml")
		}},
		{"a ConfigMap mount, where the link is a directory next to the paths file", func(t *testing.T, dir string) (string, string, string) {
			data := filepath.Join(dir, "..data")
			require.NoError(t, os.Symlink("v1", data))
			specFile := filepath.Join(dir, "paths.yml")
			require.NoError(t, os.Symlink(filepath.Join("..data", "paths.yml"), specFile))
			return specFile, data, "v2"
		}},
		{"a release directory, where the link is a directory above the paths file", func(t *testing.T, dir string) (string, string, string) {
			current := filepath.Join(dir, "current")
			require.NoError(t, os.Symlink("v1", current))
			return filepath.Join(current, "paths.yml"), current, "v2"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forTypedAndGeneric(t, func(t *testing.T, generic bool) {
				configDir, binDir, dir := t.TempDir(), t.TempDir(), t.TempDir()
				for version, content := range map[string]string{
					"v1": pathsFileContent(configDir),
					"v2": pathsFileContent(configDir, binDir),
				} {
					require.NoError(t, os.Mkdir(filepath.Join(dir, version), 0o700))
					require.NoError(t, os.WriteFile(filepath.Join(dir, version, "paths.yml"), []byte(content), 0o600))
				}
				specFile, link, v2Target := tc.layout(t, dir)
				w := startWatchOnPathsFile(t, generic, specFile)

				w.eventually(
					func() { replaceSymlink(t, v2Target, link) },
					func() bool { return w.lastReportedArtifacts() == 2 },
				)

				// The watch has moved to the new target: an edit there is picked up.
				w.eventually(
					func() {
						require.NoError(t, os.WriteFile(filepath.Join(dir, "v2", "paths.yml"), []byte(pathsFileContent(binDir)), 0o600))
					},
					func() bool { return w.lastReportedArtifacts() == 1 },
				)
			})
		})
	}
}

func TestSnapshotPathsWatchTriesAnInvalidLinkTargetOnceUntilItIsSaved(t *testing.T) {
	forTypedAndGeneric(t, func(t *testing.T, generic bool) {
		configDir, binDir, dir := t.TempDir(), t.TempDir(), t.TempDir()
		v1, v2 := filepath.Join(dir, "v1"), filepath.Join(dir, "v2")
		for target, content := range map[string]string{
			v1: pathsFileContent(configDir),
			v2: "version: 1\nartifacts: [\n",
		} {
			require.NoError(t, os.Mkdir(target, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(target, "paths.yml"), []byte(content), 0o600))
		}
		link := filepath.Join(dir, "paths.yml")
		require.NoError(t, os.Symlink(filepath.Join(v1, "paths.yml"), link))
		w := startWatchOnPathsFile(t, generic, link)
		w.eventually(
			func() { writeWatchedFile(t, configDir, "app.conf") },
			func() bool { return recordedCount(w.fake) >= 2 },
		)

		sent := w.settle()
		replaceSymlink(t, filepath.Join(v2, "paths.yml"), link)
		require.Eventually(t, func() bool { return recordedCount(w.fake) > sent }, 10*time.Second, 20*time.Millisecond)
		require.Equal(t, 1, w.lastReportedArtifacts())

		sent = w.settle()
		writeWatchedFile(t, dir, "notes.txt")
		w.requireNoReportAfter(sent)

		require.NoError(t, os.WriteFile(filepath.Join(v2, "paths.yml"), []byte(pathsFileContent(configDir, binDir)), 0o600))
		require.Eventually(t, func() bool { return w.lastReportedArtifacts() == 2 }, 10*time.Second, 20*time.Millisecond)
	})
}

// pathsSpecOf is a spec naming each of dirs as an artifact.
func pathsSpecOf(dirs ...string) *server.PathsSpec {
	spec := &server.PathsSpec{Version: 1, Artifacts: map[string]server.ArtifactPathSpec{}}
	for i, dir := range dirs {
		spec.Artifacts[fmt.Sprintf("artifact-%d", i)] = server.ArtifactPathSpec{Path: dir}
	}
	return spec
}

// firstReportOfWatchPaths runs watchPaths on loaded with a source that loads
// with load, and returns how many artifacts its first report names.
func firstReportOfWatchPaths(t *testing.T, loaded watchedPaths, load func() (watchedPaths, error)) int {
	t.Helper()
	specFile := filepath.Join(t.TempDir(), "paths.yml")
	require.NoError(t, os.WriteFile(specFile, []byte("version: 1\n"), 0o600))
	reported := make(chan int, 64)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		report := func(spec *server.PathsSpec) error {
			select {
			case reported <- len(spec.Artifacts):
			default:
			}
			return nil
		}
		done <- watchPaths(ctx, loaded, &pathsSource{specFile: specFile, load: load}, report, defaultWatchTiming(reloadDebounce))
	}()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})

	select {
	case artifacts := <-reported:
		return artifacts
	case <-time.After(10 * time.Second):
		t.Fatal("nothing was reported")
		return 0
	}
}

// The paths file is read before the watch on it runs, so no event tells of an
// edit made in between.
func TestWatchPathsFirstReportsThePathsFileAsItIsOnceTheWatchRuns(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	editedSince := func() (watchedPaths, error) { return watchedPaths{spec: pathsSpecOf(first, second)}, nil }

	artifacts := firstReportOfWatchPaths(t, watchedPaths{spec: pathsSpecOf(first)}, editedSince)

	require.Equal(t, 2, artifacts)
}

func TestWatchPathsFirstReportsThePathsLoadedBeforeWhenTheyCannotBeLoadedAgain(t *testing.T) {
	first := t.TempDir()
	invalidSince := func() (watchedPaths, error) { return watchedPaths{}, errors.New("not a paths file") }

	artifacts := firstReportOfWatchPaths(t, watchedPaths{spec: pathsSpecOf(first)}, invalidSince)

	require.Equal(t, 1, artifacts)
}

// The paths file is read before the watch on what it names is set up, so a
// swap in between leaves the watch with paths from a file the link has left.
func TestWatchPathsSeesALinkSwappedWhileThePathsFileIsLoadedAgain(t *testing.T) {
	dir, artifacts := t.TempDir(), []string{t.TempDir(), t.TempDir(), t.TempDir()}
	version := func(n int) string { return filepath.Join(dir, fmt.Sprintf("v%d.yml", n)) }
	for n := 1; n <= 3; n++ {
		require.NoError(t, os.WriteFile(version(n), []byte(pathsFileContent(artifacts[:n]...)), 0o600))
	}
	link := filepath.Join(dir, "paths.yml")
	require.NoError(t, os.Symlink(version(1), link))
	loadLink := func() (watchedPaths, error) { return loadPaths(link, failOnUnmatched(link)) }
	loaded, err := loadLink()
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	// The first load of v2 waits, once it has read the file, for the next swap.
	v2Read, swappedAgain, waited := make(chan struct{}), make(chan struct{}), false
	load := func() (watchedPaths, error) {
		paths, err := loadLink()
		if err == nil && len(paths.spec.Artifacts) == 2 && !waited {
			waited = true
			close(v2Read)
			select {
			case <-swappedAgain:
			case <-ctx.Done():
			}
		}
		return paths, err
	}
	reported := make(chan int, 64)
	report := func(spec *server.PathsSpec) error {
		reported <- len(spec.Artifacts)
		return nil
	}
	requireReportNaming := func(artifacts int) {
		t.Helper()
		require.Eventually(t, func() bool {
			select {
			case named := <-reported:
				return named == artifacts
			default:
				return false
			}
		}, 10*time.Second, 20*time.Millisecond, "no report named %d artifacts", artifacts)
	}
	done := make(chan error, 1)
	go func() {
		done <- watchPaths(ctx, loaded, &pathsSource{specFile: link, load: load}, report, defaultWatchTiming(reloadDebounce))
	}()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})
	requireReportNaming(1)

	replaceSymlink(t, version(2), link)
	select {
	case <-v2Read:
	case <-time.After(10 * time.Second):
		t.Fatal("the paths file was not loaded after the first swap")
	}
	replaceSymlink(t, version(3), link)
	close(swappedAgain)

	requireReportNaming(3)
}

// watchPathsThatCannotBeSetUp runs watchPaths on an artifact with a paths
// file that is not there to be watched, and returns how many times it
// reported and its error.
func watchPathsThatCannotBeSetUp(t *testing.T, reportErr error) (reports int, err error) {
	t.Helper()
	source := &pathsSource{specFile: filepath.Join(t.TempDir(), "missing.yml")}
	report := func(*server.PathsSpec) error {
		reports++
		return reportErr
	}
	err = watchPaths(context.Background(), watchedPaths{spec: pathsSpecOf(t.TempDir())}, source, report, defaultWatchTiming(reloadDebounce))
	return reports, err
}

// A supervisor that restarts a watcher which cannot watch still gets the
// environment reported at each start.
func TestWatchPathsReportsOnceWhenTheWatchCannotBeSetUp(t *testing.T) {
	reports, err := watchPathsThatCannotBeSetUp(t, nil)

	require.ErrorContains(t, err, "missing.yml")
	require.Equal(t, 1, reports)
}

func TestWatchPathsReturnsTheReportErrorWhenTheWatchCannotBeSetUpEither(t *testing.T) {
	reportErr := errors.New("the environment does not exist")

	reports, err := watchPathsThatCannotBeSetUp(t, reportErr)

	require.ErrorIs(t, err, reportErr)
	require.Equal(t, 1, reports)
}
