package server

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

// appsDir is a directory holding one directory per name.
func appsDir(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		require.NoError(t, os.Mkdir(filepath.Join(dir, name), 0o700))
	}
	return dir
}

func TestExpand(t *testing.T) {
	t.Run("a glob entry becomes one artifact per match, named by base name", func(t *testing.T) {
		apps := appsDir(t, "billing", "portal")
		ps := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{
			"apps": {Path: filepath.Join(apps, "*"), Exclude: []string{"logs"}},
		}}

		expansion, err := ps.Expand()

		require.NoError(t, err)
		require.Empty(t, expansion.Unmatched)
		require.Equal(t, &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{
			"billing": {Path: filepath.Join(apps, "billing"), Exclude: []string{"logs"}},
			"portal":  {Path: filepath.Join(apps, "portal"), Exclude: []string{"logs"}},
		}}, expansion.Spec)
	})

	t.Run("a literal entry is unchanged", func(t *testing.T) {
		apps := appsDir(t, "billing")
		ps := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{
			"invoicing": {Path: filepath.Join(apps, "billing"), Exclude: []string{"logs"}},
			"missing":   {Path: filepath.Join(apps, "missing")},
		}}

		expansion, err := ps.Expand()

		require.NoError(t, err)
		require.Empty(t, expansion.Unmatched)
		require.Equal(t, ps, expansion.Spec)
	})

	t.Run("an existing path with glob characters in its name is literal", func(t *testing.T) {
		apps := appsDir(t, "app[1]", "app1")
		ps := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{
			"first": {Path: filepath.Join(apps, "app[1]")},
		}}

		expansion, err := ps.Expand()

		require.NoError(t, err)
		require.Equal(t, ps, expansion.Spec)
	})

	t.Run("two globs matching the same base name fail", func(t *testing.T) {
		opt, srv := appsDir(t, "billing"), appsDir(t, "billing")
		ps := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{
			"opt": {Path: filepath.Join(opt, "*")},
			"srv": {Path: filepath.Join(srv, "*")},
		}}

		_, err := ps.Expand()

		require.ErrorContains(t, err, `artifact name "billing"`)
		require.ErrorContains(t, err, filepath.Join(opt, "billing"))
		require.ErrorContains(t, err, filepath.Join(srv, "billing"))
	})

	t.Run("a glob match with the name of a literal entry fails", func(t *testing.T) {
		apps, other := appsDir(t, "billing"), appsDir(t, "invoicing")
		ps := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{
			"apps":    {Path: filepath.Join(apps, "*")},
			"billing": {Path: filepath.Join(other, "invoicing")},
		}}

		_, err := ps.Expand()

		require.ErrorContains(t, err, `artifact name "billing"`)
	})

	t.Run("a glob without matches is unmatched, and the other entries are kept", func(t *testing.T) {
		apps, empty := appsDir(t, "billing"), appsDir(t)
		ps := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{
			"apps":  {Path: filepath.Join(apps, "*")},
			"other": {Path: filepath.Join(empty, "*")},
		}}

		expansion, err := ps.Expand()

		require.NoError(t, err)
		require.Equal(t, []string{filepath.Join(empty, "*")}, expansion.Unmatched)
		require.Equal(t, map[string]ArtifactPathSpec{"billing": {Path: filepath.Join(apps, "billing")}}, expansion.Spec.Artifacts)
	})
}

func TestExpandSkipsHiddenMatches(t *testing.T) {
	apps := appsDir(t, "billing", ".git")
	require.NoError(t, os.WriteFile(filepath.Join(apps, ".DS_Store"), nil, 0o600))

	t.Run("unless the pattern asks for them", func(t *testing.T) {
		for pattern, names := range map[string][]string{
			"*":  {"billing"},
			".*": {".DS_Store", ".git"},
		} {
			ps := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{"apps": {Path: filepath.Join(apps, pattern)}}}

			expansion, err := ps.Expand()

			require.NoError(t, err)
			require.ElementsMatch(t, names, slices.Collect(maps.Keys(expansion.Spec.Artifacts)), pattern)
		}
	})

	t.Run("in any part of the path", func(t *testing.T) {
		dir := t.TempDir()
		for _, app := range []string{"billing/app", ".cache/app", ".snapshots/old/app", "portal/.old/app"} {
			require.NoError(t, os.MkdirAll(filepath.Join(dir, filepath.FromSlash(app)), 0o700))
		}
		for pattern, paths := range map[string][]string{
			"*/app":    {"billing/app"},
			".*/app":   {".cache/app"},
			"**/app":   {"billing/app"},
			"*/.*/app": {"portal/.old/app"},
			"*/.old/*": {"portal/.old/app"},
			".cache/*": {".cache/app"},
		} {
			ps := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{"apps": {Path: filepath.Join(dir, filepath.FromSlash(pattern))}}}

			expansion, err := ps.Expand()

			require.NoError(t, err, pattern)
			matched := []string{}
			for _, artifact := range expansion.Spec.Artifacts {
				rel, err := filepath.Rel(dir, artifact.Path)
				require.NoError(t, err)
				matched = append(matched, filepath.ToSlash(rel))
			}
			require.ElementsMatch(t, paths, matched, pattern)
		}
	})

	t.Run("and lists what it skipped", func(t *testing.T) {
		ps := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{"apps": {Path: filepath.Join(apps, "*")}}}

		expansion, err := ps.Expand()

		require.NoError(t, err)
		require.ElementsMatch(t, []string{filepath.Join(apps, ".git"), filepath.Join(apps, ".DS_Store")}, expansion.SkippedHidden)
	})

	t.Run("a pattern matching only hidden paths is unmatched", func(t *testing.T) {
		hidden := appsDir(t, ".cache")
		ps := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{"apps": {Path: filepath.Join(hidden, "*")}}}

		expansion, err := ps.Expand()

		require.NoError(t, err)
		require.Equal(t, []string{filepath.Join(hidden, "*")}, expansion.Unmatched)
	})
}

func TestExpandGivesTheDirectoryEachPatternIsExpandedUnder(t *testing.T) {
	apps := appsDir(t, "billing")
	t.Chdir(apps)
	ps := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{
		"apps":      {Path: filepath.Join(apps, "*")},
		"prefixed":  {Path: filepath.Join(apps, "app-*")},
		"nested":    {Path: filepath.Join(apps, "billing", "*", "current")},
		"recursive": {Path: filepath.Join(apps, "billing", "**", "current")},
		"relative":  {Path: "app-*"},
		"literal":   {Path: filepath.Join(apps, "billing")},
	}}

	expansion, err := ps.Expand()

	require.NoError(t, err)
	require.Equal(t, []string{".", apps, filepath.Join(apps, "billing")}, expansion.GlobDirs)
}
