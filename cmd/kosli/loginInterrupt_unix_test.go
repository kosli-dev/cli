//go:build !windows

package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/login"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	keyring "github.com/zalando/go-keyring"
)

func TestLoginAndLogoutInterruptedExitLikeEveryOtherCommand(t *testing.T) {
	for _, command := range []struct {
		name string
		args []string
		want string
	}{
		{name: "login", args: []string{"auth", "login", "--device-code"}, want: "the login was cancelled"},
		{name: "logout", args: []string{"auth", "logout"}, want: "the logout was interrupted. Nothing was removed"},
	} {
		for sig, wantCode := range map[syscall.Signal]int{syscall.SIGINT: 130, syscall.SIGTERM: 143} {
			t.Run(command.name+" by "+signalName(sig), func(t *testing.T) {
				t.Parallel()
				asked := make(chan struct{}, 10)
				host := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					_, _ = io.Copy(io.Discard, r.Body)
					asked <- struct{}{}
					<-r.Context().Done()
				}))
				t.Cleanup(host.Close)
				args, err := json.Marshal(append(append([]string{"kosli"}, command.args...),
					"--host", host.URL, "--config-file", filepath.Join(t.TempDir(), "none.yml")))
				require.NoError(t, err)

				child := startInterruptChild(t, "main", interruptArgsEnv+"="+string(args), interruptLoginEnv+"="+host.URL)
				select {
				case <-asked:
				case <-time.After(20 * time.Second):
					t.Fatal("the command asked the host nothing")
				}
				child.signal(t, sig)

				require.Equal(t, wantCode, child.exitCode(t))
				require.Contains(t, child.stderr.String(), "Error: interrupted by "+signalName(sig)+": ")
				require.Contains(t, child.stderr.String(), command.want)
			})
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// An exit code comes from the command's context, so a signal must reach login
// and logout through it alone.
func TestLoginAndLogoutAreEndedOnlyByTheCommandsContext(t *testing.T) {
	for name, tc := range map[string]struct {
		cmd  func() *cobra.Command
		args []string
	}{
		"login":  {cmd: func() *cobra.Command { return newLoginCmd(io.Discard) }, args: []string{"--device-code"}},
		"logout": {cmd: newLogoutCmd, args: []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			const host = "https://kosli.example"
			require.NoError(t, login.Save(host, &login.Login{AccessToken: "access", RefreshToken: "refresh"}))
			originalGlobal, originalClient := global, loginHTTPClient
			defer func() { global, loginHTTPClient = originalGlobal, originalClient }()
			global = &GlobalOpts{Host: host}

			// Keeps the signal from ending the test process.
			signals := make(chan os.Signal, 10)
			signal.Notify(signals, syscall.SIGINT)
			defer signal.Stop(signals)
			asked, cutShort := false, false
			loginHTTPClient = func() *http.Client {
				return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					asked = true
					if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
						return nil, err
					}
					select {
					case <-signals:
					case <-time.After(5 * time.Second):
						t.Error("SIGINT was never delivered")
						return nil, errors.New("no signal")
					}
					select {
					case <-r.Context().Done():
						cutShort = true
					case <-time.After(200 * time.Millisecond):
					}
					return nil, errors.New("no answer")
				})}
			}
			cmd := tc.cmd()
			cmd.SilenceErrors, cmd.SilenceUsage = true, true
			cmd.SetArgs(tc.args)
			cmd.SetIn(strings.NewReader(""))

			err := cmd.ExecuteContext(t.Context())

			require.Error(t, err)
			require.True(t, asked)
			require.False(t, cutShort, "the command has a signal handler of its own")
		})
	}
}
