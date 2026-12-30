package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/kosli-dev/cli/internal/digest"
	"github.com/kosli-dev/cli/internal/server"
	"github.com/rjeczalik/notify"
)

const defaultWatchDebounce = 2 * time.Second

// watchMaxDelayDebounces is how many debounces a change waits at most.
const watchMaxDelayDebounces = 10

// watchTiming is when a watch reports.
type watchTiming struct {
	// debounce is how long the watched paths must be unchanged before a change
	// is reported, so that a burst of changes is one report.
	debounce time.Duration
	// maxDelay is the longest a change waits to be reported while further
	// changes keep arriving. Zero is no limit.
	maxDelay time.Duration
	retry    watchRetry
	// repointCheck is how often the watched paths and the paths file are looked
	// at for a symlink that now leads somewhere else. Not every platform gives
	// an event for that. Zero is never.
	repointCheck time.Duration
}

func defaultWatchTiming(debounce time.Duration) watchTiming {
	return watchTiming{
		debounce:     debounce,
		maxDelay:     watchMaxDelayDebounces * debounce,
		retry:        watchRetry{first: 5 * time.Second, max: 5 * time.Minute},
		repointCheck: time.Second,
	}
}

// pendingChanges is the changes seen since the last report.
type pendingChanges struct {
	timing watchTiming
	// since is when the first of them was seen, and reportAt when the wait
	// given for the latest of them ends.
	since, reportAt time.Time
}

// wait is how long to wait after a change seen at now before reporting: the
// debounce, cut short so that the first pending change is not older than
// timing.maxDelay. Something that changes more often than the debounce, such
// as a log that is not excluded, would otherwise hold a report back for ever.
func (p *pendingChanges) wait(now time.Time) time.Duration {
	if p.since.IsZero() || !now.Before(p.reportAt) {
		p.since = now
	}
	wait := p.timing.debounce
	if p.timing.maxDelay > 0 {
		wait = max(0, min(wait, p.since.Add(p.timing.maxDelay).Sub(now)))
	}
	p.reportAt = now.Add(wait)
	return wait
}

func validateWatchDebounce(debounce time.Duration) error {
	if debounce < 0 {
		return fmt.Errorf("--watch-debounce must not be negative, got %s", debounce)
	}
	return nil
}

// watchRetry is how long a watch waits before it sends a failed report again.
type watchRetry struct {
	first time.Duration
	max   time.Duration
}

// wait is the wait after the given number of failures in a row: first, then
// double for each further failure, up to max.
func (r watchRetry) wait(failures int) time.Duration {
	wait := r.first
	for i := 1; i < failures && wait < r.max; i++ {
		wait *= 2
	}
	return min(wait, r.max)
}

// specArtifacts is the artifacts the spec names, ordered by path.
func specArtifacts(ps *server.PathsSpec) []server.ArtifactPathSpec {
	artifacts := slices.Collect(maps.Values(ps.Artifacts))
	slices.SortFunc(artifacts, func(a, b server.ArtifactPathSpec) int { return strings.Compare(a.Path, b.Path) })
	return artifacts
}

// watchedPaths is what a watch reports and where it looks for changes.
type watchedPaths struct {
	// spec names the artifacts, each by a literal path.
	spec *server.PathsSpec
	// globDirs are the directories below which a change can alter which
	// artifacts there are, because spec was expanded from patterns there.
	globDirs []string
}

// pathsSource is where watched paths come from when that can change.
type pathsSource struct {
	specFile string
	// load reads specFile again and expands its patterns.
	load func() (watchedPaths, error)
}

// watchPaths calls report once, and then after each change that can alter what
// is reported, until ctx is cancelled: a change to an artifact's fingerprint, a
// path that now leads somewhere else, or, with a source, a change to which
// artifacts its file and patterns name. The watch runs before the first
// report, so a change made during that report is not missed.
//
// Cancelling ctx is how a watch is stopped, so it then returns nil, also when
// that cut a report short. It returns an error when the first report fails,
// and, after reporting once, when the watch cannot be set up.
func watchPaths(ctx context.Context, paths watchedPaths, source *pathsSource, report func(*server.PathsSpec) error, timing watchTiming) error {
	start := func(paths watchedPaths) (*pathsWatch, error) {
		watch, err := startPathsWatch(specArtifacts(paths.spec))
		if err != nil {
			return nil, err
		}
		if source == nil {
			return watch, nil
		}
		err = watch.watchSpecFile(source.specFile)
		if err == nil {
			err = watch.watchGlobDirs(paths.globDirs)
		}
		if err != nil {
			watch.close()
			return nil, err
		}
		return watch, nil
	}

	watch, err := start(paths)
	if err != nil {
		// Reported all the same: a watcher that is started again and again
		// while it cannot watch then still keeps the environment up to date.
		if reportErr := report(paths.spec); reportErr != nil {
			return reportErr
		}
		return err
	}
	defer watch.close()
	watch.reload = func(always bool) (bool, error) {
		next, loadedFrom := paths, ""
		if source != nil {
			loadedFrom = watch.specPathLeadsTo()
			if next, err = source.load(); err != nil {
				return false, err
			}
		}
		changed := !reflect.DeepEqual(next, paths)
		if !changed && !always {
			return false, nil
		}
		// The new paths are watched before the old ones are let go, so
		// paths that cannot be used leave the watch as it was.
		replacement, err := start(next)
		if err != nil {
			return false, err
		}
		// What was loaded, not what is there now, is what the next check has to
		// compare with to see a link that was swapped since the load began.
		replacement.specTarget = loadedFrom
		watch.replaceWith(replacement)
		paths = next
		return changed, nil
	}
	if source != nil {
		// The paths were loaded before the watch ran, so no event tells of a
		// change to them made in between.
		if _, err := watch.reload(false); err != nil {
			logger.Warn("failed to load the paths again: %v. Reporting the artifacts found before", err)
		}
	}
	if err := report(paths.spec); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	return watch.run(ctx, func() error { return report(paths.spec) }, timing)
}

// watchedArtifact is an artifact as the watch compares changes against it.
type watchedArtifact struct {
	// path is the artifact's path as it was named, absolute.
	path string
	// leadsTo is what path resolved to when that was last looked at. It is not
	// root after a symlink on path was pointed at another target, and is empty
	// while path leads nowhere.
	leadsTo string
	// root is the artifact's path, absolute and with symlinks resolved, which
	// is how the paths of its events are spelled.
	root string
	// isFile is whether the artifact is a single file rather than a directory.
	isFile  bool
	exclude []string
}

func watchedArtifacts(specs []server.ArtifactPathSpec) ([]watchedArtifact, error) {
	artifacts := make([]watchedArtifact, 0, len(specs))
	for _, spec := range specs {
		abs, err := filepath.Abs(spec.Path)
		if err != nil {
			return nil, err
		}
		root, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(root)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, watchedArtifact{path: abs, leadsTo: root, root: root, isFile: !info.IsDir(), exclude: spec.Exclude})
	}
	return artifacts, nil
}

// changeAffectsFingerprint reports whether a change to path can alter the
// fingerprint of one of artifacts. It errs towards true: a report that was not
// needed costs little, a missed one leaves the environment wrong.
func changeAffectsFingerprint(artifacts []watchedArtifact, path string) bool {
	insideAnArtifact := false
	for _, artifact := range artifacts {
		if artifact.isFile {
			if path == artifact.root {
				return true
			}
			// A file is watched through its directory, so what else changes
			// there is seen but is not the artifact.
			if isUnder(filepath.Dir(artifact.root), path) {
				insideAnArtifact = true
			}
			continue
		}
		rel, err := filepath.Rel(artifact.root, path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		insideAnArtifact = true
		if rel == "." || artifact.fingerprints(filepath.ToSlash(rel)) {
			return true
		}
	}
	return !insideAnArtifact
}

// isUnder reports whether path is dir or a path below it.
func isUnder(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// fingerprints reports whether the artifact's fingerprint covers rel, a
// slash-separated path relative to its root. The ignore file is read each time
// because the artifact can change it while it is watched.
func (a watchedArtifact) fingerprints(rel string) bool {
	ignoreRules, err := digest.IgnoreRulesInDir(a.root)
	if err != nil {
		return true
	}
	rules := append(slices.Clone(a.exclude), ignoreRules...)
	// The rules are matched against a tree holding only rel, by the matcher that
	// agrees with DirSha256, as rel may already be gone from disk.
	covered, err := digest.FilesNeedingContent([]digest.VirtualFile{{Path: rel}}, rules)
	if err != nil {
		return true
	}
	return covered[rel]
}

// pathsWatch is the changes under a set of artifacts, as one stream: a report
// covers every artifact, so which one changed does not matter.
type pathsWatch struct {
	paths     []string
	artifacts []watchedArtifact
	events    chan notify.EventInfo
	// watchNewDir starts watching a directory created under a watched path.
	watchNewDir func(dir string) error
	// specFile is the paths file the artifacts were read from, absolute and
	// with symlinks resolved, or empty when they were not read from a file.
	specFile string
	// specPath is the paths file as it was named, absolute. The file or any
	// directory above it can be a symlink.
	specPath string
	// specDir is the directory of specPath, with symlinks resolved, which is how
	// the paths of its events are spelled.
	specDir string
	// specTarget is the file specPath led to when that was last looked at. It
	// is not specFile after a link was pointed at a file that could not be
	// loaded, and is empty while specPath leads nowhere.
	specTarget string
	// globDirs are the directories, with symlinks resolved, below which a
	// change can alter which artifacts there are.
	globDirs []string
	// reload loads the paths again and watches what they now name. Unless
	// always, it leaves the watch alone when they name what they did. It
	// reports whether they name something else than before.
	reload func(always bool) (changed bool, err error)
}

// watchTarget is a directory to watch for the changes to one or more artifacts.
type watchTarget struct {
	dir string
	// recursive is whether the directories under dir are watched too.
	recursive bool
}

// watchTargets is what to watch to see the changes to artifacts, each
// directory once however many artifacts share it or however they spell it.
// A file is watched through its directory: a watch on the file itself would be
// lost when a deployment replaces the file by renaming a new one into place.
func watchTargets(artifacts []watchedArtifact) []watchTarget {
	targets := []watchTarget{}
	for _, artifact := range artifacts {
		target := watchTarget{dir: artifact.root, recursive: true}
		if artifact.isFile {
			target = watchTarget{dir: filepath.Dir(artifact.root)}
		}
		if !slices.Contains(targets, target) {
			targets = append(targets, target)
		}
	}
	return targets
}

func (t watchTarget) watch(events chan notify.EventInfo) error {
	if t.recursive {
		return watchRecursive(t.dir, events, false)
	}
	return notify.Watch(t.dir, events, notify.All)
}

// startPathsWatch watches the paths of artifacts. Changes made after it returns are seen.
func startPathsWatch(specs []server.ArtifactPathSpec) (*pathsWatch, error) {
	artifacts, err := watchedArtifacts(specs)
	if err != nil {
		return nil, fmt.Errorf("error setting up watcher: %v", err)
	}
	// notify drops an event when the channel is full. One buffered event is
	// enough to know that something changed while a report was being sent;
	// the rest of the buffer is for the directories created meanwhile, which
	// have to be seen to be watched.
	watch := &pathsWatch{artifacts: artifacts, events: make(chan notify.EventInfo, 1024)}
	watch.watchNewDir = func(dir string) error {
		return notify.Watch(dir+"/...", watch.events, notify.All)
	}
	for _, spec := range specs {
		if !slices.Contains(watch.paths, spec.Path) {
			watch.paths = append(watch.paths, spec.Path)
		}
	}
	for _, target := range watchTargets(artifacts) {
		if err := target.watch(watch.events); err != nil {
			watch.close()
			return nil, fmt.Errorf("error setting up watcher for path %s: %v", target.dir, err)
		}
	}
	return watch, nil
}

func (w *pathsWatch) close() {
	notify.Stop(w.events)
}

// watchSpecFile makes a change to the paths file one the watch sees. Like a
// file artifact, the file is watched through its directory. When the file is
// itself a symlink, the directory it was named in is watched too: a deployment
// can swap the file by pointing a link there at another target. A link further
// up is not watched: specPathRepointed finds that it was swapped.
func (w *pathsWatch) watchSpecFile(specFile string) error {
	abs, err := filepath.Abs(specFile)
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return err
	}
	specDir, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return err
	}

	dirs := []string{filepath.Dir(resolved)}
	if specDir != dirs[0] {
		dirs = append(dirs, specDir)
	}
	for _, dir := range dirs {
		if err := notify.Watch(dir, w.events, notify.All); err != nil {
			return fmt.Errorf("error setting up watcher for paths file %s: %v", specFile, err)
		}
	}
	w.specPath, w.specDir = abs, specDir
	w.specFile, w.specTarget = resolved, resolved
	return nil
}

// watchGlobDirs makes a change that can alter what a pattern matches one the
// watch sees.
func (w *pathsWatch) watchGlobDirs(dirs []string) error {
	for _, dir := range dirs {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return err
		}
		resolved, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return err
		}
		// Much of what is below a pattern's directory is not an artifact, and
		// need not be readable to tell when the pattern matches something new.
		if err := watchRecursive(resolved, w.events, true); err != nil {
			return fmt.Errorf("error setting up watcher for path %s: %v", dir, err)
		}
		w.globDirs = append(w.globDirs, resolved)
	}
	return nil
}

// matchesMayChange reports whether a change to path can alter what a pattern
// matches. A change inside an artifact cannot: the artifact is the match.
func (w *pathsWatch) matchesMayChange(path string) bool {
	if !slices.ContainsFunc(w.globDirs, func(dir string) bool { return isUnder(dir, path) }) {
		return false
	}
	return !slices.ContainsFunc(w.artifacts, func(artifact watchedArtifact) bool {
		return !artifact.isFile && path != artifact.root && isUnder(artifact.root, path)
	})
}

// specFileChanged reports whether a change to path is one to the paths file:
// to the file itself, or to a link that now leads to another file.
func (w *pathsWatch) specFileChanged(path string) bool {
	if w.specFile == "" {
		return false
	}
	if path == w.specFile || path == w.specTarget {
		return true
	}
	return isUnder(w.specDir, path) && w.specPathRepointed()
}

// specPathLeadsTo is the file the paths file's path leads to now, or empty when
// it leads nowhere.
func (w *pathsWatch) specPathLeadsTo() string {
	target, err := filepath.EvalSymlinks(w.specPath)
	if err != nil {
		return ""
	}
	return target
}

// specPathRepointed reports whether the paths file's path leads to another
// file than when it was last looked at. A new target counts once, so one that
// cannot be loaded is not tried again on every look or change near the file,
// only when the target itself changes.
func (w *pathsWatch) specPathRepointed() bool {
	if w.specPath == "" {
		return false
	}
	target := w.specPathLeadsTo()
	if target == w.specTarget {
		return false
	}
	w.specTarget = target
	if target != "" {
		// Should the reload fail, this is what sees the target being corrected.
		if err := notify.Watch(filepath.Dir(target), w.events, notify.All); err != nil {
			logger.Warn("failed to watch the paths file %s: %v", target, err)
		}
	}
	return true
}

// repointed reports whether an artifact's path leads somewhere else than when
// it was last looked at. A new target counts once, so one that cannot be
// watched is not tried again until the path leads somewhere else again.
func (w *pathsWatch) repointed() bool {
	repointed := false
	for i := range w.artifacts {
		artifact := &w.artifacts[i]
		leadsTo, err := filepath.EvalSymlinks(artifact.path)
		if err != nil {
			leadsTo = ""
		}
		if leadsTo != artifact.leadsTo {
			artifact.leadsTo = leadsTo
			repointed = true
		}
	}
	return repointed
}

// replaceWith makes w watch what next watches. The changes w had seen but
// not handled are handed over, as one of them can be a further edit to the
// paths file.
func (w *pathsWatch) replaceWith(next *pathsWatch) {
	notify.Stop(w.events)
	for len(w.events) > 0 && len(next.events) < cap(next.events) {
		next.events <- <-w.events
	}
	w.paths, w.artifacts, w.events = next.paths, next.artifacts, next.events
	w.specPath, w.specDir = next.specPath, next.specDir
	w.specFile, w.specTarget = next.specFile, next.specTarget
	w.globDirs = next.globDirs
	w.watchNewDir = next.watchNewDir
}

// affectsFingerprint reports whether a change to path can alter a fingerprint.
// A change outside every artifact is taken to, unless it is in a directory
// that is watched for another reason than what it holds being fingerprinted.
func (w *pathsWatch) affectsFingerprint(path string) bool {
	if !changeAffectsFingerprint(w.artifacts, path) {
		return false
	}
	inAnArtifact := slices.ContainsFunc(w.artifacts, func(artifact watchedArtifact) bool {
		return isUnder(artifact.root, path)
	})
	if inAnArtifact {
		return true
	}
	watchedForAnotherReason := slices.Clone(w.globDirs)
	if w.specDir != "" {
		watchedForAnotherReason = append(watchedForAnotherReason, w.specDir)
	}
	for _, file := range []string{w.specFile, w.specTarget} {
		if file != "" {
			watchedForAnotherReason = append(watchedForAnotherReason, filepath.Dir(file))
		}
	}
	return !slices.ContainsFunc(watchedForAnotherReason, func(dir string) bool { return isUnder(dir, path) })
}

// run calls report once the paths have been unchanged for timing.debounce after
// a change that can alter what is reported, until ctx is cancelled. A change to
// the paths file reloads it first. A report that fails is called again after
// the next change or after timing.retry's wait, whichever comes first.
func (w *pathsWatch) run(ctx context.Context, report func() error, timing watchTiming) error {
	watched := func() string { return strings.Join(w.paths, ", ") }
	logger.Info("watching for file changes in [%s]. Press Ctrl+C to exit...", watched())

	quiet := time.NewTimer(timing.debounce)
	quiet.Stop()
	defer quiet.Stop()
	pending := pendingChanges{timing: timing}

	// retryDue is nil, and so never ready, unless the last report failed.
	var retryDue <-chan time.Time
	failures := 0
	tryReport := func() {
		if err := report(); err != nil {
			// Cut short by the stop, which the loop below acts on.
			if ctx.Err() != nil {
				return
			}
			failures++
			wait := timing.retry.wait(failures)
			retryDue = time.After(wait)
			// Not logger.Error, which exits.
			logger.Warn("failed to report: %v. Trying again in %s or after the next change", err, wait)
			return
		}
		failures = 0
		retryDue = nil
	}

	// repointCheck is nil, and so never ready, when timing has no such check.
	var repointCheck <-chan time.Time
	if timing.repointCheck > 0 {
		ticker := time.NewTicker(timing.repointCheck)
		defer ticker.Stop()
		repointCheck = ticker.C
	}

	// reportDue is whether a change since the last report can have altered a
	// fingerprint. reloadDue is whether one can have altered which artifacts
	// there are, and reloadAlways whether it was a change to the paths file.
	// repointed is whether a path leads somewhere else than what is watched.
	reportDue, reloadDue, reloadAlways, repointed := false, false, false, false

	for {
		select {
		case event := <-w.events:
			logger.Debug("event detected: %s on %s", event.Event().String(), event.Path())

			specFileChanged := w.specFileChanged(event.Path())
			matchesMayChange := w.matchesMayChange(event.Path())
			affectsFingerprint := w.affectsFingerprint(event.Path())
			if !specFileChanged && !matchesMayChange && !affectsFingerprint {
				logger.Debug("not reporting the change to %s: it is not part of a fingerprint", event.Path())
				continue
			}
			reloadAlways = reloadAlways || specFileChanged
			reloadDue = reloadDue || specFileChanged || matchesMayChange
			// A changed paths file is reported even when it could not be
			// loaded, so that what it named before is up to date.
			reportDue = reportDue || specFileChanged || affectsFingerprint

			// github.com/rjeczalik/notify does not automatically watch new subdirs
			if event.Event() == notify.Create {
				info, err := os.Stat(event.Path())
				if err == nil && info.IsDir() {
					logger.Debug("new directory detected: %s. Adding to watcher.", event.Path())
					// The directory can be gone again already, as a temporary one
					// often is, and the report below covers whatever is left.
					if err := w.watchNewDir(event.Path()); err != nil {
						logger.Warn("failed to watch the new directory %s: %v", event.Path(), err)
					}
				}
			}

			quiet.Reset(pending.wait(time.Now()))
		case <-repointCheck:
			specPathRepointed, artifactRepointed := w.specPathRepointed(), w.repointed()
			if !specPathRepointed && !artifactRepointed {
				continue
			}
			logger.Debug("a watched path or the paths file leads somewhere else than before")
			reloadAlways = reloadAlways || specPathRepointed
			reloadDue = reloadDue || specPathRepointed
			repointed = repointed || artifactRepointed
			// Reported even when the new target cannot be watched, so that a
			// path that leads nowhere is seen as a failing report.
			reportDue = true
			quiet.Reset(pending.wait(time.Now()))
		case <-quiet.C:
			// select picks at random among ready cases, so the stop can be one.
			if ctx.Err() != nil {
				continue
			}
			if (reloadDue || repointed) && w.reload != nil {
				changed, err := w.reload(reloadAlways || repointed)
				if err != nil {
					retry := "It is tried again after the next change under a pattern's directory or to the paths file"
					switch {
					case reloadAlways:
						retry = "Save the paths file again to retry"
					case repointed && reloadDue:
						retry = "It is tried again when a watched path leads somewhere else, or after the next change under a pattern's directory or to the paths file"
					case repointed:
						retry = "It is tried again when a watched path leads somewhere else"
					}
					if repointed && !reloadDue {
						// Nothing was loaded: the same paths lead somewhere that
						// cannot be watched, most often nowhere.
						logger.Warn("failed to watch what a watched path now leads to: %v. Still watching what it led to before. %s", err, retry)
					} else {
						logger.Warn("failed to load the paths again: %v. Still reporting the artifacts found before. %s", err, retry)
					}
				} else if changed {
					logger.Info("the artifacts to report changed, now watching [%s]", watched())
					reportDue = true
				} else if repointed {
					logger.Info("a watched path leads somewhere else than before, now watching what it leads to")
				}
			}
			reloadDue, reloadAlways, repointed = false, false, false
			if !reportDue {
				continue
			}
			reportDue = false
			logger.Info("change detected in [%s], reporting", watched())
			tryReport()
		case <-retryDue:
			if ctx.Err() != nil {
				continue
			}
			logger.Info("trying the failed report again")
			tryReport()
		case <-ctx.Done():
			logger.Info("\nstopping file watcher for [%s] ...", watched())
			return nil
		}
	}
}

// watchRecursive sends the events under root, and under each directory in it,
// to events. With skipUnreadable, a directory that may not be read is logged
// and left out instead of being an error.
func watchRecursive(root string, events chan notify.EventInfo, skipUnreadable bool) error {
	err := watchTree(root, events, "/...", skipUnreadable)
	if skipUnreadable && errors.Is(err, fs.ErrPermission) {
		// Where a watch on "dir/..." reads what is below dir, it fails as a
		// whole on a directory that may not be read. Watching each directory
		// on its own is what lets that one be left out.
		return watchTree(root, events, "", true)
	}
	return err
}

// watchTree watches root and each directory in it, as path+below.
func watchTree(root string, events chan notify.EventInfo, below string, skipUnreadable bool) error {
	skip := func(path string, err error) bool {
		if !skipUnreadable || path == root || !errors.Is(err, fs.ErrPermission) {
			return false
		}
		logger.Warn("not watching %s: %v", path, err)
		return true
	}
	return filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			if skip(path, err) {
				return filepath.SkipDir
			}
			return err
		}
		if info.IsDir() {
			if err := notify.Watch(path+below, events, notify.All); err != nil {
				if skip(path, err) {
					return filepath.SkipDir
				}
				return fmt.Errorf("failed to watch %s: %w", path, err)
			}
			logger.Debug("watching: %s", path)
		}
		return nil
	})
}
