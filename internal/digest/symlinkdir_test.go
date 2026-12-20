package digest

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/kosli-dev/cli/internal/logger"
	"github.com/stretchr/testify/require"
)

func TestDirSha256OfASymlinkIsThatOfTheDirectoryItLeadsTo(t *testing.T) {
	log := logger.NewLogger(io.Discard, io.Discard, false)
	dir := t.TempDir()
	release := filepath.Join(dir, "v1")
	require.NoError(t, os.MkdirAll(filepath.Join(release, "logs"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(release, "app"), []byte("v1"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(release, "logs", "app.log"), []byte("started"), 0o600))
	current := filepath.Join(dir, "current")
	require.NoError(t, os.Symlink(release, current))

	for _, exclude := range [][]string{nil, {"logs"}} {
		direct, err := DirSha256(release, exclude, log)
		require.NoError(t, err)
		throughLink, err := DirSha256(current, exclude, log)
		require.NoError(t, err)
		require.Equal(t, direct, throughLink, "exclude %v", exclude)
		// With a trailing slash the link was always followed.
		withSlash, err := DirSha256(current+string(filepath.Separator), exclude, log)
		require.NoError(t, err)
		require.Equal(t, direct, withSlash, "exclude %v", exclude)
	}

	all, err := DirSha256(current, nil, log)
	require.NoError(t, err)
	withoutLogs, err := DirSha256(current, []string{"logs"}, log)
	require.NoError(t, err)
	require.NotEqual(t, all, withoutLogs)
}
