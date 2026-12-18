package server

import (
	"os"
	"path/filepath"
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

		expanded, unmatched, err := ps.Expand()

		require.NoError(t, err)
		require.Empty(t, unmatched)
		require.Equal(t, &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{
			"billing": {Path: filepath.Join(apps, "billing"), Exclude: []string{"logs"}},
			"portal":  {Path: filepath.Join(apps, "portal"), Exclude: []string{"logs"}},
		}}, expanded)
	})

	t.Run("a literal entry is unchanged", func(t *testing.T) {
		apps := appsDir(t, "billing")
		ps := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{
			"invoicing": {Path: filepath.Join(apps, "billing"), Exclude: []string{"logs"}},
			"missing":   {Path: filepath.Join(apps, "missing")},
		}}

		expanded, unmatched, err := ps.Expand()

		require.NoError(t, err)
		require.Empty(t, unmatched)
		require.Equal(t, ps, expanded)
	})

	t.Run("an existing path with glob characters in its name is literal", func(t *testing.T) {
		apps := appsDir(t, "app[1]", "app1")
		ps := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{
			"first": {Path: filepath.Join(apps, "app[1]")},
		}}

		expanded, _, err := ps.Expand()

		require.NoError(t, err)
		require.Equal(t, ps, expanded)
	})

	t.Run("two globs matching the same base name fail", func(t *testing.T) {
		opt, srv := appsDir(t, "billing"), appsDir(t, "billing")
		ps := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{
			"opt": {Path: filepath.Join(opt, "*")},
			"srv": {Path: filepath.Join(srv, "*")},
		}}

		_, _, err := ps.Expand()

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

		_, _, err := ps.Expand()

		require.ErrorContains(t, err, `artifact name "billing"`)
	})

	t.Run("a glob without matches is unmatched, and the other entries are kept", func(t *testing.T) {
		apps, empty := appsDir(t, "billing"), appsDir(t)
		ps := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{
			"apps":  {Path: filepath.Join(apps, "*")},
			"other": {Path: filepath.Join(empty, "*")},
		}}

		expanded, unmatched, err := ps.Expand()

		require.NoError(t, err)
		require.Equal(t, []string{filepath.Join(empty, "*")}, unmatched)
		require.Equal(t, map[string]ArtifactPathSpec{"billing": {Path: filepath.Join(apps, "billing")}}, expanded.Artifacts)
	})
}

func TestGlobDirs(t *testing.T) {
	apps := appsDir(t, "billing")
	ps := &PathsSpec{Version: 1, Artifacts: map[string]ArtifactPathSpec{
		"apps":     {Path: filepath.Join(apps, "*")},
		"prefixed": {Path: filepath.Join(apps, "app-*")},
		"nested":   {Path: filepath.Join(apps, "billing", "*", "current")},
		"literal":  {Path: filepath.Join(apps, "billing")},
	}}

	require.Equal(t, []string{apps, filepath.Join(apps, "billing")}, ps.GlobDirs())
}
