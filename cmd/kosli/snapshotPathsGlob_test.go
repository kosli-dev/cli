package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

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

	if err := o.runUntil(reporter, []string{"prod"}, nil); err != nil {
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
			paths, err := loadPaths("testdata/paths-files/glob-pathsfile."+format, false)

			require.NoError(t, err)
			require.Equal(t, map[string]server.ArtifactPathSpec{
				"billing": {Path: "testdata/paths-files/apps/billing", Exclude: []string{"logs/*"}},
				"portal":  {Path: "testdata/paths-files/apps/portal", Exclude: []string{"logs/*"}},
			}, paths.spec.Artifacts)
		})
	}
}
