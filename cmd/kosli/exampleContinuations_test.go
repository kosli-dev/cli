package main

import (
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/kosli-dev/cli/internal/docgen"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

var flagLine = regexp.MustCompile(`^\s+--?\w`)

func requireJoinedLines(t *testing.T, text string) {
	t.Helper()
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		next := ""
		if i+1 < len(lines) {
			next = lines[i+1]
		}
		require.False(t, strings.HasSuffix(strings.TrimRight(line, " \t"), `\`) && !strings.HasSuffix(line, `\`),
			"whitespace after the continuation in %q", line)
		if strings.HasSuffix(line, `\`) {
			next = strings.TrimSpace(next)
			require.False(t, next == "" || strings.HasPrefix(next, "```") || strings.HasPrefix(next, "#") || strings.HasPrefix(next, "kosli "),
				"no argument follows the continuation in %q", line)
		} else {
			require.False(t, flagLine.MatchString(next), "%q needs a continuation before %q", line, next)
		}
	}
}

func TestExamplesHaveValidLineContinuations(t *testing.T) {
	root, err := newRootCmd(io.Discard, io.Discard, nil)
	require.NoError(t, err)

	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		if strings.TrimSpace(cmd.Example) != "" {
			t.Run(cmd.CommandPath(), func(t *testing.T) {
				requireJoinedLines(t, cmd.Example)
				requireJoinedLines(t, docgen.MintlifyFormatter{}.ExampleUseCases(cmd.CommandPath(), cmd.Example))
			})
		}
		for _, sub := range cmd.Commands() {
			walk(sub)
		}
	}
	walk(root)
}

// The generator leaves out "--trail " lines, which would hide the flag these examples are about.
func TestExamplesAboutATrailShowTheTrailFlag(t *testing.T) {
	for _, tt := range []struct {
		name string
		cmd  *cobra.Command
		want int
	}{
		{"kosli get artifact", newGetArtifactCmd(io.Discard), 2},
		{"kosli get attestation", newGetAttestationCmd(io.Discard), 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rendered := docgen.MintlifyFormatter{}.ExampleUseCases(tt.name, tt.cmd.Example)
			require.Equal(t, tt.want, strings.Count(rendered, "--trail=trailName"))
		})
	}
}
