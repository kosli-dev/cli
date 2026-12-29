package main

import (
	"errors"
	"io"
	"strings"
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

func TestAttestationFlagsAreCheckedBeforeTheCommandsOwnChecks(t *testing.T) {
	const usage = "\nUsage: probe [flags]"
	fingerprint := strings.Repeat("a", 64)

	for _, tc := range []struct {
		name    string
		noOrg   bool
		args    []string
		wantErr string
	}{
		{name: "no artifact"},
		{name: "a fingerprint", args: []string{"--fingerprint", fingerprint}},
		{name: "an artifact and its type", args: []string{"file1", "--artifact-type", "file"}},
		{name: "allowed redactions", args: []string{"--redact-commit-info", "author,message,branch"}},
		{
			name:    "two artifacts",
			args:    []string{"file1", "file2"},
			wantErr: "accepts at most 1 arg(s), received 2 [file1 file2]",
		},
		{
			name:    "no org",
			noOrg:   true,
			wantErr: "--org is not set" + usage,
		},
		{
			name:    "both a fingerprint and an artifact type",
			args:    []string{"file1", "--fingerprint", fingerprint, "--artifact-type", "file"},
			wantErr: "only one of --fingerprint, --artifact-type is allowed",
		},
		{
			name:    "an unknown redaction",
			args:    []string{"--redact-commit-info", "author,bogus"},
			wantErr: "bogus is not an allowed value for --redact-commit-info",
		},
		{
			name:    "an artifact type without an artifact",
			args:    []string{"--artifact-type", "file"},
			wantErr: "artifact name argument is required when --artifact-type is set" + usage,
		},
		{
			name:    "an artifact without its type",
			args:    []string{"file1"},
			wantErr: "--artifact-type or --fingerprint must be specified when artifact name ('file1') argument is supplied." + usage,
		},
		{
			name:    "a malformed fingerprint",
			args:    []string{"--fingerprint", "xxxx"},
			wantErr: "xxxx is not a valid SHA256 fingerprint. It should match the pattern ^([a-f0-9]{64})$" + usage,
		},
		{
			name:    "registry credentials for a file",
			args:    []string{"file1", "--artifact-type", "file", "--registry-username", "user", "--registry-password", "test"},
			wantErr: "--registry-username and --registry-password are only applicable when --artifact-type is 'docker' or 'oci'" + usage,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previous := global
			t.Cleanup(func() { global = previous })
			global = &GlobalOpts{Org: "acme", ApiToken: "test-token"}
			if tc.noOrg {
				global.Org = ""
			}

			errOwn := errors.New("own check failed")
			ownRan := false
			withOwn := &cobra.Command{Use: "probe", PreRunE: func(*cobra.Command, []string) error {
				ownRan = true
				return errOwn
			}}
			withoutOwn := &cobra.Command{Use: "probe"}

			if tc.wantErr != "" {
				require.EqualError(t, preRunAttestation(t, withOwn, tc.args), tc.wantErr)
				require.False(t, ownRan, "the command's own checks must not run")
				require.EqualError(t, preRunAttestation(t, withoutOwn, tc.args), tc.wantErr)
				return
			}
			require.ErrorIs(t, preRunAttestation(t, withOwn, tc.args), errOwn)
			require.NoError(t, preRunAttestation(t, withoutOwn, tc.args))
		})
	}
}

// preRunAttestation adds the attestation flags to cmd, parses args and returns
// what the checks before the run say.
func preRunAttestation(t *testing.T, cmd *cobra.Command, args []string) error {
	t.Helper()
	o := &CommonAttestationOptions{fingerprintOptions: &fingerprintOptions{}}
	addAttestationFlags(cmd, o, &CommonAttestationPayload{}, "")
	require.NoError(t, cmd.ParseFlags(args))
	return cmd.PreRunE(cmd, cmd.Flags().Args())
}
