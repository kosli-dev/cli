package main

import (
	"io"
	"strings"
	"testing"

	"github.com/kosli-dev/cli/internal/docgen"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

// snapshotHelpCommand finds a snapshot subcommand through the root command,
// which is what sets up the globals the command constructors read.
func snapshotHelpCommand(t *testing.T, name string) *cobra.Command {
	t.Helper()
	root, err := newRootCmd(io.Discard, io.Discard, nil)
	require.NoError(t, err)
	cmd, _, err := root.Find([]string{"snapshot", name})
	require.NoError(t, err)
	require.Equal(t, name, cmd.Name())
	return cmd
}

var snapshotPathCommandNames = []string{"path", "paths"}

func TestSnapshotPathCommandsDescribeHowWatchRuns(t *testing.T) {
	for _, name := range snapshotPathCommandNames {
		t.Run(name, func(t *testing.T) {
			cmd := snapshotHelpCommand(t, name)
			require.Contains(t, cmd.Long, "runs in the foreground and blocks until interrupted")
			require.Contains(t, cmd.Long, "does not start a background process")
			require.Contains(t, cmd.Long, "Each invocation is independent")
			require.Contains(t, cmd.Long, "does not survive a reboot")
			require.Contains(t, cmd.Long, "process supervisor")
		})
	}
}

func TestSnapshotPathCommandsSayOnlyDirectoriesAreWatched(t *testing.T) {
	for _, name := range snapshotPathCommandNames {
		t.Run(name, func(t *testing.T) {
			cmd := snapshotHelpCommand(t, name)
			require.Contains(t, cmd.Long, "Only directories are watched")
		})
	}
}

func TestSnapshotPathCommandsSayWhatAFailedReportDoes(t *testing.T) {
	t.Run("path", func(t *testing.T) {
		long := snapshotHelpCommand(t, "path").Long
		require.Contains(t, long, "A failed report ends the command with an error")
	})
	t.Run("paths", func(t *testing.T) {
		long := snapshotHelpCommand(t, "paths").Long
		require.Contains(t, long, "A failed report stops the watcher of the path that changed")
		require.Contains(t, long, "exits without an error once no watcher is left")
	})
}

func TestSnapshotPathsSaysAChangeReportsAllArtifacts(t *testing.T) {
	require.Contains(t, snapshotHelpCommand(t, "paths").Long, "reports all artifacts in the paths file")
}

func TestSnapshotPathsDescribesWhenThePathsFileIsRead(t *testing.T) {
	require.Contains(t, snapshotHelpCommand(t, "paths").Long, "The paths file is read once at startup")
}

func TestSnapshotPathCommandsSayWhereGlobsApply(t *testing.T) {
	t.Run("path", func(t *testing.T) {
		long := snapshotHelpCommand(t, "path").Long
		require.Contains(t, long, "^--path^ is a literal path")
		require.Contains(t, long, "glob pattern syntax supported by ^--exclude^")
	})
	t.Run("paths", func(t *testing.T) {
		long := snapshotHelpCommand(t, "paths").Long
		require.Contains(t, long, "^path^ is a literal path")
		require.Contains(t, long, "glob pattern syntax supported by ^exclude^")
	})
}

func TestSnapshotPathCommandsShowASystemdUnit(t *testing.T) {
	for _, name := range snapshotPathCommandNames {
		t.Run(name, func(t *testing.T) {
			cmd := snapshotHelpCommand(t, name)
			rendered := docgen.MintlifyFormatter{}.ExampleUseCases(cmd.CommandPath(), cmd.Example)
			_, unit, found := strings.Cut(rendered, "systemd")
			require.True(t, found, "no systemd example")
			unit, _, _ = strings.Cut(unit, "</Accordion>")
			for _, part := range []string{"[Unit]", "[Service]", "ExecStart=", "--watch", "Restart=always", "[Install]"} {
				require.Contains(t, unit, part)
			}
		})
	}
}
