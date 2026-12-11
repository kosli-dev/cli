package main

import (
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
