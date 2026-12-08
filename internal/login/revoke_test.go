package login

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"

	"github.com/kosli-dev/cli/internal/login/logintest"
	"github.com/stretchr/testify/require"
	keyring "github.com/zalando/go-keyring"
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

// undeletable is a credentials store that holds logins but cannot remove them.
type undeletable struct{ systemStore }

func (undeletable) delete(string) error { return errors.New("the keychain is locked") }

func TestLogoutThatCannotRemoveTheLoginSaysWhetherItWasRevoked(t *testing.T) {
	for name, tc := range map[string]struct {
		answer logintest.Answer
		want   string
	}{
		"revoked": {
			answer: logintest.Revoked,
			want: "the login was revoked, but it could not be removed from this machine: " +
				"the system credentials store cannot be used: the keychain is locked",
		},
		"not revoked": {
			answer: logintest.HTML(http.StatusBadGateway),
			want: "the login was neither revoked (https://kosli.example refused the login: HTTP 502 Bad Gateway) " +
				"nor removed from this machine: the system credentials store cannot be used: the keychain is locked",
		},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			original := credentials
			credentials = undeletable{}
			t.Cleanup(func() { credentials = original })
			require.NoError(t, Save(logintest.Host, aLogin()))

			err := Logout(context.Background(), logintest.Host, logintest.Revoking(tc.answer).Client())

			require.EqualError(t, err, tc.want)
		})
	}
}
