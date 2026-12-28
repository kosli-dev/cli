//go:build !windows

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/login"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

const (
	interruptChildEnv = "KOSLI_TEST_INTERRUPT_CHILD"
	interruptGraceEnv = "KOSLI_TEST_INTERRUPT_GRACE"
	interruptArgsEnv  = "KOSLI_TEST_INTERRUPT_ARGS"
	// interruptLoginEnv names the host the child has a stored login for.
	interruptLoginEnv = "KOSLI_TEST_INTERRUPT_LOGIN"
)

// runInterruptChild is the kosli process the tests below signal. It runs a
// command the way main does, and never returns.
func runInterruptChild(mode string) {
	if grace := os.Getenv(interruptGraceEnv); grace != "" {
		interruptGrace, _ = time.ParseDuration(grace)
	}
	if host := os.Getenv(interruptLoginEnv); host != "" {
		// The credentials store of a test process is its own, in memory.
		if err := login.Save(host, &login.Login{AccessToken: "access", RefreshToken: "refresh"}); err != nil {
			panic(err)
		}
	}
	if mode == "main" {
		os.Args = []string{"kosli"}
		if err := json.Unmarshal([]byte(os.Getenv(interruptArgsEnv)), &os.Args); err != nil {
			panic(err)
		}
		main()
		os.Exit(0)
	}

	global = &GlobalOpts{DryRun: os.Getenv("KOSLI_DRY_RUN") == "true"}
	cmd := &cobra.Command{
		Use:           "kosli",
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			defer fmt.Println("cleanup")
			fmt.Println("ready")
			switch mode {
			case "fails":
				<-cmd.Context().Done()
				return fmt.Errorf("request failed: %v", cmd.Context().Err())
			case "succeeds":
				<-cmd.Context().Done()
				return nil
			default:
				select {}
			}
		},
	}
	ctx := interruptContext()
	exitFor(ctx, innerMain(ctx, cmd, []string{"kosli"}))
	os.Exit(0)
}

type interruptedChild struct {
	cmd            *exec.Cmd
	stdout         *bufio.Reader
	stderr, output bytes.Buffer
}

func startInterruptChild(t *testing.T, mode string, env ...string) *interruptedChild {
	t.Helper()
	self, err := os.Executable()
	require.NoError(t, err)
	c := &interruptedChild{cmd: exec.Command(self, "-test.run=^TestMainInterrupts$")}
	c.cmd.Env = append(append(os.Environ(), interruptChildEnv+"="+mode), env...)
	c.cmd.Stderr = &c.stderr
	pipe, err := c.cmd.StdoutPipe()
	require.NoError(t, err)
	c.stdout = bufio.NewReader(pipe)
	require.NoError(t, c.cmd.Start())
	t.Cleanup(func() { _ = c.cmd.Process.Kill() })
	return c
}

// waitUntilRunning returns once the child's command has started.
func (c *interruptedChild) waitUntilRunning(t *testing.T) {
	t.Helper()
	line, err := c.stdout.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "ready\n", line)
}

func (c *interruptedChild) signal(t *testing.T, sig syscall.Signal) {
	t.Helper()
	require.NoError(t, c.cmd.Process.Signal(sig))
}

// exitCode waits for the child to exit and returns its exit code.
func (c *interruptedChild) exitCode(t *testing.T) int {
	t.Helper()
	_, _ = c.output.ReadFrom(c.stdout)
	err := c.cmd.Wait()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		require.True(t, exitErr.Exited(), "kosli was killed: %v", err)
		return exitErr.ExitCode()
	}
	require.NoError(t, err)
	return 0
}

// main ends through os.Exit, so each case runs this test again as a child
// process and signals it.
func TestMainInterrupts(t *testing.T) {
	if mode := os.Getenv(interruptChildEnv); mode != "" {
		runInterruptChild(mode)
	}

	for _, tc := range []struct {
		sig      syscall.Signal
		dryRun   bool
		wantCode int
	}{
		{sig: syscall.SIGINT, wantCode: 130},
		{sig: syscall.SIGTERM, wantCode: 143},
		{sig: syscall.SIGINT, dryRun: true, wantCode: 130},
		{sig: syscall.SIGTERM, dryRun: true, wantCode: 143},
	} {
		t.Run(fmt.Sprintf("a command that fails because of %s exits %d, dry-run=%t", signalName(tc.sig), tc.wantCode, tc.dryRun), func(t *testing.T) {
			child := startInterruptChild(t, "fails", fmt.Sprintf("KOSLI_DRY_RUN=%t", tc.dryRun))
			child.waitUntilRunning(t)
			child.signal(t, tc.sig)

			require.Equal(t, tc.wantCode, child.exitCode(t))
			require.Contains(t, child.stderr.String(), "Error: interrupted by "+signalName(tc.sig)+": ")
			require.Contains(t, child.stderr.String(), "request failed: context canceled")
			require.Equal(t, "cleanup\n", child.output.String(), "the command's deferred cleanup did not run")
		})
	}

	t.Run("a command that returns no error after an interrupt exits 0", func(t *testing.T) {
		child := startInterruptChild(t, "succeeds")
		child.waitUntilRunning(t)
		child.signal(t, syscall.SIGTERM)

		require.Equal(t, 0, child.exitCode(t))
		require.Empty(t, child.stderr.String())
	})

	t.Run("a command that ignores the context is ended when the wait is over", func(t *testing.T) {
		child := startInterruptChild(t, "ignores", interruptGraceEnv+"=300ms")
		child.waitUntilRunning(t)
		child.signal(t, syscall.SIGTERM)

		require.Equal(t, 143, child.exitCode(t))
		require.Contains(t, child.stderr.String(), "Error: the command did not stop within 300ms of SIGTERM")
	})

	t.Run("a command that ignores the context is ended at once by a second interrupt", func(t *testing.T) {
		child := startInterruptChild(t, "ignores", interruptGraceEnv+"=10m")
		child.waitUntilRunning(t)
		child.signal(t, syscall.SIGINT)
		// Apart, so the two arrive in this order.
		time.Sleep(200 * time.Millisecond)
		child.signal(t, syscall.SIGTERM)

		require.Equal(t, 130, child.exitCode(t))
		require.Contains(t, child.stderr.String(), "Error: interrupted again, stopping at once")
	})

	// The build ignores further signals and takes a second to stop, which is
	// longer than kosli waits for a command, and exits with a code of its own.
	t.Run("an interrupted build is not cut short and passes on its own exit code", func(t *testing.T) {
		dir := t.TempDir()
		started, stopped := filepath.Join(dir, "started"), filepath.Join(dir, "stopped")
		build := fmt.Sprintf(`trap 'trap "" TERM; sleep 1; touch %s; exit 7' TERM; touch %s; while :; do sleep 0.1; done`, stopped, started)
		args, err := json.Marshal([]string{
			"kosli", "attest", "artifact", filepath.Join(dir, "missing.bin"), "--artifact-type", "file", "--name", "cli",
			"--commit", "HEAD", "--build-url", "http://www.example.com", "--commit-url", "http://www.example.com",
			"--flow", "attest-artifact", "--trail", "test-123", "--repo-root", "../..",
			"--host", "http://localhost:8001", "--org", "docs-cmd-test-user", "--api-token", "secret-token",
			"--dry-run", "--", "sh", "-c", build,
		})
		require.NoError(t, err)
		child := startInterruptChild(t, "main", interruptGraceEnv+"=100ms", interruptArgsEnv+"="+string(args))
		require.Eventually(t, func() bool {
			_, err := os.Stat(started)
			return err == nil
		}, 30*time.Second, 20*time.Millisecond)

		child.signal(t, syscall.SIGTERM)
		time.Sleep(300 * time.Millisecond)
		child.signal(t, syscall.SIGTERM)

		require.Equal(t, 7, child.exitCode(t), child.stderr.String())
		require.FileExists(t, stopped)
		require.Contains(t, child.stderr.String(), "build command failed with exit code 7")
	})
}
