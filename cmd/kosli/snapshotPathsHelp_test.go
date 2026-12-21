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
			require.Contains(t, cmd.Long, "runs in the foreground and blocks until it is stopped with Ctrl+C or SIGTERM")
			require.Contains(t, cmd.Long, "does not start a background process")
			require.Contains(t, cmd.Long, "Each invocation is independent")
			require.Contains(t, cmd.Long, "does not survive a reboot")
			require.Contains(t, cmd.Long, "process supervisor")
		})
	}
}

func TestSnapshotPathCommandsDoNotLimitWatchingToDirectories(t *testing.T) {
	for _, name := range snapshotPathCommandNames {
		t.Run(name, func(t *testing.T) {
			require.NotContains(t, snapshotHelpCommand(t, name).Long, "Only directories are watched")
		})
	}
}

func TestSnapshotPathCommandsSayWhatAFailedReportDoes(t *testing.T) {
	for _, name := range snapshotPathCommandNames {
		t.Run(name, func(t *testing.T) {
			long := snapshotHelpCommand(t, name).Long
			require.Contains(t, long, "A failed report is logged and tried again")
			require.Contains(t, long, "The watcher keeps running")
			require.Contains(t, long, "If the first report fails, the command exits with an error before it starts watching")
			require.NotContains(t, long, "ends the command with an error")
		})
	}
}

func TestSnapshotPathCommandsDescribeTheQuietWindow(t *testing.T) {
	for _, name := range snapshotPathCommandNames {
		t.Run(name, func(t *testing.T) {
			long := snapshotHelpCommand(t, name).Long
			require.Contains(t, long, "once nothing has changed for the time set by ^--watch-debounce^")
			require.NotContains(t, long, "again every time something changes")
		})
	}
}

func TestSnapshotPathCommandsSayChangesThatDoNotStopAreStillReported(t *testing.T) {
	for _, name := range snapshotPathCommandNames {
		t.Run(name, func(t *testing.T) {
			require.Contains(t, snapshotHelpCommand(t, name).Long, "If the changes do not stop, a report is sent anyway once the first of them is ten times that old")
		})
	}
}

func TestSnapshotPathCommandsSayExcludedChangesAreNotReported(t *testing.T) {
	for _, name := range snapshotPathCommandNames {
		t.Run(name, func(t *testing.T) {
			require.Contains(t, snapshotHelpCommand(t, name).Long, "A change to a path that is left out of the fingerprint does not trigger a report")
		})
	}
}

func TestSnapshotPathCommandsSayARepointedSymlinkIsFollowed(t *testing.T) {
	for _, name := range snapshotPathCommandNames {
		t.Run(name, func(t *testing.T) {
			long := snapshotHelpCommand(t, name).Long
			require.Contains(t, long, "a symbolic link is followed when the link is pointed at another target")
			require.NotContains(t, long, "resolved once")
		})
	}
}

func TestSnapshotPathsSaysAChangeReportsAllArtifacts(t *testing.T) {
	require.Contains(t, snapshotHelpCommand(t, "paths").Long, "reports all artifacts in the paths file")
}

func TestSnapshotPathsDescribesWhenThePathsFileIsRead(t *testing.T) {
	long := snapshotHelpCommand(t, "paths").Long
	require.Contains(t, long, "A change to the paths file is picked up without a restart")
	require.Contains(t, long, "the artifacts of the last valid paths file are still reported")
	require.NotContains(t, long, "read once at startup")
}

func TestSnapshotPathCommandsSayWhereGlobsApply(t *testing.T) {
	t.Run("path", func(t *testing.T) {
		long := snapshotHelpCommand(t, "path").Long
		require.Contains(t, long, "^--path^ is a literal path")
		require.Contains(t, long, "glob pattern syntax supported by ^--exclude^")
	})
	t.Run("paths", func(t *testing.T) {
		long := snapshotHelpCommand(t, "paths").Long
		require.NotContains(t, long, "glob patterns in it are not expanded")
		require.Contains(t, long, "^path^ is a literal path or a glob pattern")
		require.Contains(t, long, "Each match of a pattern is reported as its own artifact, named after the base name of the match")
		require.Contains(t, long, "Two artifacts with the same name are an error")
		require.Contains(t, long, "A pattern that matches nothing is an error")
		require.Contains(t, long, "path: /opt/apps/*")
		require.Contains(t, long, "such as ^/opt/*/current^, is not supported")
		require.Contains(t, long, "A pattern matches a hidden path only when it names the leading dot")
		require.Contains(t, long, "glob pattern syntax supported by ^path^ and ^exclude^")
	})
}

func TestSnapshotPathsSaysHowWatchFollowsGlobMatches(t *testing.T) {
	long := snapshotHelpCommand(t, "paths").Long
	require.Contains(t, long, "A new match of a glob pattern is reported and watched")
	require.Contains(t, long, "a pattern that matches nothing is a warning")
	require.Contains(t, long, "The directory the pattern is expanded under has to exist")
	require.Contains(t, long, "is watched with everything below it")
	require.Contains(t, long, "If that directory is removed while watching")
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
