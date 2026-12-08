package login

import (
	"context"
	"net/http"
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

func TestRevokeSaysWhenTheHostCannotBeReached(t *testing.T) {
	server := logintest.Revoking(logintest.Unreachable("connection refused"))

	err := NewFlow(logintest.Host, server.Client()).Revoke(context.Background(), aLogin())

	var unreachable *UnreachableError
	require.ErrorAs(t, err, &unreachable)
	require.Equal(t, logintest.Host, unreachable.Host)
}

func TestRevokeSaysWhatTheHostRefusedWith(t *testing.T) {
	for name, tc := range map[string]struct {
		answer logintest.Answer
		want   RefusedError
	}{
		"an OAuth error": {
			answer: logintest.JSON(http.StatusBadRequest, `{"error":"invalid_client","error_description":"Unknown client"}`),
			want:   RefusedError{Host: logintest.Host, Status: 400, Code: "invalid_client", Description: "Unknown client"},
		},
		"a page that is not OAuth's": {
			answer: logintest.HTML(http.StatusNotFound),
			want:   RefusedError{Host: logintest.Host, Status: 404},
		},
	} {
		t.Run(name, func(t *testing.T) {
			server := logintest.Revoking(tc.answer)

			err := NewFlow(logintest.Host, server.Client()).Revoke(context.Background(), aLogin())

			var refused *RefusedError
			require.ErrorAs(t, err, &refused)
			require.Equal(t, tc.want, *refused)
		})
	}
}

func TestRevokeThatIsInterruptedSaysSo(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := NewFlow(logintest.Host, logintest.Revoking(logintest.Revoked).Client()).Revoke(ctx, aLogin())

	require.ErrorIs(t, err, ErrCancelled)
}
