package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"testing"

	"github.com/kosli-dev/cli/internal/version"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// Define the suite, and absorb the built-in basic suite
// functionality from testify - including a T() method which
// returns the current testing context
type RootCommandTestSuite struct {
	suite.Suite
}

// TestFindUnknownCommand locks in the fix for issue #1043: an unrecognized
// command token must be reported (so the process exits non-zero) while genuine
// group commands invoked with no leftover positional keep resolving cleanly.
func (suite *RootCommandTestSuite) TestFindUnknownCommand() {
	cases := []struct {
		name    string
		args    []string
		wantErr bool
	}{
		{name: "unknown top-level command", args: []string{"garbage"}, wantErr: true},
		{name: "unknown command with trailing args", args: []string{"garbage", "list", "flows"}, wantErr: true},
		{name: "unknown subcommand of a group", args: []string{"list", "garbage"}, wantErr: true},
		{name: "group command with no leftover is fine", args: []string{"list"}, wantErr: false},
		{name: "runnable leaf command is fine", args: []string{"version"}, wantErr: false},
		{name: "no args is fine", args: []string{}, wantErr: false},
		{name: "unknown flag defers to cobra", args: []string{"--badflag", "list", "flows"}, wantErr: false},
		// A space-form bool flag on a group command must be normalized the same
		// way innerMain normalizes it, otherwise its value ("false") is mistaken
		// for a leftover positional and wrongly reported as an unknown command.
		{name: "space-form bool flag on a group command is fine", args: []string{"list", "--debug", "false"}, wantErr: false},
	}
	for _, tc := range cases {
		suite.Run(tc.name, func() {
			err := findUnknownCommand(tc.args)
			if tc.wantErr {
				suite.Require().Error(err)
				suite.Contains(err.Error(), "unknown command:")
				suite.Contains(err.Error(), "available subcommands are:")
			} else {
				suite.Require().NoError(err)
			}
		})
	}
}

// TestInnerMainPreservesGlobalAfterProbe guards the regression the unknown-command
// probe could introduce: findUnknownCommand builds a throwaway command tree via
// newRootCmd, which reassigns the package-level `global`. If it is not restored,
// the real command's persistent-flag pointers are orphaned and every global.*
// read (ApiToken, Host, ...) sees the throwaway struct's defaults instead of the
// user's flag values. Drive a successful real command with global flags through
// innerMain (which the golden harness bypasses) and assert the values survive.
func (suite *RootCommandTestSuite) TestInnerMainPreservesGlobalAfterProbe() {
	args := []string{
		"fingerprint", "testdata/person-schema.json",
		"--artifact-type", "file",
		"--host", "https://example.kosli.com",
		"--api-token", "DRY_RUN",
	}
	cmd, err := newRootCmd(io.Discard, io.Discard, args)
	suite.Require().NoError(err)

	err = innerMain(context.Background(), cmd, append([]string{"kosli"}, args...))

	suite.Require().NoError(err)
	suite.Equal("https://example.kosli.com", global.Host,
		"global.Host must reflect --host, not the probe's throwaway struct default")
	suite.Equal("DRY_RUN", global.ApiToken,
		"global.ApiToken must reflect --api-token, not the probe's throwaway struct default")
}

func (suite *RootCommandTestSuite) TestConfigProcessing() {
	tests := []cmdTestCase{
		{
			name:        "using a plain text api token",
			cmd:         "version --config-file testdata/config/plain-text-token.yaml --debug",
			goldenRegex: "\\[debug\\] processing config file \\[testdata\\/config\\/plain-text-token.yaml\\]\n\\[warning\\].*\n\\[warning\\] using api token from \\[testdata\\/config\\/plain-text-token.yaml\\] as plain text. It is recommended to encrypt your api token by setting it with: kosli config --api-token <token>.*\n",
		},
	}

	runTestCmd(suite.T(), tests)
}

// TestEmptyApiTokenEnvVarStillDecryptsConfigToken pins that KOSLI_API_TOKEN set
// to an empty string does not suppress decryption of a config-file token.
// bindFlags decides the token came from the environment with os.LookupEnv, where
// a variable set to "" reports as present, so it skips decryption and applies
// the config value verbatim - which sends ciphertext for anyone who stored their
// token with `kosli config --api-token`.
//
// The fixture's token is not valid ciphertext, so decryption fails and falls
// through to the plain-text warning whether or not an encryption key exists in
// the credentials store. That makes the warning a stable marker for "the
// decryption branch was entered".
func (suite *RootCommandTestSuite) TestEmptyApiTokenEnvVarStillDecryptsConfigToken() {
	suite.T().Setenv("KOSLI_API_TOKEN", "")

	_, _, _, stderr, err := executeCommandC(
		"version --config-file testdata/config/plain-text-token.yaml")

	suite.Require().NoError(err)
	suite.Contains(stderr, "as plain text",
		"decryption must be attempted even when KOSLI_API_TOKEN is set but empty")
}

// TestEmptyConfigFileEnvVarFallsBackToDefault pins that KOSLI_CONFIG_FILE set
// to an empty string does not discard the config file. initialize reads it with
// os.LookupEnv, where a variable set to "" reports as present, so the config
// path becomes "" and no config file is loaded at all - taking org, api-token
// and every other configured default with it.
//
// Treating the empty value as unset is deliberate here. Making an empty KOSLI_*
// variable an outright error is the wider change tracked in
// kosli-dev/server#6070.
func (suite *RootCommandTestSuite) TestEmptyConfigFileEnvVarFallsBackToDefault() {
	suite.T().Setenv("KOSLI_CONFIG_FILE", "")

	_, _, _, _, err := executeCommandC("version")

	suite.Require().NoError(err)
	suite.Equal(getConfigFileFlagDefault(), global.ConfigFile,
		"an empty KOSLI_CONFIG_FILE must leave the default config path in place")
}

// TestEmptyValueAfterBoolFlagIsRejected pins that the rejection reaches a real
// command run, not only the token scanner that implements it. attest override
// is used because --new-compliance-status is declared false, so an empty value
// is the case where the recorded verdict is the opposite of the one asked for.
func (suite *RootCommandTestSuite) TestEmptyValueAfterBoolFlagIsRejected() {
	_, _, _, _, err := executeCommandC(
		`attest override --new-compliance-status "" ` +
			`--fingerprint 0000000000000000000000000000000000000000000000000000000000000001 ` +
			`--name foo --reason audit --original-attestation-type generic ` +
			`--flow f --trail t --org demo --api-token DRY_RUN --dry-run`)

	suite.Require().Error(err)
	suite.ErrorContains(err, "--new-compliance-status")
}

// TestInnerMainRejectsEmptyValueAfterBoolFlag drives the empty boolean value
// through innerMain, which is the path a real CLI user takes and which the
// golden test harness bypasses. Without the check there, the rejection would
// hold only in tests.
func (suite *RootCommandTestSuite) TestInnerMainRejectsEmptyValueAfterBoolFlag() {
	args := []string{
		"attest", "override",
		"--new-compliance-status", "",
		"--fingerprint", "0000000000000000000000000000000000000000000000000000000000000001",
		"--name", "foo", "--reason", "audit",
		"--original-attestation-type", "generic",
		"--flow", "f", "--trail", "t",
		"--org", "demo", "--api-token", "DRY_RUN",
	}
	cmd, err := newRootCmd(io.Discard, io.Discard, args)
	suite.Require().NoError(err)

	err = innerMain(context.Background(), cmd, append([]string{"kosli"}, args...))

	suite.Require().Error(err)
	suite.ErrorContains(err, "--new-compliance-status")
}

// TestConfigValueThatCannotBeAppliedIsReported pins that a config file value
// the CLI cannot apply to its flag produces an error naming the flag, rather
// than a bare exit 1 with no output at all (the previous behavior, where the
// failure was logged via logger.Error/Fatalf to an error stream that is not
// wired up at that point, so the message reached nobody).
func (suite *RootCommandTestSuite) TestConfigValueThatCannotBeAppliedIsReported() {
	_, _, _, _, err := executeCommandC(
		"update control ctl1 --config-file testdata/config/invalid-flag-value.yaml")

	suite.Require().Error(err)
	suite.ErrorContains(err, "link")
	suite.ErrorContains(err, "invalid-flag-value.yaml",
		"a value taken from the config file must name the config file")
}

// TestAllConfigValuesThatCannotBeAppliedAreReported pins that every flag whose
// value cannot be applied is named, not just the last one. bindFlags applies
// values inside a VisitAll closure, which cannot short-circuit, so the failures
// have to be collected rather than overwritten - otherwise a user who fixes the
// one reported key just meets the next one on the following run.
func (suite *RootCommandTestSuite) TestAllConfigValuesThatCannotBeAppliedAreReported() {
	_, _, _, _, err := executeCommandC(
		"update control ctl1 --config-file testdata/config/two-invalid-flag-values.yaml")

	suite.Require().Error(err)
	suite.ErrorContains(err, "link")
	suite.ErrorContains(err, "max-api-retries")
}

// TestUnappliableValueFromEnvNamesTheEnvVar pins that the failure message
// points at the source the value actually came from. viper reads a flag's value
// from the config file or from the environment, so a message that always names
// the config file sends a user hunting through a file that does not contain the
// offending value.
func (suite *RootCommandTestSuite) TestUnappliableValueFromEnvNamesTheEnvVar() {
	suite.T().Setenv("KOSLI_LINK", "notkeyvalue")

	_, _, _, _, err := executeCommandC(
		"update control ctl1 --org demo --api-token DRY_RUN")

	suite.Require().Error(err)
	suite.ErrorContains(err, "KOSLI_LINK",
		"a value taken from the environment must name the environment variable")
}

// TestWhollyEmptyEnvVarIsUnsetRatherThanRefused pins the one gap in "an empty
// value is always an error": a KOSLI_ variable set to "" is not refused, it is
// invisible. viper's default AllowEmptyEnv(false) treats it as unset, so
// bindFlags never applies it to the flag and the wrapper never sees it. The
// command then fails, or falls back to a default, exactly as if the variable
// were not there.
//
// An empty element inside a value does reach the flag and is refused, which
// TestAttestGenericRejectsEmptyAttachmentFromEnv covers. Enabling AllowEmptyEnv
// would bring the wholly-empty case under the rule as well, and this test is
// what would fail first.
func (suite *RootCommandTestSuite) TestWhollyEmptyEnvVarIsUnsetRatherThanRefused() {
	suite.T().Setenv("KOSLI_ORG", "")

	_, _, _, _, err := executeCommandC("list flows --api-token DRY_RUN")

	suite.Require().Error(err)
	suite.ErrorContains(err, "--org is not set")
	suite.NotContains(err.Error(), "was given an empty value",
		"an empty environment variable is not seen by the flag, so the empty-value rule cannot speak")
}

func (suite *RootCommandTestSuite) TestQuietFlagSuppressesWarnings() {
	_, _, _, stderr, err := executeCommandC(
		"version --config-file testdata/config/plain-text-token.yaml --quiet")
	suite.NoError(err)
	suite.NotContains(stderr, "[warning]",
		"--quiet should suppress warning output, got: %q", stderr)
}

func (suite *RootCommandTestSuite) TestDebugWinsOverQuiet() {
	_, _, _, stderr, err := executeCommandC(
		"version --config-file testdata/config/plain-text-token.yaml --quiet --debug")
	suite.NoError(err)
	suite.Contains(stderr, "[warning]",
		"--debug should override --quiet, expected warnings in stderr, got: %q", stderr)
	suite.Contains(stderr, "[debug] --quiet is ignored because --debug is set",
		"expected debug notice that --quiet was overridden, got: %q", stderr)
}

// TestInnerMainEnrichesError drives a failing command through innerMain (which
// the golden-test harness bypasses) to lock in the wiring: that executedCmd
// from ExecuteC() is the leaf command and that its --flow/--trail flags are
// read into the enriched error. cmd.SetArgs is required because newRootCmd does
// not set the command's args, so ExecuteC would otherwise fall back to os.Args.
func (suite *RootCommandTestSuite) TestInnerMainEnrichesError() {
	args := []string{"attest", "snyk", "--flow", "cyber-dojo", "--trail", "live-snyk-scan"}
	cmd, err := newRootCmd(io.Discard, io.Discard, args)
	suite.Require().NoError(err)
	cmd.SetArgs(args)

	err = innerMain(context.Background(), cmd, append([]string{"kosli"}, args...))
	suite.Require().Error(err)
	suite.ErrorContains(err, "[kosli attest snyk flow=cyber-dojo trail=live-snyk-scan cli-version="+version.GetVersion()+"]")
}

// TestExecuteCommandCNormalizesSpaceSeparatedBoolFlag checks that the golden
// test harness normalizes args the same way innerMain does. Without this the
// harness sets args on the command itself and bypasses normalization, so golden
// tests would assert behaviour that real CLI users no longer get.
func (suite *RootCommandTestSuite) TestExecuteCommandCNormalizesSpaceSeparatedBoolFlag() {
	runTestCmd(suite.T(), []cmdTestCase{
		{
			name:   "a bool flag written in the space form is accepted",
			cmd:    "fingerprint testdata/person-schema.json --artifact-type file --debug false",
			golden: "1bef738d0bb1e690500f99a5b57d958caf3a5eb3e00d9012e1f4369fc6812e01\n",
		},
	})
}

// TestInnerMainAcceptsSpaceSeparatedBoolFlag drives a command whose bool flag
// is written in the space form ("--debug false") through innerMain, which is
// where the args are normalized. Without that normalization pflag leaves
// "false" behind as a second positional argument and the command fails with
// "accepts 1 arg(s), received 2". Note that this test deliberately does not
// call cmd.SetArgs: setting the normalized args is innerMain's job.
func (suite *RootCommandTestSuite) TestInnerMainAcceptsSpaceSeparatedBoolFlag() {
	args := []string{
		"fingerprint", "testdata/person-schema.json",
		"--artifact-type", "file",
		"--debug", "false",
	}
	out := new(bytes.Buffer)
	cmd, err := newRootCmd(out, io.Discard, args)
	suite.Require().NoError(err)

	err = innerMain(context.Background(), cmd, append([]string{"kosli"}, args...))

	suite.Require().NoError(err)
	suite.Equal("1bef738d0bb1e690500f99a5b57d958caf3a5eb3e00d9012e1f4369fc6812e01\n", out.String())
}

// TestKosliIgnoreDocumented guards against the drift found while auditing
// https://github.com/kosli-dev/server/issues/2270: a command gains directory
// fingerprinting (--artifact-type dir, or an equivalent hardcoded path like
// `snapshot azure`'s zip deployments) but its help text never says so.
func (suite *RootCommandTestSuite) TestKosliIgnoreDocumented() {
	cmd, err := newRootCmd(io.Discard, io.Discard, []string{})
	suite.Require().NoError(err)

	// These commands always fingerprint directories under the hood and have
	// no --artifact-type flag to detect that by, so they must be listed here
	// explicitly.
	extraCommandPaths := map[string]bool{
		"kosli snapshot azure":  true,
		"kosli snapshot path":   true,
		"kosli snapshot paths":  true,
		"kosli snapshot s3":     true,
		"kosli snapshot server": true,
	}

	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Flags().Lookup("artifact-type") != nil || extraCommandPaths[c.CommandPath()] {
			suite.Contains(c.Long, ".kosli_ignore",
				"%q supports directory fingerprinting but its Long help does not mention .kosli_ignore", c.CommandPath())
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(cmd)
}

func (suite *RootCommandTestSuite) TestQuietAndDebugFromAnySourceGovernStartupWarnings() {
	const plainToken = "testdata/config/plain-text-token.yaml"
	const plainTokenQuiet = "testdata/config/plain-text-token-quiet.yaml"

	cases := []struct {
		name         string
		args         string
		env          map[string]string
		wantWarnings bool
	}{
		{name: "KOSLI_QUIET suppresses", args: "--config-file " + plainToken,
			env: map[string]string{"KOSLI_QUIET": "true"}},
		{name: "quiet in the config file suppresses", args: "--config-file " + plainTokenQuiet},
		{name: "--quiet=false overrides KOSLI_QUIET", args: "--quiet=false --config-file " + plainToken,
			env: map[string]string{"KOSLI_QUIET": "true"}, wantWarnings: true},
		{name: "--quiet=false overrides quiet in the config file", args: "--quiet=false --config-file " + plainTokenQuiet,
			wantWarnings: true},
		{name: "KOSLI_QUIET=false overrides quiet in the config file", args: "--config-file " + plainTokenQuiet,
			env: map[string]string{"KOSLI_QUIET": "false"}, wantWarnings: true},
		{name: "--debug wins over KOSLI_QUIET", args: "--debug --config-file " + plainToken,
			env: map[string]string{"KOSLI_QUIET": "true"}, wantWarnings: true},
		{name: "KOSLI_DEBUG wins over --quiet", args: "--quiet --config-file " + plainToken,
			env: map[string]string{"KOSLI_DEBUG": "true"}, wantWarnings: true},
		{name: "KOSLI_DEBUG wins over KOSLI_QUIET", args: "--config-file " + plainToken,
			env: map[string]string{"KOSLI_QUIET": "true", "KOSLI_DEBUG": "true"}, wantWarnings: true},
		{name: "KOSLI_DEBUG wins over quiet in the config file", args: "--config-file " + plainTokenQuiet,
			env: map[string]string{"KOSLI_DEBUG": "true"}, wantWarnings: true},
	}
	for _, tc := range cases {
		suite.Run(tc.name, func() {
			// A token in the environment would skip the config file token and its warnings.
			for _, name := range []string{"KOSLI_API_TOKEN", "KOSLI_QUIET", "KOSLI_DEBUG"} {
				suite.T().Setenv(name, "")
			}
			for name, value := range tc.env {
				suite.T().Setenv(name, value)
			}

			_, _, _, stderr, err := executeCommandC("version " + tc.args)

			suite.Require().NoError(err)
			if tc.wantWarnings {
				suite.Contains(stderr, "[warning] using api token from")
			} else {
				suite.NotContains(stderr, "[warning]")
			}
		})
	}
}

func (suite *RootCommandTestSuite) TestInvalidQuietFromEnvIsReported() {
	suite.T().Setenv("KOSLI_API_TOKEN", "")
	suite.T().Setenv("KOSLI_QUIET", "notabool")

	_, _, _, _, err := executeCommandC("version --config-file testdata/config/plain-text-token.yaml")

	suite.Require().Error(err)
	suite.ErrorContains(err, "failed to set flag '--quiet' from environment variable KOSLI_QUIET")
}

// In order for 'go test' to run this suite, we need to create
// a normal test function and pass our suite to suite.Run
func TestRootCommandTestSuite(t *testing.T) {
	suite.Run(t, new(RootCommandTestSuite))
}

type UpdateNoticeTestSuite struct {
	suite.Suite
	defaultKosliArguments string
}

func (suite *UpdateNoticeTestSuite) SetupTest() {
	global = &GlobalOpts{
		ApiToken: "eyJ0eXAiOiJKV1QiLCJhbGciOiJIUzI1NiJ9.eyJpZCI6ImNkNzg4OTg5In0.e8i_lA_QrEhFncb05Xw6E_tkCHU9QfcY4OLTVUCHffY",
		Org:      "docs-cmd-test-user",
		Host:     "http://localhost:8001",
	}
	suite.defaultKosliArguments = fmt.Sprintf("--host %s --org %s --api-token %s",
		global.Host, global.Org, global.ApiToken)
}

func (suite *UpdateNoticeTestSuite) TestVersionFlagPrintsNotice() {
	const fakeNotice = "\nA new version of the Kosli CLI is available: v9.99.0 (you have v0.0.1)\nUpgrade: https://docs.kosli.com/getting_started/install/\n"

	var errBuf bytes.Buffer
	origErrOut := logger.ErrOut
	logger.ErrOut = &errBuf
	defer func() { logger.ErrOut = origErrOut }()

	cmd, err := newRootCmd(io.Discard, &errBuf, []string{"--version"})
	suite.Require().NoError(err)

	var called bool
	defer version.SetCheckForUpdateOverride(func(string) (string, error) {
		called = true
		return fakeNotice, nil
	})()

	cmd.SetArgs([]string{"--version"})
	suite.NoError(innerMain(context.Background(), cmd, []string{"kosli", "--version"}))
	suite.True(called, "expected CheckForUpdate override to be called for --version")
	suite.Contains(errBuf.String(), "A new version")
}

func (suite *UpdateNoticeTestSuite) TestVersionNoticeNotShownOnRegularCommands() {
	const fakeNotice = "\nA new version of the Kosli CLI is available: v9.99.0 (you have v0.0.1)\nUpgrade: https://docs.kosli.com/getting_started/install/\n"

	defer version.SetCheckForUpdateOverride(func(string) (string, error) { return fakeNotice, nil })()

	// The update check only runs for the `version` subcommand and the
	// `--version` flag — regular commands must not print the notice,
	// regardless of output format.
	for _, format := range []string{"json", "table"} {
		_, _, _, stderr, err := executeCommandC(
			fmt.Sprintf("list flows --output %s %s", format, suite.defaultKosliArguments))
		suite.NoError(err)
		suite.NotContains(stderr, "A new version", "no update notice expected for --output %s", format)
	}
}

func TestUpdateNoticeTestSuite(t *testing.T) {
	suite.Run(t, new(UpdateNoticeTestSuite))
}

func TestEnrichError(t *testing.T) {
	// leaf builds kosli -> attest -> snyk and returns the snyk leaf command,
	// optionally defining and setting the flow/trail flags on it.
	leaf := func(withFlags bool, flow, trail string) *cobra.Command {
		root := &cobra.Command{Use: "kosli"}
		attest := &cobra.Command{Use: "attest"}
		snyk := &cobra.Command{Use: "snyk"}
		root.AddCommand(attest)
		attest.AddCommand(snyk)
		if withFlags {
			snyk.Flags().String("flow", "", "")
			snyk.Flags().String("trail", "", "")
			if flow != "" {
				require.NoError(t, snyk.Flags().Set("flow", flow))
			}
			if trail != "" {
				require.NoError(t, snyk.Flags().Set("trail", trail))
			}
		}
		return snyk
	}

	t.Run("nil error passes through unchanged", func(t *testing.T) {
		require.NoError(t, enrichError(leaf(false, "", ""), nil))
	})

	t.Run("nil cmd passes error through unchanged", func(t *testing.T) {
		e := errors.New("boom")
		require.Equal(t, e, enrichError(nil, e))
	})

	cliVersion := "cli-version=" + version.GetVersion()

	t.Run("command path and cli version when no flow/trail flags exist", func(t *testing.T) {
		got := enrichError(leaf(false, "", ""), errors.New("server returned 404"))
		require.EqualError(t, got, `[kosli attest snyk `+cliVersion+`] server returned 404`)
	})

	t.Run("includes flow and trail when set", func(t *testing.T) {
		got := enrichError(leaf(true, "cyber-dojo", "live-snyk-scan"), errors.New("server returned 404"))
		require.EqualError(t, got,
			`[kosli attest snyk flow=cyber-dojo trail=live-snyk-scan `+cliVersion+`] server returned 404`)
	})

	t.Run("empty flag values are omitted", func(t *testing.T) {
		got := enrichError(leaf(true, "", ""), errors.New("boom"))
		require.EqualError(t, got, `[kosli attest snyk `+cliVersion+`] boom`)
	})

	t.Run("preserves the wrapped error for errors.Is", func(t *testing.T) {
		// enrichError must wrap with %w so callers (and errors.Is/errors.As)
		// can still unwrap the original error. This guards against an
		// accidental switch to %v / %s.
		sentinel := errors.New("server returned 404")
		got := enrichError(leaf(true, "cyber-dojo", "live-snyk-scan"), sentinel)
		require.ErrorIs(t, got, sentinel)
	})
}

// TestHelpBeforeSubcommandShowsHelp pins that --help ahead of a subcommand
// prints help rather than running it. With TraverseChildren, a parent that
// declares --help itself would consume it and hand the run to the child.
func TestHelpBeforeSubcommandShowsHelp(t *testing.T) {
	for _, args := range []string{"--help version", "--debug --help version", "archive --help flow"} {
		t.Run(args, func(t *testing.T) {
			_, output, _, _, err := executeCommandC(args)
			require.NoError(t, err)
			require.Contains(t, output, "Usage:")
			require.NotContains(t, output, "version.BuildInfo")
		})
	}
}

func TestBuildExitCode(t *testing.T) {
	t.Run("other errors have no build exit code", func(t *testing.T) {
		_, ok := buildExitCode(errors.New("boom"))
		require.False(t, ok)
	})

	t.Run("returns the build's exit code through wrapping", func(t *testing.T) {
		code, ok := buildExitCode(fmt.Errorf("[kosli attest artifact] %w", &buildFailedError{code: 3}))
		require.True(t, ok)
		require.Equal(t, 3, code)
	})
}

func TestBuildFailedErrorMessage(t *testing.T) {
	exitErr := exec.Command("sh", "-c", "exit 3").Run()
	require.Error(t, exitErr)
	require.EqualError(t, &buildFailedError{code: 3, err: exitErr}, "build command failed with exit code 3")
	require.EqualError(t, &buildFailedError{code: 127, err: errors.New(`exec: "nope": executable file not found in $PATH`)},
		`build command failed with exit code 127: exec: "nope": executable file not found in $PATH`)
}

func TestInnerMainReturnsBuildFailureUnderDryRun(t *testing.T) {
	saved := global
	defer func() { global = saved }()
	global = &GlobalOpts{DryRun: true}

	cmd := &cobra.Command{
		Use:           "kosli",
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(*cobra.Command, []string) error {
			return &buildFailedError{code: 3}
		},
	}
	cmd.SetArgs([]string{})

	code, ok := buildExitCode(innerMain(context.Background(), cmd, []string{"kosli"}))
	require.True(t, ok)
	require.Equal(t, 3, code)
}
