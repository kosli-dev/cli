package login

import (
	"context"
	"testing"

	"github.com/kosli-dev/cli/internal/login/logintest"
	"github.com/stretchr/testify/require"
	keyring "github.com/zalando/go-keyring"
)

func TestTokenIsTheStoredAccessTokenForTheHost(t *testing.T) {
	keyring.MockInit()
	require.NoError(t, Save(logintest.Host, aLogin()))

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
