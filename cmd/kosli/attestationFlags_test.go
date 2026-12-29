package main

import (
	"errors"
	"io"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

// commandsWithFlag returns the command paths, without "kosli", of the runnable
// commands under cmd that have the flag.
func commandsWithFlag(cmd *cobra.Command, flag string) []string {
	paths := []string{}
	if cmd.Runnable() && cmd.Flags().Lookup(flag) != nil {
		paths = append(paths, cmd.CommandPath()[len(cmd.Root().Name())+1:])
	}
	for _, sub := range cmd.Commands() {
		paths = append(paths, commandsWithFlag(sub, flag)...)
	}
	return paths
}

func TestAttestCommandsRefuseUnknownRedactedCommitInfo(t *testing.T) {
	root, err := newRootCmd(io.Discard, io.Discard, nil)
	require.NoError(t, err)
	attest, _, err := root.Find([]string{"attest"})
	require.NoError(t, err)

	commands := commandsWithFlag(attest, "redact-commit-info")
	require.Contains(t, commands, "attest sonar")

	tests := []cmdTestCase{}
	for _, command := range commands {
		tests = append(tests, cmdTestCase{
			wantError: true,
			name:      command,
			cmd:       command + " --redact-commit-info author,bogus --org acme --api-token test-token",
			golden:    "Error: bogus is not an allowed value for --redact-commit-info\n",
		})
	}
	runTestCmd(t, tests)
}

func TestAddAttestationFlagsChecksTheSharedFlagsBeforeTheCommandsOwn(t *testing.T) {
	errOwn := errors.New("own check failed")

	for _, tc := range []struct {
		name    string
		redact  string
		own     error
		noOwn   bool
		wantErr string
		wantOwn bool
	}{
		{name: "a refused shared flag stops the command's own checks", redact: "bogus", wantErr: "bogus is not an allowed value for --redact-commit-info"},
		{name: "the command's own checks follow", redact: "author", own: errOwn, wantErr: errOwn.Error(), wantOwn: true},
		{name: "both pass", redact: "author,message,branch", wantOwn: true},
		{name: "a command with no checks of its own", redact: "bogus", noOwn: true, wantErr: "bogus is not an allowed value for --redact-commit-info"},
		{name: "a command with no checks of its own passes", redact: "author", noOwn: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ownRan := false
			cmd := &cobra.Command{Use: "probe"}
			if !tc.noOwn {
				cmd.PreRunE = func(*cobra.Command, []string) error {
					ownRan = true
					return tc.own
				}
			}
			o := &CommonAttestationOptions{fingerprintOptions: &fingerprintOptions{}}
			addAttestationFlags(cmd, o, &CommonAttestationPayload{}, "")
			require.NoError(t, cmd.Flags().Set("redact-commit-info", tc.redact))

			err := cmd.PreRunE(cmd, nil)

			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.EqualError(t, err, tc.wantErr)
			}
			require.Equal(t, tc.wantOwn, ownRan)
		})
	}
}
