package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/kosli-dev/cli/internal/docgen"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func snapshotPathHelpCommands() []*cobra.Command {
	out := &bytes.Buffer{}
	return []*cobra.Command{newSnapshotPathCmd(out), newSnapshotPathsCmd(out)}
}

func TestSnapshotPathCommandsDescribeHowWatchRuns(t *testing.T) {
	for _, cmd := range snapshotPathHelpCommands() {
		t.Run(cmd.Name(), func(t *testing.T) {
			require.Contains(t, cmd.Long, "runs in the foreground and blocks until interrupted")
			require.Contains(t, cmd.Long, "does not start a background process")
			require.Contains(t, cmd.Long, "Each invocation is independent")
			require.Contains(t, cmd.Long, "does not survive a reboot")
			require.Contains(t, cmd.Long, "process supervisor")
		})
	}
}

func TestSnapshotPathsDescribesWhenThePathsFileIsRead(t *testing.T) {
	require.Contains(t, newSnapshotPathsCmd(&bytes.Buffer{}).Long, "The paths file is read once at startup")
}

func TestSnapshotPathCommandsSayWhereGlobsApply(t *testing.T) {
	t.Run("path", func(t *testing.T) {
		long := newSnapshotPathCmd(&bytes.Buffer{}).Long
		require.Contains(t, long, "^--path^ is a literal path")
		require.Contains(t, long, "glob pattern syntax supported by ^--exclude^")
	})
	t.Run("paths", func(t *testing.T) {
		long := newSnapshotPathsCmd(&bytes.Buffer{}).Long
		require.Contains(t, long, "^path^ is a literal path")
		require.Contains(t, long, "glob pattern syntax supported by ^exclude^")
	})
}

func TestSnapshotPathCommandsShowASystemdUnit(t *testing.T) {
	for _, cmd := range snapshotPathHelpCommands() {
		t.Run(cmd.Name(), func(t *testing.T) {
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
