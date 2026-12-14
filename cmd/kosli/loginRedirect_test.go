package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kosli-dev/cli/internal/login"
	"github.com/kosli-dev/cli/internal/login/logintest"
	"github.com/stretchr/testify/require"
	keyring "github.com/zalando/go-keyring"
)

// authorizing is a browser whose person authorizes the login.
func authorizing() url.Values {
	return url.Values{"code": {logintest.AuthorizationCode}}
}

// atATerminal is a run of kosli auth login as a person at their own computer
// makes it: at a terminal, with a browser that does what browser says.
func atATerminal(server *logintest.Server, browser url.Values) loginRun {
	return loginRun{server: server, terminal: true, browser: browser}
}

// redirectAddress is where the authorize page at address sends the browser back to.
func redirectAddress(t *testing.T, address string) string {
	t.Helper()
	asked, err := url.Parse(address)
	require.NoError(t, err)
	return asked.Query().Get("redirect_uri")
}

func TestLoginOpensTheBrowserAndStoresTheLoginWithNothingToType(t *testing.T) {
	keyring.MockInit()
	server := logintest.Redirecting()

	result := atATerminal(server, authorizing()).do(t, t.Context())

	require.NoError(t, result.err)
	require.Len(t, result.opened, 1)
	require.Regexp(t, `^https://kosli\.example/settings/authorize\?`, result.opened[0])
	require.Equal(t, `Opening this address in your browser, to log in to https://kosli.example:
`+result.opened[0]+`
If no browser opens, open the address yourself in a browser on this computer.
If your browser is on another computer, stop this and run 'kosli auth login --device-code'.

Waiting for you to confirm...
Logged in as jane@example.com.
`, result.output)

	stored, err := login.Load(logintest.Host)
	require.NoError(t, err)
	require.Equal(t, logintest.AccessToken, stored.AccessToken)
	require.Equal(t, logintest.RefreshToken, stored.RefreshToken)
	require.Equal(t, logintest.LoginName, stored.LoginName)
	require.WithinDuration(t, time.Now().Add(logintest.TokenLifetime), stored.ExpiresAt, time.Minute)
	require.WithinDuration(t, time.Now().Add(logintest.LoginLifetime), stored.EndsAt, time.Minute)

	require.Empty(t, server.DeviceForms(), "a one-time code was asked for")
	require.Len(t, result.shown, 1)
	require.Equal(t, http.StatusOK, result.shown[0].Status)
}

func TestLoginInTheBrowserAsksForEightHoursUnlessGivenADuration(t *testing.T) {
	for name, tc := range map[string]struct {
		duration time.Duration
		asked    string
	}{
		"no --duration":      {asked: "28800"},
		"an hour and a half": {duration: 90 * time.Minute, asked: "5400"},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			run := atATerminal(logintest.Redirecting(), authorizing())
			run.duration = tc.duration

			result := run.do(t, t.Context())

			require.NoError(t, result.err)
			require.Len(t, result.opened, 1)
			asked, err := url.Parse(result.opened[0])
			require.NoError(t, err)
			require.Equal(t, []string{tc.asked}, asked.Query()["duration_seconds"])
		})
	}
}

func TestRemoteSession(t *testing.T) {
	for name, tc := range map[string]struct {
		goos string
		env  map[string]string
		want string
	}{
		"macOS at the machine":                   {goos: "darwin", want: ""},
		"Windows at the machine":                 {goos: "windows", want: ""},
		"macOS has no DISPLAY and is not remote": {goos: "darwin", env: map[string]string{"TERM": "xterm"}, want: ""},
		"Linux with an X display":                {goos: "linux", env: map[string]string{"DISPLAY": ":0"}, want: ""},
		"Linux with a Wayland display":           {goos: "linux", env: map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, want: ""},
		"Linux with no display":                  {goos: "linux", want: "there is no display here to open a browser on"},
		"another Unix with no display":           {goos: "freebsd", want: ""},
		"SSH, by its connection":                 {goos: "darwin", env: map[string]string{"SSH_CONNECTION": "10.0.0.1 50000 10.0.0.2 22"}, want: "this is an SSH session"},
		"SSH, by its terminal":                   {goos: "darwin", env: map[string]string{"SSH_TTY": "/dev/pts/0"}, want: "this is an SSH session"},
		"SSH, by its client":                     {goos: "windows", env: map[string]string{"SSH_CLIENT": "10.0.0.1 50000 22"}, want: "this is an SSH session"},
		"SSH to Linux with a forwarded display":  {goos: "linux", env: map[string]string{"SSH_TTY": "/dev/pts/0", "DISPLAY": "localhost:10.0"}, want: "this is an SSH session"},
		"SSH to Linux with no display":           {goos: "linux", env: map[string]string{"SSH_TTY": "/dev/pts/0"}, want: "this is an SSH session"},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, remoteSession(tc.goos, func(name string) string { return tc.env[name] }))
		})
	}
}

func TestLoginUsesAOneTimeCodeWhereABrowserHereWouldNotDo(t *testing.T) {
	for name, tc := range map[string]struct {
		run  loginRun
		why  string
		then string
	}{
		"no terminal": {
			run:  loginRun{},
			why:  "Logging in with a one-time code, as there is no terminal here.\n",
			then: "Then open https://kosli.example/settings/device in a browser on any device.",
		},
		"an SSH session": {
			run:  loginRun{terminal: true, env: map[string]string{"SSH_CONNECTION": "10.0.0.1 50000 10.0.0.2 22"}},
			why:  "Logging in with a one-time code, as this is an SSH session.\n",
			then: "Then open https://kosli.example/settings/device in a browser on any device.",
		},
		"Linux with no display": {
			run:  loginRun{terminal: true, goos: "linux"},
			why:  "Logging in with a one-time code, as there is no display here to open a browser on.\n",
			then: "Then open https://kosli.example/settings/device in a browser on any device.",
		},
		"no port of this computer can be opened": {
			run:  loginRun{terminal: true, listenErr: errors.New("listen tcp4 127.0.0.1:0: bind: operation not permitted")},
			why:  "Logging in with a one-time code, as no port of this computer could be opened for your browser to come back to.\n",
			then: "Press Enter to open https://kosli.example/settings/device in your browser, or open it yourself on any device.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			synctest.Test(t, func(t *testing.T) {
				server := logintest.Confirming(1)
				run := tc.run
				run.server = server
				// Enter is typed, and must open nothing where the session is remote.
				run.stdin = bytes.NewBufferString("\n")

				result := run.do(t, t.Context())

				require.NoError(t, result.err)
				require.Equal(t, tc.why+`First copy your one-time code: WDJB-MJHT
`+tc.then+`

Waiting for you to confirm...
Logged in as jane@example.com.
`, result.output)
				for _, opened := range result.opened {
					require.Equal(t, logintest.PageWithCode, opened)
				}
				if name != "no port of this computer can be opened" {
					require.Empty(t, result.opened)
				}
			})
		})
	}
}

func TestLoginOnLinuxWithADisplayOpensTheBrowser(t *testing.T) {
	keyring.MockInit()
	run := atATerminal(logintest.Redirecting(), authorizing())
	run.goos, run.env = "linux", map[string]string{"WAYLAND_DISPLAY": "wayland-0"}

	result := run.do(t, t.Context())

	require.NoError(t, result.err)
	require.Len(t, result.opened, 1)
	require.NotContains(t, result.output, "one-time code")
}

func TestLoginWithTheDeviceCodeFlagUsesAOneTimeCodeAndSaysNothingOfWhy(t *testing.T) {
	keyring.MockInit()
	synctest.Test(t, func(t *testing.T) {
		server := logintest.Confirming(1)

		result := loginRun{server: server, terminal: true, deviceCode: true}.do(t, t.Context())

		require.NoError(t, result.err)
		require.Equal(t, `First copy your one-time code: WDJB-MJHT
Press Enter to open https://kosli.example/settings/device in your browser, or open it yourself on any device.

Waiting for you to confirm...
Logged in as jane@example.com.
`, result.output)
		require.Empty(t, server.UserAgents(logintest.MetadataPath)[1:], "the metadata was asked for more than once")
	})
}

func TestLoginWithTheDeviceCodeFlagOverSSHDoesNotOfferToOpenABrowser(t *testing.T) {
	keyring.MockInit()
	synctest.Test(t, func(t *testing.T) {
		run := loginRun{server: logintest.Confirming(1), terminal: true, deviceCode: true, stdin: bytes.NewBufferString("\n")}
		run.env = map[string]string{"SSH_TTY": "/dev/pts/0"}

		result := run.do(t, t.Context())

		require.NoError(t, result.err)
		require.Empty(t, result.opened)
		require.NotContains(t, result.output, "Press Enter")
		require.NotContains(t, result.output, "Logging in with a one-time code")
	})
}

func TestLoginWithNoBrowserFlagUsesAOneTimeCodeAndOpensNothing(t *testing.T) {
	keyring.MockInit()
	synctest.Test(t, func(t *testing.T) {
		server := logintest.Confirming(1)

		result := loginRun{server: server, terminal: true, noBrowser: true, stdin: bytes.NewBufferString("\n")}.do(t, t.Context())

		require.NoError(t, result.err)
		require.Empty(t, result.opened)
		require.Equal(t, `First copy your one-time code: WDJB-MJHT
Then open https://kosli.example/settings/device in a browser on any device.

Waiting for you to confirm...
Logged in as jane@example.com.
`, result.output)
	})
}

func TestLoginOnAHostWithoutTheRedirectUsesAOneTimeCode(t *testing.T) {
	const deviceEndpoint = `"device_authorization_endpoint":"https://kosli.example/oauth/device_authorization"`
	for name, metadata := range map[string]logintest.Answer{
		"metadata that names no authorize page": logintest.JSON(http.StatusOK, `{`+deviceEndpoint+`}`),
		"an authorize page that takes no S256 challenge": logintest.JSON(http.StatusOK,
			`{`+deviceEndpoint+`,"authorization_endpoint":"https://kosli.example/settings/authorize","code_challenge_methods_supported":["plain"]}`),
		"an authorize page that is not a web address": logintest.JSON(http.StatusOK,
			`{`+deviceEndpoint+`,"authorization_endpoint":"file:///Applications/Calculator.app","code_challenge_methods_supported":["S256"]}`),
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			synctest.Test(t, func(t *testing.T) {
				server := logintest.Confirming(1)
				server.Metadata = metadata
				run := atATerminal(server, authorizing())
				run.debug = true

				result := run.do(t, t.Context())

				require.NoError(t, result.err)
				require.Empty(t, result.opened)
				require.Contains(t, result.output,
					"[debug] https://kosli.example does not offer a login by redirect from the browser: logging in with a one-time code\n")
				require.Contains(t, result.output, "First copy your one-time code: WDJB-MJHT\n")
				require.Contains(t, result.output, "Logged in as jane@example.com.\n")
				require.Len(t, server.UserAgents(logintest.MetadataPath), 1, "the metadata was asked for again")
			})
		})
	}
}

func TestLoginOnAHostWithoutTheRedirectSaysNothingOfItWithoutDebug(t *testing.T) {
	keyring.MockInit()
	synctest.Test(t, func(t *testing.T) {
		server := logintest.Confirming(1)
		server.Metadata = logintest.JSON(http.StatusOK, `{"device_authorization_endpoint":"https://kosli.example/oauth/device_authorization"}`)

		result := atATerminal(server, nil).do(t, t.Context())

		require.NoError(t, result.err)
		require.Regexp(t, `^First copy your one-time code: WDJB-MJHT\nPress Enter to open `, result.output)
	})
}

func TestLoginOnAHostWhoseMetadataCannotBeReadEndsAsTheOneTimeCodeLoginDoes(t *testing.T) {
	for name, tc := range map[string]struct {
		metadata logintest.Answer
		want     string
	}{
		"a server with no metadata": {
			metadata: logintest.NoMetadata,
			want:     "https://kosli.example does not offer 'kosli auth login'. Check --host, or use an API token (--api-token or KOSLI_API_TOKEN)",
		},
		"a server that cannot be reached": {
			metadata: logintest.Unreachable("dial tcp: lookup kosli.example: no such host"),
			want:     `could not reach https://kosli.example: Get "https://kosli.example/.well-known/oauth-authorization-server": dial tcp: lookup kosli.example: no such host`,
		},
		"a server that answers with an error": {
			metadata: logintest.HTML(http.StatusServiceUnavailable),
			want:     "https://kosli.example refused the login: HTTP 503 Service Unavailable",
		},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			server := &logintest.Server{Metadata: tc.metadata, Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{logintest.Token}}

			result := atATerminal(server, authorizing()).do(t, t.Context())

			require.EqualError(t, result.err, tc.want)
			require.Empty(t, result.opened)
			require.Empty(t, result.output)
			require.Empty(t, server.DeviceForms())
			require.Empty(t, server.TokenForms())
			requireNothingStored(t, logintest.Host)
		})
	}
}

func TestLoginCarriesOnWhenNoBrowserCanBeOpenedForTheRedirect(t *testing.T) {
	keyring.MockInit()
	// The person then opens the address by hand, and authorizes the login.
	run := atATerminal(logintest.Redirecting(), authorizing())
	run.browserErr = errors.New("exec: \"xdg-open\": executable file not found in $PATH")

	result := run.do(t, t.Context())

	require.NoError(t, result.err)
	require.Contains(t, result.output,
		"Could not open a browser here. Open the address yourself in a browser on this computer, or stop this and run 'kosli auth login --device-code'.\n")
	require.Contains(t, result.output, "Logged in as jane@example.com.")
}

func TestLoginByRedirectNeverPrintsASecretEvenWithDebug(t *testing.T) {
	for name, tc := range map[string]struct {
		server  *logintest.Server
		browser url.Values
	}{
		"confirmed": {server: logintest.Redirecting(), browser: authorizing()},
		"denied":    {server: logintest.Redirecting(), browser: url.Values{"error": {"access_denied"}}},
		"a code that is refused, in an answer that echoes it": {
			server: &logintest.Server{Tokens: []logintest.Answer{
				logintest.JSON(http.StatusBadRequest, `{"error":"invalid_grant","code":"`+logintest.AuthorizationCode+`"}`),
			}},
			browser: authorizing(),
		},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			run := atATerminal(tc.server, tc.browser)
			run.debug = true

			result := run.do(t, t.Context())

			shown := result.output
			if result.err != nil {
				shown += result.err.Error()
			}
			require.Contains(t, shown, "[debug]")
			secrets := []string{logintest.AuthorizationCode, logintest.AccessToken, logintest.RefreshToken}
			for _, form := range tc.server.TokenForms() {
				require.NotEmpty(t, form.Get("code_verifier"))
				secrets = append(secrets, form.Get("code_verifier"))
			}
			for _, secret := range secrets {
				require.NotContains(t, shown, secret)
			}
			require.Contains(t, shown, redirectAddress(t, result.opened[0]))
		})
	}
}

func TestLoginByRedirectThatDoesNotCompleteStoresNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		server  *logintest.Server
		browser url.Values
		want    string
	}{
		"denied in the browser": {
			server:  logintest.Redirecting(),
			browser: url.Values{"error": {"access_denied"}},
			want:    "the login was denied in the browser. Nothing was stored",
		},
		"the server refuses the request and says why": {
			server:  logintest.Redirecting(),
			browser: url.Values{"error": {"invalid_request"}, "error_description": {"The 'code_challenge_method' must be S256"}},
			want:    "https://kosli.example refused the login: invalid_request (The 'code_challenge_method' must be S256). Nothing was stored",
		},
		"the server refuses the code": {
			server: &logintest.Server{Tokens: []logintest.Answer{
				logintest.JSON(http.StatusBadRequest, `{"error":"invalid_grant","error_description":"The authorization code was refused"}`),
			}},
			browser: authorizing(),
			want:    "https://kosli.example refused the login: invalid_grant (The authorization code was refused). Nothing was stored",
		},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()

			result := atATerminal(tc.server, tc.browser).do(t, t.Context())

			require.EqualError(t, result.err, tc.want)
			require.NotContains(t, result.output, "Logged in")
			require.Empty(t, tc.server.DeviceForms(), "a one-time code was asked for after the redirect failed")
			requireNothingStored(t, logintest.Host)
		})
	}
}

func TestLoginRefusesARedirectWithAnotherStateAndThenTakesTheRealOne(t *testing.T) {
	keyring.MockInit()
	server := logintest.Redirecting()
	run := atATerminal(server, authorizing())
	forged := make(chan *logintest.Shown, 1)
	// Another page in the browser finds the port before the person authorizes.
	run.beforeBrowser = func(address string) {
		page, _ := logintest.Return(address, url.Values{"code": {"forged"}, "state": {"another"}})
		forged <- page
	}

	result := run.do(t, t.Context())

	require.NoError(t, result.err)
	require.Equal(t, http.StatusBadRequest, (<-forged).Status)
	require.Contains(t, result.output, "Logged in as jane@example.com.")
	require.Len(t, server.TokenForms(), 1)
	require.Equal(t, logintest.AuthorizationCode, server.TokenForms()[0].Get("code"))
}

func TestLoginThatSawOnlyARedirectWithAnotherStateSaysSoAndStoresNothing(t *testing.T) {
	keyring.MockInit()
	server := logintest.Redirecting()
	run := atATerminal(server, url.Values{"code": {logintest.AuthorizationCode}, "state": {"another"}})
	run.redirectWait = 300 * time.Millisecond

	result := run.do(t, t.Context())

	require.EqualError(t, result.err,
		"the browser did not come back with a login in time, and a redirect with a 'state' that is not this login's was refused: "+
			"'kosli auth login' waited 300ms. Nothing was stored. "+
			"Run it again, or run 'kosli auth login --device-code' to confirm with a one-time code instead")
	require.Empty(t, server.TokenForms())
	require.Empty(t, server.DeviceForms())
	requireNothingStored(t, logintest.Host)
}

func TestLoginNeverSendsTheBrowserToAnotherHostNorFallsBackToACode(t *testing.T) {
	keyring.MockInit()
	server := logintest.Confirming(0)
	server.Metadata = logintest.JSON(http.StatusOK, `{
		"device_authorization_endpoint":"https://kosli.example/oauth/device_authorization",
		"authorization_endpoint":"https://other.example/settings/authorize",
		"code_challenge_methods_supported":["S256"]}`)

	result := atATerminal(server, authorizing()).do(t, t.Context())

	require.EqualError(t, result.err,
		"https://kosli.example does not offer 'kosli auth login' itself: its metadata sends a login to https://other.example, which is another address. "+
			"Check --host, or use an API token (--api-token or KOSLI_API_TOKEN)")
	require.Empty(t, result.opened)
	require.Empty(t, result.output)
	require.Empty(t, server.DeviceForms())
	requireNothingStored(t, logintest.Host)
}

func TestLoginGivesUpWhenTheBrowserNeverComesBack(t *testing.T) {
	keyring.MockInit()
	server := logintest.Redirecting()
	run := atATerminal(server, nil)
	run.redirectWait = 50 * time.Millisecond

	result := run.do(t, t.Context())

	require.EqualError(t, result.err,
		"the browser did not come back with a login in time: 'kosli auth login' waited 50ms. Nothing was stored. "+
			"Run it again, or run 'kosli auth login --device-code' to confirm with a one-time code instead")
	require.Contains(t, result.output, "Waiting for you to confirm...")
	require.Empty(t, server.TokenForms())
	require.Empty(t, server.DeviceForms())
	requireNothingStored(t, logintest.Host)
}

func TestLoginByRedirectInterruptedWhileWaitingStoresNothing(t *testing.T) {
	keyring.MockInit()
	// Cancelling the context is what Ctrl+C does to the command.
	ctx, interrupt := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, interrupt)

	result := atATerminal(logintest.Redirecting(), nil).do(t, ctx)

	require.EqualError(t, result.err, "the login was cancelled. Nothing was stored")
	requireNothingStored(t, logintest.Host)
	_, err := logintest.Return(result.opened[0], authorizing())
	require.ErrorContains(t, err, "connection refused", "the port was left open")
}

func TestLoginByRedirectThatFailsLeavesAnEarlierLoginAsItWas(t *testing.T) {
	keyring.MockInit()
	earlier := &login.Login{AccessToken: "earlier", RefreshToken: "earlier-refresh", LoginName: "earlier@example.com"}
	require.NoError(t, login.Save(logintest.Host, earlier))

	result := atATerminal(logintest.Redirecting(), url.Values{"error": {"access_denied"}}).do(t, t.Context())

	require.Error(t, result.err)
	stored, err := login.Load(logintest.Host)
	require.NoError(t, err)
	require.Equal(t, earlier, stored)
}

func TestLoginHelpDescribesBothWaysToLogIn(t *testing.T) {
	runTestCmd(t, []cmdTestCase{
		{
			name:        "the default is the browser on this computer",
			cmd:         "auth login --help",
			goldenRegex: `(?s)opens a page on the Kosli host in your browser.*kosli auth login --device-code.*--device-code\s+\[optional\] Log in with a one-time code.*--no-browser\s+\[optional\] Open no browser`,
		},
		{
			name:        "there is no --web",
			wantError:   true,
			cmd:         "auth login --web",
			goldenRegex: `unknown flag: --web`,
		},
	})
}
