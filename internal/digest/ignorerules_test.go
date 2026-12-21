package digest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIgnoreRulesInDir(t *testing.T) {
	t.Run("returns the rules of the directory's ignore file", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, IgnoreFileName), []byte("logs\n# a comment\n\n*.tmp\n"), 0o600))

		rules, err := IgnoreRulesInDir(dir)

		require.NoError(t, err)
		require.Equal(t, []string{"logs", "*.tmp"}, rules)
	})

	t.Run("returns no rules for a directory without an ignore file", func(t *testing.T) {
		rules, err := IgnoreRulesInDir(t.TempDir())

		require.NoError(t, err)
		require.Empty(t, rules)
	})
}
