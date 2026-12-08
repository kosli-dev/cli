package login

import (
	"context"
	"net/http"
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

func TestAnAccessTokenAboutToExpireIsRefreshed(t *testing.T) {
	storedLogin(t, 30*time.Second)
	server := logintest.Refreshing(logintest.Refreshed)

	token, err := Token(context.Background(), logintest.Host, server.Client())
	require.NoError(t, err)
	require.Equal(t, logintest.NewAccessToken, token)
}

func TestAnAccessTokenWithTimeLeftIsUsedWithoutAskingTheServer(t *testing.T) {
	storedLogin(t, 5*time.Minute)
	server := logintest.Refreshing(logintest.Refreshed)

	token, err := Token(context.Background(), logintest.Host, server.Client())
	require.NoError(t, err)
	require.Equal(t, logintest.AccessToken, token)
	require.Zero(t, server.Requests())
}

func TestALoginStoredWithNoLifetimeIsNeverRefreshed(t *testing.T) {
	keyring.MockInit()
	stored := aLogin()
	stored.ExpiresAt = time.Time{}
	require.NoError(t, Save(logintest.Host, stored))
	server := logintest.Refreshing(logintest.Refreshed)

	token, err := Token(context.Background(), logintest.Host, server.Client())
	require.NoError(t, err)
	require.Equal(t, logintest.AccessToken, token)
	require.Zero(t, server.Requests())
}

func TestARefreshKeepsWhoLoggedIn(t *testing.T) {
	storedLogin(t, -time.Minute)

	_, err := Token(context.Background(), logintest.Host, logintest.Refreshing(logintest.Refreshed).Client())
	require.NoError(t, err)

	stored, err := Load(logintest.Host)
	require.NoError(t, err)
	require.Equal(t, aLogin().LoginName, stored.LoginName)
}

func TestARefusedRefreshHasEndedTheLoginAndLeavesTheStoreAsItWas(t *testing.T) {
	before := storedLogin(t, -time.Minute)

	_, err := Token(context.Background(), logintest.Host, logintest.Refreshing(logintest.OAuthError("invalid_grant")).Client())
	require.ErrorIs(t, err, ErrLoginEnded)

	stored, err := Load(logintest.Host)
	require.NoError(t, err)
	require.Equal(t, before, stored)
}

func TestAnExpiredLoginWithNoRefreshTokenHasEndedWithoutAskingTheServer(t *testing.T) {
	keyring.MockInit()
	stored := aLogin()
	stored.ExpiresAt = time.Now().Add(-time.Minute).UTC()
	stored.RefreshToken = ""
	require.NoError(t, Save(logintest.Host, stored))
	server := logintest.Refreshing(logintest.Refreshed)

	_, err := Token(context.Background(), logintest.Host, server.Client())
	require.ErrorIs(t, err, ErrLoginEnded)
	require.Zero(t, server.Requests())
}

func TestARefreshThatReachesNoServerKeepsTheLogin(t *testing.T) {
	before := storedLogin(t, -time.Minute)

	_, err := Token(context.Background(), logintest.Host, logintest.Refreshing(logintest.Unreachable("connection refused")).Client())
	var unreachable *UnreachableError
	require.ErrorAs(t, err, &unreachable)

	stored, err := Load(logintest.Host)
	require.NoError(t, err)
	require.Equal(t, before, stored)
}

func TestARefreshRefusedForAnotherReasonSaysWhyAndQuotesNoBody(t *testing.T) {
	storedLogin(t, -time.Minute)
	answer := logintest.JSON(http.StatusBadRequest, `{"error":"invalid_client","error_description":"unknown client","echo":"`+logintest.RefreshToken+`"}`)

	_, err := Token(context.Background(), logintest.Host, logintest.Refreshing(answer).Client())
	var refused *RefusedError
	require.ErrorAs(t, err, &refused)
	require.Equal(t, "invalid_client", refused.Code)
	require.NotContains(t, err.Error(), logintest.RefreshToken)
}
