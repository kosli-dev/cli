package login

import (
	"context"
	"net/url"
	"testing"

	"github.com/kosli-dev/cli/internal/login/logintest"
	"github.com/stretchr/testify/require"
)

func TestRevokeHandsBackTheRefreshTokenAsRFC7009Says(t *testing.T) {
	server := logintest.Revoking(logintest.Revoked)

	err := NewFlow(logintest.Host, server.Client()).Revoke(context.Background(), aLogin())

	require.NoError(t, err)
	require.Equal(t, []url.Values{{
		"token":           {logintest.RefreshToken},
		"token_type_hint": {"refresh_token"},
		"client_id":       {ClientID},
	}}, server.RevokeForms())
}
