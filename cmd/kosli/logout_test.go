package main

import (
	"bytes"
	"context"
	"net/http"
	"testing"
	"time"

	log "github.com/kosli-dev/cli/internal/logger"
	"github.com/kosli-dev/cli/internal/login"
	"github.com/kosli-dev/cli/internal/login/logintest"
	"github.com/kosli-dev/cli/internal/security"
	"github.com/stretchr/testify/require"
	keyring "github.com/zalando/go-keyring"
)

// logoutRun is one run of kosli auth logout against a stand-in server.
type logoutRun struct {
	server *logintest.Server
	// host is the value of --host. It defaults to the stand-in's host.
	host   string
	dryRun bool
	debug  bool
	// ctx defaults to one that is never done.
	ctx context.Context
}

func (r logoutRun) do(t *testing.T) (string, error) {
	t.Helper()
	output := new(bytes.Buffer)
	originalLogger, originalGlobal, originalClient := logger, global, loginHTTPClient
	defer func() { logger, global, loginHTTPClient = originalLogger, originalGlobal, originalClient }()

	host := r.host
	if host == "" {
		host = logintest.Host
	}
	logger = log.NewLogger(output, output, r.debug)
	global = &GlobalOpts{Host: host, DryRun: r.dryRun, Debug: r.debug}
	loginHTTPClient = func() *http.Client { return r.server.Client() }

	ctx := r.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	err := new(logoutOptions).run(ctx)
	return output.String(), err
}

func storeALogin(t *testing.T) {
	t.Helper()
	require.NoError(t, login.Save(logintest.Host, &login.Login{
		AccessToken:  logintest.AccessToken,
		ExpiresAt:    time.Now().Add(time.Hour).UTC(),
		RefreshToken: logintest.RefreshToken,
		LoginName:    logintest.LoginName,
	}))
}

func TestLogoutRevokesTheLoginAndForgetsIt(t *testing.T) {
	keyring.MockInit()
	storeALogin(t)
	server := logintest.Revoking(logintest.Revoked)

	output, err := logoutRun{server: server}.do(t)

	require.NoError(t, err)
	require.Equal(t, "Logged out of https://kosli.example.\n", output)
	require.Len(t, server.RevokeForms(), 1)
	require.Equal(t, logintest.RefreshToken, server.RevokeForms()[0].Get("token"))
	requireNothingStored(t, logintest.Host)
}

func TestLogoutThatCannotRevokeStillForgetsTheLoginAndSaysSo(t *testing.T) {
	for name, tc := range map[string]struct {
		answer logintest.Answer
		why    string
	}{
		"unreachable": {
			answer: logintest.Unreachable("connection refused"),
			why:    "could not reach https://kosli.example: Post \"https://kosli.example/oauth/revoke\": connection refused",
		},
		"refused": {
			answer: logintest.JSON(http.StatusBadRequest, `{"error":"invalid_client"}`),
			why:    "https://kosli.example refused the login: invalid_client",
		},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			storeALogin(t)

			output, err := logoutRun{server: logintest.Revoking(tc.answer)}.do(t)

			require.Empty(t, output)
			require.EqualError(t, err, "the login was removed from this machine, but it was not revoked ("+
				tc.why+"). Until it ends, a copy of it made elsewhere can still be used")
			requireNothingStored(t, logintest.Host)
		})
	}
}

func TestLogoutThatIsInterruptedKeepsTheLogin(t *testing.T) {
	keyring.MockInit()
	storeALogin(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := logoutRun{server: logintest.Revoking(logintest.Revoked), ctx: ctx}.do(t)

	require.EqualError(t, err, "the logout was interrupted. Nothing was removed")
	_, err = login.Load(logintest.Host)
	require.NoError(t, err)
}

func TestLogoutRemovesAStoredLoginThatCannotBeRead(t *testing.T) {
	keyring.MockInit()
	require.NoError(t, security.SetSecretInCredentialsStore("kosli-login "+logintest.Host, "not a login"))
	server := logintest.Revoking(logintest.Revoked)

	output, err := logoutRun{server: server}.do(t)

	require.NoError(t, err)
	require.Equal(t, "The login stored for https://kosli.example could not be read, so it was removed without being revoked.\n", output)
	require.Zero(t, server.Requests())
	requireNothingStored(t, logintest.Host)
}

func TestLogoutWithNoLoginStoredAsksNobody(t *testing.T) {
	keyring.MockInit()
	server := logintest.Revoking(logintest.Revoked)

	output, err := logoutRun{server: server}.do(t)

	require.NoError(t, err)
	require.Equal(t, "Not logged in to https://kosli.example.\n", output)
	require.Zero(t, server.Requests())
}

func TestLogoutInADryRunDoesNothing(t *testing.T) {
	keyring.MockInit()
	storeALogin(t)
	server := logintest.Revoking(logintest.Revoked)

	output, err := logoutRun{server: server, dryRun: true}.do(t)

	require.NoError(t, err)
	require.Equal(t, "This is a dry run: not logging out of https://kosli.example\n", output)
	require.Zero(t, server.Requests())
	_, err = login.Load(logintest.Host)
	require.NoError(t, err)
}

func TestLogoutRefusesMoreThanOneHost(t *testing.T) {
	keyring.MockInit()
	server := logintest.Revoking(logintest.Revoked)

	_, err := logoutRun{server: server, host: "https://app.kosli.com,https://app.us.kosli.com"}.do(t)

	require.EqualError(t, err,
		"'kosli auth logout' logs out of one host at a time, and --host names 2. Run it once for each host, with --host")
	require.Zero(t, server.Requests())
}

func TestLogoutNeverPrintsATokenEvenWithDebug(t *testing.T) {
	keyring.MockInit()
	storeALogin(t)

	output, err := logoutRun{server: logintest.Revoking(logintest.Revoked), debug: true}.do(t)

	require.NoError(t, err)
	require.Contains(t, output, "[debug]")
	for _, secret := range []string{logintest.AccessToken, logintest.RefreshToken} {
		require.NotContains(t, output, secret)
	}
}

func TestLogoutCommand(t *testing.T) {
	keyring.MockInit()

	runTestCmd(t, []cmdTestCase{
		{
			name:        "has help of its own, which says an access token outlives it",
			cmd:         "auth logout --help",
			goldenRegex: `(?s)Log out of Kosli.*until it expires`,
		},
		{
			name:        "takes no arguments",
			wantError:   true,
			cmd:         "auth logout now",
			goldenRegex: `unknown command "now" for "kosli auth logout"`,
		},
		{
			name:        "runs against the host it is given",
			cmd:         "auth logout --host https://kosli.example",
			goldenRegex: `Not logged in to https://kosli.example`,
		},
	})
}

func TestLogoutIsHiddenWhileLoginIsUnannounced(t *testing.T) {
	_, help, _, _, err := executeCommandC("auth --help")

	require.NoError(t, err)
	require.Contains(t, help, authDesc)
	require.NotRegexp(t, `(?m)^\s+logout\s`, help)
}
