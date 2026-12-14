package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	log "github.com/kosli-dev/cli/internal/logger"
	"github.com/kosli-dev/cli/internal/login"
	"github.com/kosli-dev/cli/internal/login/logintest"
	"github.com/stretchr/testify/require"
	keyring "github.com/zalando/go-keyring"
)

// lockedBuffer collects output written from the command and from the
// goroutine that waits for Enter.
type lockedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

// loginRun is one run of kosli auth login against a stand-in server. The command's
// run method is called directly, rather than through the root command, so
// that a test can run it inside a synctest bubble: the polling interval then
// passes on the bubble's clock, and no test waits for it.
type loginRun struct {
	server *logintest.Server
	// host is the value of --host. It defaults to the stand-in's host.
	host      string
	noBrowser bool
	// deviceCode is the value of --device-code.
	deviceCode bool
	// duration is the value of --duration. It defaults to the flag's default.
	duration time.Duration
	// env is the environment the command sees. It defaults to an empty one.
	env map[string]string
	// goos is the operating system the command takes itself to run on. It
	// defaults to macOS, where no display is looked for.
	goos string
	// listenErr is what opening a port of this computer fails with, if it is
	// to fail.
	listenErr error
	// beforeBrowser, if set, is called with the authorize page's address
	// when the browser is opened, before the browser does anything.
	beforeBrowser func(address string)
	// browser is what the person's browser does once it is opened at the
	// authorize page of a login by redirect: the query it is sent back to
	// the CLI with. A browser given none never comes back.
	browser url.Values
	// redirectWait is how long a login by redirect waits for the browser. It
	// defaults to longer than any test takes.
	redirectWait time.Duration
	dryRun       bool
	debug        bool
	// terminal says whether stdin is to be taken for a terminal.
	terminal bool
	stdin    io.Reader
	// browserErr is what opening a browser fails with, if it is to fail.
	browserErr error
}

type loginResult struct {
	output string
	err    error
	// opened are the addresses a browser was opened at.
	opened []string
	// shown are the pages the browser was shown when it came back.
	shown []*logintest.Shown
}

func (r loginRun) do(t *testing.T, ctx context.Context) loginResult {
	t.Helper()
	output := new(lockedBuffer)
	var mu sync.Mutex
	opened := []string{}
	shown := []*logintest.Shown{}
	var browsing sync.WaitGroup

	originalLogger, originalGlobal := logger, global
	originalClient, originalBrowser, originalTerminal := loginHTTPClient, loginOpenBrowser, loginIsTerminal
	originalWait, originalGetenv, originalGOOS, originalListen := loginRedirectWait, loginGetenv, loginGOOS, loginListen
	defer func() {
		logger, global = originalLogger, originalGlobal
		loginHTTPClient, loginOpenBrowser, loginIsTerminal = originalClient, originalBrowser, originalTerminal
		loginRedirectWait, loginGetenv, loginGOOS, loginListen = originalWait, originalGetenv, originalGOOS, originalListen
	}()
	loginGetenv = func(name string) string { return r.env[name] }
	loginGOOS = "darwin"
	if r.goos != "" {
		loginGOOS = r.goos
	}
	if r.listenErr != nil {
		loginListen = func(context.Context, *login.Flow) (*login.Redirect, error) {
			return nil, &login.ListenError{Err: r.listenErr}
		}
	}
	loginRedirectWait = 30 * time.Second
	if r.redirectWait != 0 {
		loginRedirectWait = r.redirectWait
	}

	host := r.host
	if host == "" {
		host = logintest.Host
	}
	stdin := r.stdin
	if stdin == nil {
		stdin = bytes.NewReader(nil)
	}
	logger = log.NewLogger(output, output, r.debug)
	global = &GlobalOpts{Host: host, DryRun: r.dryRun, Debug: r.debug}
	loginHTTPClient = func() *http.Client { return r.server.Client() }
	loginIsTerminal = func(io.Reader) bool { return r.terminal }
	loginOpenBrowser = func(address string) error {
		mu.Lock()
		defer mu.Unlock()
		opened = append(opened, address)
		if r.browser != nil {
			browsing.Go(func() {
				if r.beforeBrowser != nil {
					r.beforeBrowser(address)
				}
				page, err := logintest.Return(address, r.browser)
				if err != nil {
					return
				}
				mu.Lock()
				defer mu.Unlock()
				shown = append(shown, page)
			})
		}
		return r.browserErr
	}

	duration := r.duration
	if duration == 0 {
		duration = loginDefaultDuration
	}
	err := (&loginOptions{noBrowser: r.noBrowser, deviceCode: r.deviceCode, duration: duration}).run(ctx, stdin)

	browsing.Wait()
	mu.Lock()
	defer mu.Unlock()
	return loginResult{output: output.String(), err: err, opened: opened, shown: shown}
}

func requireNothingStored(t *testing.T, host string) {
	t.Helper()
	_, err := login.Load(host)
	require.ErrorIs(t, err, login.ErrNotLoggedIn)
}

func TestLoginShowsTheCodeWaitsAndStoresTheLogin(t *testing.T) {
	keyring.MockInit()
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		server := logintest.Confirming(2)

		result := loginRun{deviceCode: true, server: server}.do(t, t.Context())

		require.NoError(t, result.err)
		require.Equal(t, `First copy your one-time code: WDJB-MJHT
Then open https://kosli.example/settings/device in a browser on any device.

Waiting for you to confirm...
Logged in as jane@example.com.
`, result.output)
		stored, err := login.Load(logintest.Host)
		require.NoError(t, err)
		require.Equal(t, &login.Login{
			AccessToken:  logintest.AccessToken,
			ExpiresAt:    time.Now().Add(logintest.TokenLifetime).UTC(),
			RefreshToken: logintest.RefreshToken,
			LoginName:    logintest.LoginName,
			EndsAt:       time.Now().Add(logintest.LoginLifetime).UTC(),
		}, stored)
		require.Equal(t,
			[]time.Duration{logintest.Interval, logintest.Interval, logintest.Interval},
			server.PollGaps(start))
	})
}

func TestLoginWithACodeAsksForEightHoursUnlessGivenADuration(t *testing.T) {
	for name, tc := range map[string]struct {
		duration time.Duration
		asked    string
	}{
		"no --duration":      {asked: "28800"},
		"the shortest":       {duration: time.Hour, asked: "3600"},
		"an hour and a half": {duration: 90 * time.Minute, asked: "5400"},
		"the longest":        {duration: 12 * time.Hour, asked: "43200"},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			synctest.Test(t, func(t *testing.T) {
				server := logintest.Confirming(0)

				result := loginRun{deviceCode: true, server: server, duration: tc.duration}.do(t, t.Context())

				require.NoError(t, result.err)
				require.Equal(t, []string{tc.asked}, server.DeviceForms()[0]["duration_seconds"])
			})
		})
	}
}

func TestLoginRefusesADurationNoLoginMayHaveBeforeAskingAnyone(t *testing.T) {
	for name, tc := range map[string]struct {
		duration time.Duration
		given    string
	}{
		"under an hour":        {duration: time.Hour - time.Second, given: "59m59s"},
		"over twelve hours":    {duration: 12*time.Hour + time.Second, given: "12h0m1s"},
		"negative":             {duration: -time.Hour, given: "-1h0m0s"},
		"not in whole seconds": {duration: time.Hour + 500*time.Millisecond, given: "1h0m0.5s"},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			server := logintest.Confirming(0)

			result := loginRun{deviceCode: true, server: server, duration: tc.duration}.do(t, context.Background())

			require.EqualError(t, result.err,
				"--duration must be from 1h to 12h, in whole seconds: "+tc.given+" is not")
			require.Zero(t, server.Requests())
			require.Empty(t, result.output)
			requireNothingStored(t, logintest.Host)
		})
	}
}

func TestLoginNeverPrintsALoginNameThatHoldsControlCharacters(t *testing.T) {
	keyring.MockInit()
	synctest.Test(t, func(t *testing.T) {
		server := &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{
			logintest.JSON(http.StatusOK, `{"access_token":"`+logintest.AccessToken+`","token_type":"Bearer","expires_in":900,"refresh_token":"`+logintest.RefreshToken+`","login_name":"jane\u001b]8;;http://evil.example\u0007"}`),
		}}

		result := loginRun{deviceCode: true, server: server}.do(t, t.Context())

		require.NoError(t, result.err)
		require.Contains(t, result.output, "Logged in to https://kosli.example.\n")
		require.NotContains(t, result.output, "\x1b")
		require.NotContains(t, result.output, "evil.example")
		stored, err := login.Load(logintest.Host)
		require.NoError(t, err)
		require.Empty(t, stored.LoginName)
	})
}

func TestLoginWithoutATerminalNeverOpensABrowserOrReadsStdin(t *testing.T) {
	keyring.MockInit()
	synctest.Test(t, func(t *testing.T) {
		stdin := bytes.NewBufferString("\n")

		result := loginRun{deviceCode: true, server: logintest.Confirming(1), stdin: stdin}.do(t, t.Context())

		require.NoError(t, result.err)
		require.Empty(t, result.opened)
		require.Equal(t, 1, stdin.Len(), "stdin was read")
	})
}

func TestLoginAtATerminalOpensTheBrowserOnEnter(t *testing.T) {
	keyring.MockInit()
	synctest.Test(t, func(t *testing.T) {
		stdin, keyboard := io.Pipe()
		go func() {
			time.Sleep(2 * time.Second)
			_, _ = keyboard.Write([]byte("\n"))
		}()

		result := loginRun{deviceCode: true, server: logintest.Confirming(1), terminal: true, stdin: stdin}.do(t, t.Context())
		_ = keyboard.Close()

		require.NoError(t, result.err)
		require.Equal(t, []string{logintest.PageWithCode}, result.opened)
		require.Equal(t, `First copy your one-time code: WDJB-MJHT
Press Enter to open https://kosli.example/settings/device in your browser, or open it yourself on any device.

Waiting for you to confirm...
Logged in as jane@example.com.
`, result.output)
	})
}

func TestLoginAtATerminalWorksWhenTheBrowserIsOnAnotherMachine(t *testing.T) {
	keyring.MockInit()
	synctest.Test(t, func(t *testing.T) {
		stdin, keyboard := io.Pipe()

		// Enter is never pressed: the page was opened somewhere else.
		result := loginRun{deviceCode: true, server: logintest.Confirming(3), terminal: true, stdin: stdin}.do(t, t.Context())
		_ = keyboard.Close()

		require.NoError(t, result.err)
		require.Empty(t, result.opened)
		require.Contains(t, result.output, "Logged in as jane@example.com.")
	})
}

func TestLoginCarriesOnWhenNoBrowserCanBeOpened(t *testing.T) {
	keyring.MockInit()
	synctest.Test(t, func(t *testing.T) {
		result := loginRun{deviceCode: true,
			server:     logintest.Confirming(1),
			terminal:   true,
			stdin:      bytes.NewBufferString("\n"),
			browserErr: errors.New("exec: \"xdg-open\": executable file not found in $PATH"),
		}.do(t, t.Context())

		require.NoError(t, result.err)
		require.Contains(t, result.output,
			"Could not open a browser here. Open https://kosli.example/settings/device in a browser on any device.\n")
		require.Contains(t, result.output, "Logged in as jane@example.com.")
	})
}

func TestLoginWithNoBrowserFlagDoesNotOfferToOpenOne(t *testing.T) {
	keyring.MockInit()
	synctest.Test(t, func(t *testing.T) {
		stdin := bytes.NewBufferString("\n")

		result := loginRun{deviceCode: true, server: logintest.Confirming(1), terminal: true, noBrowser: true, stdin: stdin}.do(t, t.Context())

		require.NoError(t, result.err)
		require.Empty(t, result.opened)
		require.NotContains(t, result.output, "Press Enter")
		require.Contains(t, result.output, "Then open https://kosli.example/settings/device in a browser on any device.")
	})
}

func TestLoginOnlyOpensAWebAddress(t *testing.T) {
	keyring.MockInit()
	synctest.Test(t, func(t *testing.T) {
		server := logintest.Confirming(1)
		server.Device = logintest.JSON(http.StatusOK, `{
			"device_code": "`+logintest.DeviceCode+`",
			"user_code": "WDJB-MJHT",
			"verification_uri": "file:///Applications/Calculator.app",
			"expires_in": 600,
			"interval": 5
		}`)

		result := loginRun{deviceCode: true, server: server, terminal: true, stdin: bytes.NewBufferString("\n")}.do(t, t.Context())

		require.Error(t, result.err)
		require.Contains(t, result.err.Error(), "does not offer 'kosli auth login'")
		require.Empty(t, result.opened)
		require.Zero(t, len(server.TokenForms()))
	})
}

func TestLoginThatDoesNotCompleteStoresNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		server *logintest.Server
		want   string
	}{
		"denied in the browser": {
			server: &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{logintest.Pending, logintest.Denied}},
			want:   "the login was denied in the browser. Nothing was stored",
		},
		"the server says the code expired": {
			server: &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{logintest.Pending, logintest.Expired}},
			want:   "the one-time code expired before the login was confirmed. Run 'kosli auth login' again for a new code",
		},
		"nobody confirms before the code runs out": {
			server: &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{logintest.Pending}},
			want:   "the one-time code expired before the login was confirmed. Run 'kosli auth login' again for a new code",
		},
		"a server without the endpoint": {
			server: &logintest.Server{Device: logintest.HTML(http.StatusNotFound)},
			want:   "https://kosli.example does not offer 'kosli auth login'. Check --host, or use an API token (--api-token or KOSLI_API_TOKEN)",
		},
		"a server with no metadata": {
			server: &logintest.Server{Metadata: logintest.NoMetadata, Device: logintest.DeviceAuthorization},
			want:   "https://kosli.example does not offer 'kosli auth login'. Check --host, or use an API token (--api-token or KOSLI_API_TOKEN)",
		},
		"metadata that names no device authorization endpoint": {
			server: &logintest.Server{
				Metadata: logintest.JSON(http.StatusOK, `{"issuer":"https://kosli.example","token_endpoint":"https://kosli.example/oauth/token"}`),
				Device:   logintest.DeviceAuthorization,
			},
			want: "https://kosli.example does not offer 'kosli auth login'. Check --host, or use an API token (--api-token or KOSLI_API_TOKEN)",
		},
		"metadata that sends the login to another host": {
			server: &logintest.Server{
				Metadata: logintest.JSON(http.StatusOK, `{"device_authorization_endpoint":"https://other.example/oauth/device_authorization"}`),
				Device:   logintest.DeviceAuthorization,
			},
			want: "https://kosli.example does not offer 'kosli auth login' itself: its metadata sends a login to https://other.example, which is another address. " +
				"Check --host, or use an API token (--api-token or KOSLI_API_TOKEN)",
		},
		"a server whose metadata cannot be reached": {
			server: &logintest.Server{Metadata: logintest.Unreachable("dial tcp: lookup kosli.example: no such host"), Device: logintest.DeviceAuthorization},
			want:   `could not reach https://kosli.example: Get "https://kosli.example/.well-known/oauth-authorization-server": dial tcp: lookup kosli.example: no such host`,
		},
		"a server that answers with its sign-in page": {
			server: &logintest.Server{Device: logintest.HTML(http.StatusOK)},
			want:   "https://kosli.example does not offer 'kosli auth login'. Check --host, or use an API token (--api-token or KOSLI_API_TOKEN)",
		},
		"a server that cannot be reached": {
			server: &logintest.Server{Device: logintest.Unreachable("dial tcp: lookup kosli.example: no such host")},
			want:   `could not reach https://kosli.example: Post "https://kosli.example/oauth/device_authorization": dial tcp: lookup kosli.example: no such host`,
		},
		"a server that stops answering part way": {
			server: &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{logintest.Pending, logintest.Unreachable("connection reset by peer")}},
			want:   `could not reach https://kosli.example: Post "https://kosli.example/oauth/token": connection reset by peer. Nothing was stored`,
		},
		"a token answer that is not a login": {
			server: &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{logintest.OAuthError("invalid_grant")}},
			want:   "https://kosli.example refused the login: invalid_grant. Nothing was stored",
		},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			synctest.Test(t, func(t *testing.T) {
				result := loginRun{deviceCode: true, server: tc.server}.do(t, t.Context())

				require.EqualError(t, result.err, tc.want)
				require.NotContains(t, result.output, "Logged in")
				requireNothingStored(t, logintest.Host)
				if tc.server.Metadata.Status != 0 || tc.server.Metadata.Err != nil {
					require.Empty(t, tc.server.DeviceForms(), "a code was asked for where the metadata did not say")
				}
			})
		})
	}
}

func TestLoginInterruptedWhileWaitingStoresNothing(t *testing.T) {
	keyring.MockInit()
	synctest.Test(t, func(t *testing.T) {
		// Cancelling the context is what Ctrl+C does to the command.
		ctx, interrupt := context.WithCancel(t.Context())
		go func() {
			time.Sleep(12 * time.Second)
			interrupt()
		}()
		server := &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{logintest.Pending}}

		result := loginRun{deviceCode: true, server: server}.do(t, ctx)

		require.EqualError(t, result.err, "the login was cancelled. Nothing was stored")
		requireNothingStored(t, logintest.Host)
		synctest.Wait()
		require.Len(t, server.TokenForms(), 2, "polling carried on after the interrupt")
	})
}

func TestLoginThatFailsLeavesAnEarlierLoginAsItWas(t *testing.T) {
	keyring.MockInit()
	earlier := &login.Login{AccessToken: "earlier", RefreshToken: "earlier-refresh", LoginName: "earlier@example.com"}
	require.NoError(t, login.Save(logintest.Host, earlier))
	synctest.Test(t, func(t *testing.T) {
		server := &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{logintest.Denied}}

		result := loginRun{deviceCode: true, server: server}.do(t, t.Context())

		require.Error(t, result.err)
		stored, err := login.Load(logintest.Host)
		require.NoError(t, err)
		require.Equal(t, earlier, stored)
	})
}

func TestLoginWithNoCredentialsStoreFailsBeforeAskingAnyone(t *testing.T) {
	keyring.MockInitWithError(errors.New("The name org.freedesktop.secrets was not provided by any .service files"))
	server := logintest.Confirming(0)

	result := loginRun{deviceCode: true, server: server}.do(t, context.Background())

	require.EqualError(t, result.err,
		"the system credentials store cannot be used: The name org.freedesktop.secrets was not provided by any .service files. "+
			"'kosli auth login' keeps the login there; use an API token instead (--api-token or KOSLI_API_TOKEN)")
	require.Zero(t, server.Requests())
	require.Empty(t, result.output)
}

func TestLoginRefusesMoreThanOneHost(t *testing.T) {
	keyring.MockInit()
	server := logintest.Confirming(0)

	result := loginRun{deviceCode: true, server: server, host: "https://app.kosli.com,https://app.us.kosli.com"}.do(t, context.Background())

	require.EqualError(t, result.err,
		"'kosli auth login' logs in to one host at a time, and --host names 2. Run it once for each host, with --host")
	require.Zero(t, server.Requests())
}

func TestLoginInADryRunDoesNothing(t *testing.T) {
	keyring.MockInit()
	server := logintest.Confirming(0)

	result := loginRun{deviceCode: true, server: server, dryRun: true}.do(t, context.Background())

	require.NoError(t, result.err)
	require.Equal(t, "This is a dry run: not logging in to https://kosli.example\n", result.output)
	require.Zero(t, server.Requests())
	requireNothingStored(t, logintest.Host)
}

func TestLoginNeverPrintsASecretEvenWithDebug(t *testing.T) {
	for name, server := range map[string]*logintest.Server{
		"confirmed": logintest.Confirming(1),
		"denied":    {Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{logintest.Denied}},
		"token answer that echoes the device code": {Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{
			logintest.JSON(http.StatusBadRequest, `{"error":"invalid_request","device_code":"`+logintest.DeviceCode+`"}`),
		}},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			synctest.Test(t, func(t *testing.T) {
				result := loginRun{deviceCode: true, server: server, debug: true}.do(t, t.Context())

				shown := result.output
				if result.err != nil {
					shown += result.err.Error()
				}
				require.Contains(t, shown, "[debug]")
				for _, secret := range []string{logintest.DeviceCode, logintest.AccessToken, logintest.RefreshToken} {
					require.NotContains(t, shown, secret)
				}
			})
		})
	}
}

func TestLoginCommand(t *testing.T) {
	keyring.MockInit()
	server := &logintest.Server{Device: logintest.HTML(http.StatusOK)}
	original := loginHTTPClient
	loginHTTPClient = func() *http.Client { return server.Client() }
	defer func() { loginHTTPClient = original }()

	runTestCmd(t, []cmdTestCase{
		{
			name:        "has help of its own",
			cmd:         "auth login --help",
			goldenRegex: `(?s)Log in to Kosli.*--no-browser`,
		},
		{
			name:        "takes no arguments",
			wantError:   true,
			cmd:         "auth login now",
			goldenRegex: `unknown command "now" for "kosli auth login"`,
		},
		{
			name:        "runs against the host it is given",
			wantError:   true,
			cmd:         "auth login --host https://kosli.example",
			goldenRegex: `https://kosli.example does not offer 'kosli auth login'`,
		},
		{
			name:        "takes how long the login should last, as -d",
			wantError:   true,
			cmd:         "auth login -d 2m --host https://kosli.example",
			goldenRegex: `--duration must be from 1h to 12h, in whole seconds: 2m0s is not`,
		},
		{
			name:        "describes --duration in its help",
			cmd:         "auth login --help",
			goldenRegex: `(?s)KOSLI_DURATION.*kosli auth login --duration 2h.*-d, --duration duration\s+\[defaulted\] How long the login lasts.*\(default 8h0m0s\)`,
		},
		{
			name:        "refuses a list of hosts",
			wantError:   true,
			cmd:         "auth login --host https://kosli.example,https://other.example",
			goldenRegex: `logs in to one host at a time`,
		},
	})
}

func TestLoginIsListedUnderAuth(t *testing.T) {
	_, help, _, _, err := executeCommandC("--help")
	require.NoError(t, err)
	require.Regexp(t, `(?m)^\s+auth\s`, help)
	require.NotRegexp(t, `(?m)^\s+login\s`, help)

	_, help, _, _, err = executeCommandC("auth --help")
	require.NoError(t, err)
	require.Regexp(t, `(?m)^\s+login\s`, help)
}

// With a list of hosts and a matching list of API tokens, main runs a command
// once per host and holds back its output until the end. A login run that way
// would wait for a code nobody had been shown.
func TestLoginIsNotRunOncePerHost(t *testing.T) {
	defer func(original []string) { os.Args = original }(os.Args)
	os.Args = []string{"kosli", "auth", "login", "--host=https://a.example,https://b.example", "--api-token=one,two"}

	opts := getMultiOpts()

	require.True(t, opts.multiHost())
	require.False(t, opts.runsPerHost())
}
