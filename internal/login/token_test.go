package login

import (
	"context"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/login/logintest"
	"github.com/stretchr/testify/require"
	keyring "github.com/zalando/go-keyring"
)

func storedLogin(t *testing.T, expiresIn time.Duration) *Login {
	t.Helper()
	keyring.MockInit()
	stored := aLogin()
	stored.ExpiresAt = time.Now().Add(expiresIn).UTC()
	require.NoError(t, Save(logintest.Host, stored))
	return stored
}

func TestTokenIsTheStoredAccessTokenForTheHost(t *testing.T) {
	storedLogin(t, time.Hour)

	token, err := Token(context.Background(), logintest.Host, new(logintest.Server).Client())
	require.NoError(t, err)
	require.Equal(t, logintest.AccessToken, token)
}

func TestTokenForAHostWithNoLoginIsNotLoggedIn(t *testing.T) {
	keyring.MockInit()
	require.NoError(t, Save("https://other.example", aLogin()))

	_, err := Token(context.Background(), logintest.Host, new(logintest.Server).Client())
	require.ErrorIs(t, err, ErrNotLoggedIn)
}

func TestAnExpiredAccessTokenIsRefreshedAndTheNewPairStored(t *testing.T) {
	storedLogin(t, -time.Minute)
	server := logintest.Refreshing(logintest.Refreshed)

	token, err := Token(context.Background(), logintest.Host, server.Client())
	require.NoError(t, err)
	require.Equal(t, logintest.NewAccessToken, token)

	forms := server.TokenForms()
	require.Len(t, forms, 1)
	require.Equal(t, "refresh_token", forms[0].Get("grant_type"))
	require.Equal(t, logintest.RefreshToken, forms[0].Get("refresh_token"))
	require.Equal(t, ClientID, forms[0].Get("client_id"))

	stored, err := Load(logintest.Host)
	require.NoError(t, err)
	require.Equal(t, logintest.NewAccessToken, stored.AccessToken)
	require.Equal(t, logintest.NewRefreshToken, stored.RefreshToken)
	require.WithinDuration(t, time.Now().Add(logintest.TokenLifetime), stored.ExpiresAt, 5*time.Second)
}
