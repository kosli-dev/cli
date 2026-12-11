package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"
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

func TestLoginWebOpensTheBrowserAndStoresTheLoginWithNothingToType(t *testing.T) {
	keyring.MockInit()
	server := logintest.Redirecting()

	result := loginRun{server: server, web: true, browser: authorizing()}.do(t, t.Context())

	require.NoError(t, result.err)
	require.Len(t, result.opened, 1)
	require.Regexp(t, `^https://kosli\.example/settings/authorize\?`, result.opened[0])
	require.Equal(t, `Opening this address in your browser, to log in to https://kosli.example:
`+result.opened[0]+`
If no browser opens, open the address yourself in a browser on this computer.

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

// redirectAddress is where the authorize page at address sends the browser back to.
func redirectAddress(t *testing.T, address string) string {
	t.Helper()
	asked, err := url.Parse(address)
	require.NoError(t, err)
	return asked.Query().Get("redirect_uri")
}

func TestLoginWebWithNoBrowserFlagPrintsTheAddressAndOpensNothing(t *testing.T) {
	keyring.MockInit()

	result := loginRun{server: logintest.Redirecting(), web: true, noBrowser: true, redirectWait: 50 * time.Millisecond}.do(t, t.Context())

	require.ErrorIs(t, result.err, login.ErrNoRedirect)
	require.Empty(t, result.opened)
	require.Regexp(t, `^Open this address in a browser on this computer, to log in to https://kosli\.example:
https://kosli\.example/settings/authorize\?\S+

Waiting for you to confirm\.\.\.
$`, result.output)
}

func TestLoginWebCarriesOnWhenNoBrowserCanBeOpened(t *testing.T) {
	keyring.MockInit()

	// The person then opens the address by hand, and authorizes the login.
	result := loginRun{
		server:     logintest.Redirecting(),
		web:        true,
		browserErr: errors.New("exec: \"xdg-open\": executable file not found in $PATH"),
		browser:    authorizing(),
	}.do(t, t.Context())

	require.NoError(t, result.err)
	require.Contains(t, result.output, "Could not open a browser here. Open the address yourself, in a browser on this computer.\n")
	require.Contains(t, result.output, "Logged in as jane@example.com.")
}

func TestLoginWebNeverPrintsASecretEvenWithDebug(t *testing.T) {
	for name, tc := range map[string]struct {
		server  *logintest.Server
		browser url.Values
	}{
		"confirmed": {server: logintest.Redirecting(), browser: authorizing()},
		"denied":    {server: logintest.Redirecting(), browser: url.Values{"error": {"access_denied"}}},
		"a code that is refused, in an answer that echoes it": {
			server: &logintest.Server{Metadata: logintest.Metadata, Tokens: []logintest.Answer{
				logintest.JSON(http.StatusBadRequest, `{"error":"invalid_grant","code":"`+logintest.AuthorizationCode+`"}`),
			}},
			browser: authorizing(),
		},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()

			result := loginRun{server: tc.server, web: true, browser: tc.browser, debug: true}.do(t, t.Context())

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

func TestLoginWebCommand(t *testing.T) {
	keyring.MockInit()
	server := &logintest.Server{Metadata: logintest.NoMetadata}
	original := loginHTTPClient
	loginHTTPClient = func() *http.Client { return server.Client() }
	defer func() { loginHTTPClient = original }()

	runTestCmd(t, []cmdTestCase{
		{
			name:        "is in the help",
			cmd:         "login --help",
			goldenRegex: `(?s)kosli login --web.*--web\s+\[optional\] Log in with no code to copy`,
		},
		{
			name:        "runs against the host it is given",
			wantError:   true,
			cmd:         "login --web --host https://kosli.example",
			goldenRegex: `https://kosli.example does not offer a login by redirect from the browser`,
		},
	})
}

func TestLoginWebThatDoesNotCompleteStoresNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		server  *logintest.Server
		browser url.Values
		want    string
	}{
		"the browser comes back with another state": {
			server:  logintest.Redirecting(),
			browser: url.Values{"code": {logintest.AuthorizationCode}, "state": {"another"}},
			want:    "the browser came back with a 'state' that is not this login's, so what it brought was not used. Nothing was stored",
		},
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
			server: &logintest.Server{Metadata: logintest.Metadata, Tokens: []logintest.Answer{
				logintest.JSON(http.StatusBadRequest, `{"error":"invalid_grant","error_description":"The authorization code was refused"}`),
			}},
			browser: authorizing(),
			want:    "https://kosli.example refused the login: invalid_grant (The authorization code was refused). Nothing was stored",
		},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()

			result := loginRun{server: tc.server, web: true, browser: tc.browser}.do(t, t.Context())

			require.EqualError(t, result.err, tc.want)
			require.NotContains(t, result.output, "Logged in")
			requireNothingStored(t, logintest.Host)
		})
	}
}

func TestLoginWebOnAServerWithoutTheFlowOpensNoBrowser(t *testing.T) {
	const useACode = "https://kosli.example does not offer a login by redirect from the browser. " +
		"Run 'kosli login' without --web to confirm with a one-time code instead"
	for name, tc := range map[string]struct {
		metadata logintest.Answer
		want     string
	}{
		"a server with no metadata": {
			metadata: logintest.HTML(http.StatusNotFound),
			want:     useACode,
		},
		"metadata that names no authorize page": {
			metadata: logintest.JSON(http.StatusOK, `{"issuer":"https://kosli.example","token_endpoint":"https://kosli.example/oauth/token"}`),
			want:     useACode,
		},
		"an authorize page that is not a web address": {
			metadata: logintest.JSON(http.StatusOK, `{"authorization_endpoint":"file:///Applications/Calculator.app","code_challenge_methods_supported":["S256"]}`),
			want:     useACode,
		},
		"a server that cannot be reached": {
			metadata: logintest.Unreachable("dial tcp: lookup kosli.example: no such host"),
			want:     `could not reach https://kosli.example: Get "https://kosli.example/.well-known/oauth-authorization-server": dial tcp: lookup kosli.example: no such host`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			server := &logintest.Server{Metadata: tc.metadata, Tokens: []logintest.Answer{logintest.Token}}

			result := loginRun{server: server, web: true, browser: authorizing()}.do(t, t.Context())

			require.EqualError(t, result.err, tc.want)
			require.Empty(t, result.opened)
			require.Empty(t, result.output)
			require.Empty(t, server.TokenForms())
			requireNothingStored(t, logintest.Host)
		})
	}
}

func TestLoginWebGivesUpWhenTheBrowserNeverComesBack(t *testing.T) {
	keyring.MockInit()
	server := logintest.Redirecting()

	result := loginRun{server: server, web: true, redirectWait: 50 * time.Millisecond}.do(t, t.Context())

	require.EqualError(t, result.err,
		"the browser did not come back with a login in time: 'kosli login --web' waited 50ms. Nothing was stored. "+
			"Run it again, or run 'kosli login' to confirm with a one-time code instead")
	require.Contains(t, result.output, "Waiting for you to confirm...")
	require.Empty(t, server.TokenForms())
	requireNothingStored(t, logintest.Host)
}

func TestLoginWebInterruptedWhileWaitingStoresNothing(t *testing.T) {
	keyring.MockInit()
	// Cancelling the context is what Ctrl+C does to the command.
	ctx, interrupt := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, interrupt)

	result := loginRun{server: logintest.Redirecting(), web: true}.do(t, ctx)

	require.EqualError(t, result.err, "the login was cancelled. Nothing was stored")
	requireNothingStored(t, logintest.Host)
	_, err := logintest.Return(result.opened[0], authorizing())
	require.ErrorContains(t, err, "connection refused", "the port was left open")
}

func TestLoginWebThatFailsLeavesAnEarlierLoginAsItWas(t *testing.T) {
	keyring.MockInit()
	earlier := &login.Login{AccessToken: "earlier", RefreshToken: "earlier-refresh", LoginName: "earlier@example.com"}
	require.NoError(t, login.Save(logintest.Host, earlier))

	result := loginRun{server: logintest.Redirecting(), web: true, browser: url.Values{"error": {"access_denied"}}}.do(t, t.Context())

	require.Error(t, result.err)
	stored, err := login.Load(logintest.Host)
	require.NoError(t, err)
	require.Equal(t, earlier, stored)
}
