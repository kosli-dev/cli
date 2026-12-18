package server

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yargevad/filepathx"
)

// isGlob reports whether path is a glob pattern to expand. A path that exists
// as it is written is not, whatever characters its name holds, so that a spec
// written before patterns were expanded still names what it named.
func isGlob(path string) bool {
	if !strings.ContainsAny(path, "*?[") {
		return false
	}
	_, err := os.Lstat(path)
	return err != nil
}

// Expand returns the spec with each glob entry replaced by one artifact per
// match, named after the base name of the match and with the entry's
// exclusions. Entries with a literal path are kept as they are.
//
// unmatched lists the patterns that matched nothing, which the caller may or
// may not accept. Two artifacts with one name are an error.
func (ps *PathsSpec) Expand() (expanded *PathsSpec, unmatched []string, err error) {
	expanded = &PathsSpec{Version: ps.Version, Artifacts: map[string]ArtifactPathSpec{}}
	add := func(name string, artifact ArtifactPathSpec) error {
		if existing, taken := expanded.Artifacts[name]; taken {
			return fmt.Errorf("artifact name %q is given to both %s and %s", name, existing.Path, artifact.Path)
		}
		expanded.Artifacts[name] = artifact
		return nil
	}

	for _, name := range slices.Sorted(maps.Keys(ps.Artifacts)) {
		entry := ps.Artifacts[name]
		if !isGlob(entry.Path) {
			if err := add(name, entry); err != nil {
				return nil, nil, err
			}
			continue
		}
		matches, err := filepathx.Glob(entry.Path)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to expand path %s of [%s]: %v", entry.Path, name, err)
		}
		if len(matches) == 0 {
			unmatched = append(unmatched, entry.Path)
		}
		for _, match := range matches {
			if err := add(filepath.Base(match), ArtifactPathSpec{Path: match, Exclude: entry.Exclude}); err != nil {
				return nil, nil, err
			}
		}
	}
	return expanded, unmatched, nil
}

// GlobDirs lists, for the glob entries, the directory each pattern is expanded
// under: the part of its path before the first pattern. What a pattern matches
// can only change through a change below that directory.
func (ps *PathsSpec) GlobDirs() []string {
	dirs := []string{}
	for _, entry := range ps.Artifacts {
		if !isGlob(entry.Path) {
			continue
		}
		dir := entry.Path
		for strings.ContainsAny(dir, "*?[") {
			dir = filepath.Dir(dir)
		}
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	slices.Sort(dirs)
	return dirs
}
