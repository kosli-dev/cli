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

// Expansion is a paths spec with its glob patterns expanded.
type Expansion struct {
	// Spec names every artifact by a literal path.
	Spec *PathsSpec
	// Unmatched lists the patterns that matched nothing.
	Unmatched []string
	// SkippedHidden lists the hidden paths that a pattern matched but did not
	// ask for, and that are left out for that reason.
	SkippedHidden []string
	// GlobDirs lists the directory each pattern is expanded under: the part of
	// its path before the first pattern character. What a pattern matches can
	// only change through a change below that directory.
	GlobDirs []string
}

// Expand replaces each glob entry of the spec by one artifact per match, named
// after the base name of the match and with the entry's exclusions. Entries
// with a literal path are kept as they are.
//
// As in a shell, a pattern matches a hidden file or directory only when it
// names the leading dot, so that /opt/apps/* does not report /opt/apps/.git,
// nor /opt/*/app anything in /opt/.cache. A pattern that
// matches nothing is listed as unmatched, which the caller may or may not
// accept. Two artifacts with one name are an error.
func (ps *PathsSpec) Expand() (*Expansion, error) {
	expansion := &Expansion{
		Spec:     &PathsSpec{Version: ps.Version, Artifacts: map[string]ArtifactPathSpec{}},
		GlobDirs: []string{},
	}
	add := func(name string, artifact ArtifactPathSpec) error {
		if existing, taken := expansion.Spec.Artifacts[name]; taken {
			return fmt.Errorf("artifact name %q is given to both %s and %s", name, existing.Path, artifact.Path)
		}
		expansion.Spec.Artifacts[name] = artifact
		return nil
	}

	for _, name := range slices.Sorted(maps.Keys(ps.Artifacts)) {
		entry := ps.Artifacts[name]
		if !isGlob(entry.Path) {
			if err := add(name, entry); err != nil {
				return nil, err
			}
			continue
		}
		if dir := globDir(entry.Path); !slices.Contains(expansion.GlobDirs, dir) {
			expansion.GlobDirs = append(expansion.GlobDirs, dir)
		}
		matches, err := filepathx.Glob(entry.Path)
		if err != nil {
			return nil, fmt.Errorf("failed to expand path %s of [%s]: %v", entry.Path, name, err)
		}
		matches = slices.DeleteFunc(matches, func(match string) bool {
			if !hiddenUnasked(entry.Path, match) {
				return false
			}
			expansion.SkippedHidden = append(expansion.SkippedHidden, match)
			return true
		})
		if len(matches) == 0 {
			expansion.Unmatched = append(expansion.Unmatched, entry.Path)
		}
		for _, match := range matches {
			if err := add(filepath.Base(match), ArtifactPathSpec{Path: match, Exclude: entry.Exclude}); err != nil {
				return nil, err
			}
		}
	}
	slices.Sort(expansion.GlobDirs)
	return expansion, nil
}

// globDir is the part of pattern before its first pattern character.
func globDir(pattern string) string {
	dir := pattern
	for strings.ContainsAny(dir, "*?[") {
		dir = filepath.Dir(dir)
	}
	return dir
}

// hiddenUnasked reports whether match is, or is inside, a hidden file or
// directory that pattern does not ask for by naming the leading dot. Only the
// part below the pattern's directory counts: what is above it was written out.
func hiddenUnasked(pattern, match string) bool {
	dir := filepath.Clean(globDir(pattern))
	below := func(path string) []string {
		rel, err := filepath.Rel(dir, filepath.Clean(path))
		if err != nil {
			rel = path
		}
		return strings.Split(rel, string(filepath.Separator))
	}
	hidden := func(part string) bool {
		return strings.HasPrefix(part, ".") && part != "." && part != ".."
	}
	patternParts, matchParts := below(pattern), below(match)

	if !slices.Contains(patternParts, "**") && len(patternParts) == len(matchParts) {
		for i, part := range matchParts {
			if hidden(part) && !hidden(patternParts[i]) {
				return true
			}
		}
		return false
	}
	// "**" stands for any number of directories, so the parts do not line up.
	return slices.ContainsFunc(matchParts, hidden) && !slices.ContainsFunc(patternParts, hidden)
}
