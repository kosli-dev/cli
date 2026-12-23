package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kosli-dev/cli/internal/digest"
	"github.com/kosli-dev/cli/internal/server"
	"github.com/rjeczalik/notify"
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
		return o.runUntil(context.Background(), reporter, []string{"prod"}, func() <-chan struct{} { return stop })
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
		return o.runUntil(context.Background(), reporter, []string{"prod"}, func() <-chan struct{} { return stop })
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

// startWatch watches artifacts, which is set up when it returns, and returns what
// ends the watch: closing stop and requiring a clean return.
func startWatch(t *testing.T, artifacts []server.ArtifactPathSpec, report func() error, timing watchTiming) (stopAndWait func()) {
	t.Helper()
	watch, err := startPathsWatch(artifacts)
	require.NoError(t, err)
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		defer watch.close()
		done <- watch.run(stop, report, timing)
	}()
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

// writeEvent is a write to path, as the watch receives it.
type writeEvent struct{ path string }

func (e writeEvent) Event() notify.Event { return notify.Write }
func (e writeEvent) Path() string        { return e.path }
func (e writeEvent) Sys() any            { return nil }

// bubbledWatch is a watch loop on the clock of the synctest bubble it was
// started in, so its waits are the ones a real watch has and take no time. The
// test sends it changes, and reads how long after its start each report was made.
type bubbledWatch struct {
	watch         *pathsWatch
	root          string
	start         time.Time
	failures      int
	reportedAfter []time.Duration
}

// startBubbledWatch runs a watch on artifact whose first failures reports fail.
func startBubbledWatch(t *testing.T, artifact server.ArtifactPathSpec, timing watchTiming, failures int) *bubbledWatch {
	t.Helper()
	artifacts, err := watchedArtifacts([]server.ArtifactPathSpec{artifact})
	require.NoError(t, err)
	w := &bubbledWatch{root: artifacts[0].root, start: time.Now(), failures: failures}
	// The events are made here and not by startPathsWatch: notify sends from
	// goroutines of its own, which may not use a channel of the bubble.
	w.watch = &pathsWatch{artifacts: artifacts, events: make(chan notify.EventInfo, 8)}
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- w.watch.run(stop, w.report, timing) }()
	t.Cleanup(func() {
		close(stop)
		require.NoError(t, <-done)
	})
	return w
}

func (w *bubbledWatch) report() error {
	w.reportedAfter = append(w.reportedAfter, time.Since(w.start))
	if len(w.reportedAfter) <= w.failures {
		return errors.New("network unreachable")
	}
	return nil
}

// change tells the watch of a write to rel, a path under the artifact.
func (w *bubbledWatch) change(rel string) {
	w.watch.events <- writeEvent{path: filepath.Join(w.root, rel)}
}

// reports is how long after the start each report so far was made.
func (w *bubbledWatch) reports() []time.Duration {
	synctest.Wait()
	return w.reportedAfter
}

func TestPathsWatchReportsABurstOfChangesOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := startBubbledWatch(t, server.ArtifactPathSpec{Path: t.TempDir()}, defaultWatchTiming(defaultWatchDebounce), 0)

		for i := range 20 {
			w.change(fmt.Sprintf("file-%d", i))
			time.Sleep(100 * time.Millisecond)
		}
		time.Sleep(time.Hour)

		lastChange := 1900 * time.Millisecond
		require.Equal(t, []time.Duration{lastChange + defaultWatchDebounce}, w.reports())
	})
}

func TestPathsWatchReportsAgainAfterALaterChange(t *testing.T) {
	dir := t.TempDir()
	report := &failingReport{}
	stopAndWait := startWatch(t, []server.ArtifactPathSpec{{Path: dir}}, report.report, watchTiming{debounce: 50 * time.Millisecond})

	writeWatchedFile(t, dir, "first")
	require.Eventually(t, func() bool { return report.count() == 1 }, 10*time.Second, 20*time.Millisecond)
	writeWatchedFile(t, dir, "second")
	require.Eventually(t, func() bool { return report.count() == 2 }, 10*time.Second, 20*time.Millisecond)

	stopAndWait()
}

// One deployment that touches several artifacts is one report, not one per path.
func TestSnapshotPathsWatchReportsChangesInTwoPathsOnce(t *testing.T) {
	for _, generic := range []bool{false, true} {
		t.Run(fmt.Sprintf("generic=%t", generic), func(t *testing.T) {
			srv, fake := newFakeSnapshotServer(t)
			reporter, _, _ := newTestSnapshotReporter(t, srv.URL, false)
			configDir, binDir := t.TempDir(), t.TempDir()
			specFile := filepath.Join(t.TempDir(), "paths.yml")
			spec := fmt.Sprintf("version: 1\nartifacts:\n  app-config:\n    path: %s\n  app-binary:\n    path: %s\n", configDir, binDir)
			require.NoError(t, os.WriteFile(specFile, []byte(spec), 0o600))
			debounce := 300 * time.Millisecond
			o := &snapshotPathsOptions{pathSpecFile: specFile, watch: true, generic: generic, watchDebounce: debounce}
			stop := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				done <- o.runUntil(context.Background(), reporter, []string{"prod"}, func() <-chan struct{} { return stop })
			}()

			// A report still on its way from start-up would be counted as one
			// of the burst's.
			require.Eventually(t, func() bool { return recordedCount(fake) >= 1 }, 10*time.Second, 20*time.Millisecond)
			time.Sleep(3 * debounce)
			sent := recordedCount(fake)

			writeWatchedFile(t, configDir, "app.conf")
			writeWatchedFile(t, binDir, "app")

			require.Eventually(t, func() bool { return recordedCount(fake) > sent }, 20*time.Second, 20*time.Millisecond)
			require.Never(t, func() bool { return recordedCount(fake) > sent+1 }, 3*debounce, 20*time.Millisecond)

			close(stop)
			require.NoError(t, <-done)
		})
	}
}

func TestSnapshotPathCommandsHaveAWatchDebounceFlag(t *testing.T) {
	for _, name := range snapshotPathCommandNames {
		t.Run(name, func(t *testing.T) {
			flag := snapshotHelpCommand(t, name).Flags().Lookup("watch-debounce")
			require.NotNil(t, flag)
			require.Equal(t, "2s", flag.DefValue)
		})
	}
}

func TestSnapshotPathCommandsRejectANegativeWatchDebounce(t *testing.T) {
	t.Run("path", func(t *testing.T) {
		srv, fake := newFakeSnapshotServer(t)
		reporter, _, _ := newTestSnapshotReporter(t, srv.URL, false)
		o := &snapshotPathOptions{path: t.TempDir(), artifactName: "app", watch: true, watchDebounce: -time.Second}

		err := o.runUntil(context.Background(), reporter, []string{"prod"}, func() <-chan struct{} { return nil })

		require.EqualError(t, err, "--watch-debounce must not be negative, got -1s")
		require.Zero(t, recordedCount(fake))
	})
	t.Run("paths", func(t *testing.T) {
		srv, fake := newFakeSnapshotServer(t)
		reporter, _, _ := newTestSnapshotReporter(t, srv.URL, false)
		o := &snapshotPathsOptions{pathSpecFile: "unread.yml", watch: true, watchDebounce: -time.Second}

		err := o.runUntil(context.Background(), reporter, []string{"prod"}, func() <-chan struct{} { return nil })

		require.EqualError(t, err, "--watch-debounce must not be negative, got -1s")
		require.Zero(t, recordedCount(fake))
	})
}

func TestPathsWatchKeepsWatchingAfterAFailedReport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		timing := defaultWatchTiming(defaultWatchDebounce)
		timing.retry = watchRetry{first: time.Hour, max: time.Hour}
		w := startBubbledWatch(t, server.ArtifactPathSpec{Path: t.TempDir()}, timing, 1)

		w.change("app.conf")
		time.Sleep(10 * time.Second)
		w.change("app.conf")
		// Past the retry's wait, which must be off once a report was accepted.
		time.Sleep(2 * time.Hour)

		require.Equal(t, []time.Duration{2 * time.Second, 12 * time.Second}, w.reports())
	})
}

// A report that fails is sent again after 5 seconds, then after twice as long
// each time, and no more once it was accepted.
func TestPathsWatchRetriesAFailedReportAtItsDefaultWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := startBubbledWatch(t, server.ArtifactPathSpec{Path: t.TempDir()}, defaultWatchTiming(defaultWatchDebounce), 2)

		w.change("app.conf")
		time.Sleep(time.Hour)

		require.Equal(t, []time.Duration{2 * time.Second, 7 * time.Second, 17 * time.Second}, w.reports())
	})
}

func TestWatchRetryDoublesTheWaitUpToItsMax(t *testing.T) {
	retry := watchRetry{first: 5 * time.Second, max: time.Minute}

	require.Equal(t, 5*time.Second, retry.wait(1))
	require.Equal(t, 10*time.Second, retry.wait(2))
	require.Equal(t, 40*time.Second, retry.wait(4))
	require.Equal(t, time.Minute, retry.wait(5))
	require.Equal(t, time.Minute, retry.wait(500))
}

func TestChangeAffectsFingerprint(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, digest.IgnoreFileName), []byte("cache\n"), 0o600))
	artifacts, err := watchedArtifacts([]server.ArtifactPathSpec{{Path: root, Exclude: []string{"logs", "**/*.tmp"}}})
	require.NoError(t, err)
	// Events carry resolved paths, which a temp dir's own spelling may not be.
	resolved := artifacts[0].root

	for _, tc := range []struct {
		name    string
		path    string
		affects bool
	}{
		{"a file of the artifact", filepath.Join(resolved, "app.conf"), true},
		{"a file in a subdirectory", filepath.Join(resolved, "bin", "app"), true},
		{"the artifact directory itself", resolved, true},
		{"an excluded directory", filepath.Join(resolved, "logs"), false},
		{"a file under an excluded directory", filepath.Join(resolved, "logs", "app.log"), false},
		{"a file matching an excluded glob", filepath.Join(resolved, "work", "build.tmp"), false},
		{"a file under a directory the ignore file lists", filepath.Join(resolved, "cache", "entry"), false},
		{"the ignore file", filepath.Join(resolved, digest.IgnoreFileName), true},
		{"a path outside every artifact", filepath.Join(t.TempDir(), "elsewhere"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.affects, changeAffectsFingerprint(artifacts, tc.path))
		})
	}
}

// One path can be named twice with different excludes; a change counts when it
// counts for either.
func TestChangeAffectsFingerprintWhenAnyArtifactIncludesIt(t *testing.T) {
	root := t.TempDir()
	artifacts, err := watchedArtifacts([]server.ArtifactPathSpec{
		{Path: root, Exclude: []string{"logs"}},
		{Path: root},
	})
	require.NoError(t, err)

	require.True(t, changeAffectsFingerprint(artifacts, filepath.Join(artifacts[0].root, "logs", "app.log")))
}

func TestPathsWatchDoesNotReportAChangeUnderAnExcludedPath(t *testing.T) {
	dir := t.TempDir()
	logs := filepath.Join(dir, "logs")
	require.NoError(t, os.Mkdir(logs, 0o700))
	report := &failingReport{}
	debounce := 100 * time.Millisecond
	stopAndWait := startWatch(t, []server.ArtifactPathSpec{{Path: dir, Exclude: []string{"logs"}}}, report.report, watchTiming{debounce: debounce})

	// An included change first, so that silence afterwards is not a watch that sees nothing.
	writeWatchedFile(t, dir, "app.conf")
	require.Eventually(t, func() bool { return report.count() == 1 }, 10*time.Second, 20*time.Millisecond)

	// One write and then silence: repeated writes would also hold a report back
	// by never letting the quiet window pass.
	writeWatchedFile(t, logs, "app.log")
	require.Never(t, func() bool { return report.count() > 1 }, 5*debounce, 20*time.Millisecond)
	stopAndWait()
}

// A steady stream of excluded changes, such as a log being written, must not
// keep pushing back the report of an included one.
func TestPathsWatchReportsAnIncludedChangeWhileExcludedOnesContinue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		artifact := server.ArtifactPathSpec{Path: t.TempDir(), Exclude: []string{"logs"}}
		w := startBubbledWatch(t, artifact, defaultWatchTiming(defaultWatchDebounce), 0)

		w.change("app.conf")
		for range 100 {
			time.Sleep(300 * time.Millisecond)
			w.change("logs/app.log")
		}
		time.Sleep(time.Hour)

		require.Equal(t, []time.Duration{defaultWatchDebounce}, w.reports())
	})
}

// SIGTERM is what a process supervisor sends to stop a service.
func TestInterruptedIsClosedBySIGTERM(t *testing.T) {
	stop := interrupted()
	self, err := os.FindProcess(os.Getpid())
	require.NoError(t, err)

	require.NoError(t, self.Signal(syscall.SIGTERM))

	select {
	case <-stop:
	case <-time.After(5 * time.Second):
		t.Fatal("SIGTERM did not close the stop channel")
	}
}

func TestChangeAffectsFingerprintOfAFileArtifact(t *testing.T) {
	dir := t.TempDir()
	file := writeWatchedFile(t, dir, "app.jar")
	artifacts, err := watchedArtifacts([]server.ArtifactPathSpec{{Path: file}})
	require.NoError(t, err)
	resolved := artifacts[0].root

	for _, tc := range []struct {
		name    string
		path    string
		affects bool
	}{
		{"the file", resolved, true},
		{"another file in its directory", filepath.Join(filepath.Dir(resolved), "other.jar"), false},
		{"a file in a directory next to it", filepath.Join(filepath.Dir(resolved), "lib", "dep.jar"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.affects, changeAffectsFingerprint(artifacts, tc.path))
		})
	}
}

func TestPathsWatchReportsAChangeToAFileArtifact(t *testing.T) {
	dir := t.TempDir()
	file := writeWatchedFile(t, dir, "app.jar")
	report := &failingReport{}
	stopAndWait := startWatch(t, []server.ArtifactPathSpec{{Path: file}}, report.report, watchTiming{debounce: 50 * time.Millisecond})

	require.NoError(t, os.WriteFile(file, []byte("v2"), 0o600))

	require.Eventually(t, func() bool { return report.count() == 1 }, 10*time.Second, 20*time.Millisecond)
	stopAndWait()
}

// Deployments often write a new file next to the old one and rename it into place.
func TestPathsWatchReportsAFileArtifactReplacedByRename(t *testing.T) {
	dir, staging := t.TempDir(), t.TempDir()
	file := writeWatchedFile(t, dir, "app.jar")
	replacement := writeWatchedFile(t, staging, "app.jar.new")
	report := &failingReport{}
	stopAndWait := startWatch(t, []server.ArtifactPathSpec{{Path: file}}, report.report, watchTiming{debounce: 50 * time.Millisecond})

	require.NoError(t, os.Rename(replacement, file))

	require.Eventually(t, func() bool { return report.count() == 1 }, 10*time.Second, 20*time.Millisecond)
	stopAndWait()
}

func TestPathsWatchDoesNotReportAChangeNextToAFileArtifact(t *testing.T) {
	dir := t.TempDir()
	file := writeWatchedFile(t, dir, "app.jar")
	report := &failingReport{}
	debounce := 100 * time.Millisecond
	stopAndWait := startWatch(t, []server.ArtifactPathSpec{{Path: file}}, report.report, watchTiming{debounce: debounce})

	// A change to the artifact first, so that silence afterwards is not a watch that sees nothing.
	require.NoError(t, os.WriteFile(file, []byte("v2"), 0o600))
	require.Eventually(t, func() bool { return report.count() == 1 }, 10*time.Second, 20*time.Millisecond)

	writeWatchedFile(t, dir, "other.jar")
	require.NoError(t, os.Mkdir(filepath.Join(dir, "lib"), 0o700))
	writeWatchedFile(t, filepath.Join(dir, "lib"), "dep.jar")
	require.Never(t, func() bool { return report.count() > 1 }, 5*debounce, 20*time.Millisecond)
	stopAndWait()
}

func TestSnapshotPathWatchReportsAFileArtifactUntilStopped(t *testing.T) {
	for _, generic := range []bool{false, true} {
		t.Run(fmt.Sprintf("generic=%t", generic), func(t *testing.T) {
			srv, fake := newFakeSnapshotServer(t)
			reporter, _, _ := newTestSnapshotReporter(t, srv.URL, false)
			file := writeWatchedFile(t, t.TempDir(), "app.jar")
			o := &snapshotPathOptions{path: file, artifactName: "app", watch: true, generic: generic}

			runWatchUntilRecorded(t, fake, []string{file}, 2, func(stop <-chan struct{}) error {
				return o.runUntil(context.Background(), reporter, []string{"prod"}, func() <-chan struct{} { return stop })
			})
		})
	}
}

func TestPathsWatchKeepsRunningWhenANewDirectoryCannotBeWatched(t *testing.T) {
	dir := t.TempDir()
	watch, err := startPathsWatch([]server.ArtifactPathSpec{{Path: dir}})
	require.NoError(t, err)
	// A directory removed straight after it was created is gone before it can be watched.
	watch.watchNewDir = func(string) error { return errors.New("no such file or directory") }

	reports := make(chan struct{}, 16)
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		defer watch.close()
		done <- watch.run(stop, func() error { reports <- struct{}{}; return nil },
			watchTiming{debounce: 50 * time.Millisecond, retry: watchRetry{first: time.Minute, max: time.Minute}})
	}()

	require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o700))

	select {
	case <-reports:
	case err := <-done:
		t.Fatalf("the watcher stopped: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the new directory was not reported")
	}
	close(stop)
	require.NoError(t, <-done)
}

func TestWatchTargetsNameEachWatchedDirectoryOnce(t *testing.T) {
	dir := t.TempDir()
	first := writeWatchedFile(t, dir, "a.jar")
	second := writeWatchedFile(t, dir, "b.jar")
	sub := filepath.Join(dir, "app")
	require.NoError(t, os.Mkdir(sub, 0o700))

	artifacts, err := watchedArtifacts([]server.ArtifactPathSpec{
		{Path: first}, {Path: second}, {Path: sub}, {Path: sub + string(filepath.Separator) + "."},
	})
	require.NoError(t, err)
	resolvedDir := filepath.Dir(artifacts[0].root)

	require.Equal(t, []watchTarget{
		{dir: resolvedDir},
		{dir: filepath.Join(resolvedDir, "app"), recursive: true},
	}, watchTargets(artifacts))
}

const interruptedHelperVar = "KOSLI_TEST_INTERRUPTED_HELPER"

// TestInterruptedHelper is the process TestASecondSignalEndsTheProcess signals:
// one that, like a watcher in the middle of a slow report, does not exit when
// its stop channel closes.
func TestInterruptedHelper(t *testing.T) {
	if os.Getenv(interruptedHelperVar) == "" {
		t.Skip("only run as a subprocess")
	}
	stop := interrupted()
	fmt.Println("ready")
	<-stop
	fmt.Println("stopped")
	time.Sleep(time.Minute)
}

func TestASecondSignalEndsTheProcess(t *testing.T) {
	helper := exec.Command(os.Args[0], "-test.run=^TestInterruptedHelper$")
	helper.Env = append(os.Environ(), interruptedHelperVar+"=1")
	stdout, err := helper.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, helper.Start())
	exited := make(chan error, 1)
	lines := make(chan string, 16)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		exited <- helper.Wait()
	}()
	t.Cleanup(func() { _ = helper.Process.Kill() })
	waitForLine := func(want string) {
		t.Helper()
		for {
			select {
			case line := <-lines:
				if line == want {
					return
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("the helper did not print %q", want)
			}
		}
	}

	waitForLine("ready")
	require.NoError(t, helper.Process.Signal(syscall.SIGTERM))
	waitForLine("stopped")
	require.NoError(t, helper.Process.Signal(syscall.SIGTERM))

	select {
	case err := <-exited:
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr)
		require.True(t, exitErr.Sys().(syscall.WaitStatus).Signaled(), "the helper was not ended by the signal: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("the second SIGTERM did not end the process")
	}
}

// requireAConnectionPerReport runs a watch on file's artifact against a server
// that counts connections, and requires one for each report.
func requireAConnectionPerReport(t *testing.T, file string, run func(*snapshotReporter, <-chan struct{}) error) {
	t.Helper()
	var requests, connections atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)
	reporter, _, _ := newTestSnapshotReporter(t, srv.URL, false)

	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- run(reporter, stop) }()
	require.Eventually(t, func() bool {
		require.NoError(t, os.WriteFile(file, []byte(time.Now().String()), 0o600))
		return requests.Load() >= 3
	}, 10*time.Second, 100*time.Millisecond)
	close(stop)
	require.NoError(t, <-done)

	require.Equal(t, requests.Load(), connections.Load())
}

// A watcher can run for days between reports. A connection kept open from the
// last report can have died meanwhile without the client knowing, and a request
// sent on it waits instead of failing.
func TestSnapshotPathWatchOpensAConnectionForEachReport(t *testing.T) {
	for _, generic := range []bool{false, true} {
		t.Run(fmt.Sprintf("generic=%t", generic), func(t *testing.T) {
			dir := t.TempDir()
			file := writeWatchedFile(t, dir, "app.conf")
			o := &snapshotPathOptions{path: dir, artifactName: "app-config", watch: true, generic: generic}

			requireAConnectionPerReport(t, file, func(reporter *snapshotReporter, stop <-chan struct{}) error {
				return o.runUntil(context.Background(), reporter, []string{"prod"}, func() <-chan struct{} { return stop })
			})
		})
	}
}

func TestSnapshotPathsWatchOpensAConnectionForEachReport(t *testing.T) {
	for _, generic := range []bool{false, true} {
		t.Run(fmt.Sprintf("generic=%t", generic), func(t *testing.T) {
			dir := t.TempDir()
			file := writeWatchedFile(t, dir, "app.conf")
			specFile := filepath.Join(t.TempDir(), "paths.yml")
			spec := fmt.Sprintf("version: 1\nartifacts:\n  app-config:\n    path: %s\n", dir)
			require.NoError(t, os.WriteFile(specFile, []byte(spec), 0o600))
			o := &snapshotPathsOptions{pathSpecFile: specFile, watch: true, generic: generic}

			requireAConnectionPerReport(t, file, func(reporter *snapshotReporter, stop <-chan struct{}) error {
				return o.runUntil(context.Background(), reporter, []string{"prod"}, func() <-chan struct{} { return stop })
			})
		})
	}
}

func TestPendingChangesWaitsForQuietButNotPastItsLimit(t *testing.T) {
	timing := watchTiming{debounce: 2 * time.Second, maxDelay: 5 * time.Second}
	start := time.Now()
	pending := pendingChanges{timing: timing}

	require.Equal(t, 2*time.Second, pending.wait(start))
	require.Equal(t, 2*time.Second, pending.wait(start.Add(1*time.Second)))
	require.Equal(t, 2*time.Second, pending.wait(start.Add(2*time.Second)))
	require.Equal(t, 2*time.Second, pending.wait(start.Add(3*time.Second)))
	// The first change is now four seconds old, so one second is left.
	require.Equal(t, 1*time.Second, pending.wait(start.Add(4*time.Second)))

	// That wait has passed, so the report was made and this change starts anew.
	require.Equal(t, 2*time.Second, pending.wait(start.Add(6*time.Second)))
}

func TestPendingChangesWithoutALimitWaitForQuiet(t *testing.T) {
	start := time.Now()
	pending := pendingChanges{timing: watchTiming{debounce: 2 * time.Second}}

	for i := range 10 {
		require.Equal(t, 2*time.Second, pending.wait(start.Add(time.Duration(i)*time.Second)))
	}
}

func TestDefaultWatchTimingLimitsTheWaitToTenDebounces(t *testing.T) {
	require.Equal(t, 20*time.Second, defaultWatchTiming(2*time.Second).maxDelay)
}

// Something that rewrites a file more often than the debounce, such as a log
// that is not excluded, must not hold a report back for ever.
func TestPathsWatchReportsDuringChangesThatDoNotStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := startBubbledWatch(t, server.ArtifactPathSpec{Path: t.TempDir()}, defaultWatchTiming(defaultWatchDebounce), 0)

		// Out of step with the limit, so no change comes at the moment a
		// report is due.
		const every = 300 * time.Millisecond
		for range 100 {
			w.change("app.log")
			time.Sleep(every)
		}
		time.Sleep(time.Hour)

		limit := watchMaxDelayDebounces * defaultWatchDebounce
		lastChange := 99 * every
		require.Equal(t, []time.Duration{limit, lastChange + defaultWatchDebounce}, w.reports())
	})
}

// requireAChangeDuringTheFirstReportIsReported runs a watch on file's artifact
// against a server that answers the first report only after file was changed,
// and requires a second report without a further change.
func requireAChangeDuringTheFirstReportIsReported(t *testing.T, file string, run func(*snapshotReporter, <-chan struct{}) error) {
	t.Helper()
	var requests atomic.Int32
	changed := make(chan struct{})
	release := sync.OnceFunc(func() { close(changed) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			<-changed
		}
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(release)
	reporter, _, _ := newTestSnapshotReporter(t, srv.URL, false)

	stopCh := make(chan struct{})
	stop := sync.OnceFunc(func() { close(stopCh) })
	t.Cleanup(stop)
	done := make(chan error, 1)
	go func() { done <- run(reporter, stopCh) }()
	require.Eventually(t, func() bool { return requests.Load() >= 1 }, 10*time.Second, 10*time.Millisecond)
	require.NoError(t, os.WriteFile(file, []byte("changed while the first report was on its way"), 0o600))
	// A watch started on macOS right after a change is still told of it, which
	// would hide that the watch was not running when the change was made.
	time.Sleep(200 * time.Millisecond)
	release()

	require.Eventually(t, func() bool { return requests.Load() >= 2 }, 5*time.Second, 20*time.Millisecond)
	stop()
	require.NoError(t, <-done)
}

// The first report holds the fingerprint from before a change made while it
// was being sent, so the environment stays wrong unless the change is seen.
func TestSnapshotPathWatchReportsAChangeMadeDuringTheFirstReport(t *testing.T) {
	dir := t.TempDir()
	file := writeWatchedFile(t, dir, "app.conf")
	o := &snapshotPathOptions{path: dir, artifactName: "app-config", watch: true}

	requireAChangeDuringTheFirstReportIsReported(t, file, func(reporter *snapshotReporter, stop <-chan struct{}) error {
		return o.runUntil(context.Background(), reporter, []string{"prod"}, func() <-chan struct{} { return stop })
	})
}

func TestSnapshotPathsWatchReportsAChangeMadeDuringTheFirstReport(t *testing.T) {
	dir := t.TempDir()
	file := writeWatchedFile(t, dir, "app.conf")
	specFile := filepath.Join(t.TempDir(), "paths.yml")
	require.NoError(t, os.WriteFile(specFile, []byte(pathsFileContent(dir)), 0o600))
	o := &snapshotPathsOptions{pathSpecFile: specFile, watch: true}

	requireAChangeDuringTheFirstReportIsReported(t, file, func(reporter *snapshotReporter, stop <-chan struct{}) error {
		return o.runUntil(context.Background(), reporter, []string{"prod"}, func() <-chan struct{} { return stop })
	})
}
