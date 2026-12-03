package login

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestStartAsksTheHostForACodeAsTheKosliCLI(t *testing.T) {
	server := &stubServer{device: deviceAnswer}

	code, err := NewFlow(testHost+"/", server.client()).Start(context.Background())

	require.NoError(t, err)
	require.Equal(t, "WDJB-MJHT", code.UserCode)
	require.Equal(t, "https://kosli.example/settings/device", code.VerificationURI)
	require.Equal(t, "https://kosli.example/settings/device?user_code=WDJB-MJHT", code.VerificationURIComplete)
	require.Len(t, server.deviceForms, 1)
	require.Equal(t, "kosli-cli", server.deviceForms[0].Get("client_id"))
	require.Empty(t, server.deviceForms[0].Get("scope"))
}

func TestStartOnAServerWithoutTheFlow(t *testing.T) {
	for name, device := range map[string]answer{
		"not found":                               {status: http.StatusNotFound, contentType: "text/html", body: "<html>404</html>"},
		"sign-in page after a redirect":           {status: http.StatusOK, contentType: "text/html", body: "<html>Sign in</html>"},
		"JSON that is not a device authorization": jsonAnswer(http.StatusOK, `{"hello":"world"}`),
	} {
		t.Run(name, func(t *testing.T) {
			server := &stubServer{device: device}

			_, err := NewFlow(testHost, server.client()).Start(context.Background())

			var notOffered *NotOfferedError
			require.ErrorAs(t, err, &notOffered)
			require.Contains(t, err.Error(), testHost)
			require.Contains(t, err.Error(), "does not offer")
			require.NotContains(t, err.Error(), "<html>")
		})
	}
}

func TestStartRefusedByTheServerIsReportedByItsCodeOnly(t *testing.T) {
	server := &stubServer{device: jsonAnswer(http.StatusUnauthorized,
		`{"error":"invalid_client","error_description":"unknown client","secret":"body-never-shown"}`)}

	_, err := NewFlow(testHost, server.client()).Start(context.Background())

	var refused *RefusedError
	require.ErrorAs(t, err, &refused)
	require.Contains(t, err.Error(), "invalid_client")
	require.Contains(t, err.Error(), "unknown client")
	require.NotContains(t, err.Error(), "body-never-shown")
}

func TestStartWhenTheServerCannotBeReached(t *testing.T) {
	server := &stubServer{device: answer{err: errors.New("connection refused")}}

	_, err := NewFlow(testHost, server.client()).Start(context.Background())

	var unreachable *UnreachableError
	require.ErrorAs(t, err, &unreachable)
	require.Contains(t, err.Error(), "could not reach "+testHost)
	require.Contains(t, err.Error(), "connection refused")
}

// waitFor starts the flow against server and waits for its outcome inside a
// synctest bubble, so the polling interval passes on a fake clock.
func waitFor(t *testing.T, server *stubServer, check func(login *Login, err error, start time.Time)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		flow := NewFlow(testHost, server.client())
		code, err := flow.Start(t.Context())
		require.NoError(t, err)
		start := time.Now()

		login, err := flow.Wait(t.Context(), code)

		check(login, err, start)
	})
}

func TestWaitPollsUntilTheLoginIsConfirmed(t *testing.T) {
	server := &stubServer{device: deviceAnswer, tokens: []answer{pending, pending, tokenAnswer}}

	waitFor(t, server, func(login *Login, err error, start time.Time) {
		require.NoError(t, err)
		require.Equal(t, &Login{
			AccessToken:  testAccess,
			ExpiresAt:    time.Now().Add(900 * time.Second).UTC(),
			RefreshToken: testRefresh,
			LoginName:    "jane@example.com",
		}, login)
		require.Equal(t, []time.Duration{5 * time.Second, 5 * time.Second, 5 * time.Second}, server.pollGaps(start))
		form := server.tokenForms[0]
		require.Equal(t, "kosli-cli", form.Get("client_id"))
		require.Equal(t, "urn:ietf:params:oauth:grant-type:device_code", form.Get("grant_type"))
		require.Equal(t, testDeviceCode, form.Get("device_code"))
	})
}

func TestWaitSlowsDownByFiveSecondsWhenTold(t *testing.T) {
	server := &stubServer{device: deviceAnswer, tokens: []answer{pending, oauthError("slow_down"), pending, tokenAnswer}}

	waitFor(t, server, func(login *Login, err error, start time.Time) {
		require.NoError(t, err)
		require.Equal(t,
			[]time.Duration{5 * time.Second, 5 * time.Second, 10 * time.Second, 10 * time.Second},
			server.pollGaps(start))
	})
}

func TestWaitWhenTheLoginIsDenied(t *testing.T) {
	server := &stubServer{device: deviceAnswer, tokens: []answer{pending, oauthError("access_denied")}}

	waitFor(t, server, func(login *Login, err error, start time.Time) {
		require.ErrorIs(t, err, ErrDenied)
		require.Nil(t, login)
		require.Len(t, server.pollTimes, 2)
	})
}

func TestWaitWhenTheServerSaysTheCodeExpired(t *testing.T) {
	server := &stubServer{device: deviceAnswer, tokens: []answer{pending, oauthError("expired_token")}}

	waitFor(t, server, func(login *Login, err error, start time.Time) {
		require.ErrorIs(t, err, ErrExpired)
		require.Nil(t, login)
	})
}

func TestWaitStopsPollingWhenTheCodeLifetimeHasPassed(t *testing.T) {
	server := &stubServer{device: deviceAnswer, tokens: []answer{pending}}

	waitFor(t, server, func(login *Login, err error, start time.Time) {
		require.ErrorIs(t, err, ErrExpired)
		require.Equal(t, 600*time.Second, time.Since(start))
	})
}

func TestWaitCancelledPartWay(t *testing.T) {
	server := &stubServer{device: deviceAnswer, tokens: []answer{pending}}

	synctest.Test(t, func(t *testing.T) {
		flow := NewFlow(testHost, server.client())
		code, err := flow.Start(t.Context())
		require.NoError(t, err)
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			time.Sleep(12 * time.Second)
			cancel()
		}()

		login, err := flow.Wait(ctx, code)

		require.ErrorIs(t, err, ErrCancelled)
		require.Nil(t, login)
		require.Len(t, server.pollTimes, 2)
	})
}

func TestWaitWhenTheServerStopsAnswering(t *testing.T) {
	server := &stubServer{device: deviceAnswer, tokens: []answer{pending, {err: errors.New("connection reset")}}}

	waitFor(t, server, func(login *Login, err error, start time.Time) {
		var unreachable *UnreachableError
		require.ErrorAs(t, err, &unreachable)
		require.Contains(t, err.Error(), "connection reset")
	})
}

func TestWaitRefusedForAnotherReasonNeverShowsTheAnswerBody(t *testing.T) {
	for name, token := range map[string]answer{
		"an OAuth error": jsonAnswer(http.StatusBadRequest, `{"error":"invalid_grant","device_code":"`+testDeviceCode+`"}`),
		"not OAuth":      {status: http.StatusInternalServerError, contentType: "text/html", body: "<html>" + testDeviceCode + "</html>"},
	} {
		t.Run(name, func(t *testing.T) {
			server := &stubServer{device: deviceAnswer, tokens: []answer{token}}

			waitFor(t, server, func(login *Login, err error, start time.Time) {
				var refused *RefusedError
				require.ErrorAs(t, err, &refused)
				require.NotContains(t, err.Error(), testDeviceCode)
				require.NotContains(t, err.Error(), "<html>")
			})
		})
	}
}

func TestWaitWithoutALoginNameStillLogsIn(t *testing.T) {
	server := &stubServer{device: deviceAnswer, tokens: []answer{
		jsonAnswer(http.StatusOK, `{"access_token":"`+testAccess+`","token_type":"Bearer","expires_in":900,"refresh_token":"`+testRefresh+`"}`),
	}}

	waitFor(t, server, func(login *Login, err error, start time.Time) {
		require.NoError(t, err)
		require.Empty(t, login.LoginName)
		require.Equal(t, testAccess, login.AccessToken)
	})
}

func TestTheCodeDoesNotPrintItsDeviceCode(t *testing.T) {
	server := &stubServer{device: deviceAnswer}

	code, err := NewFlow(testHost, server.client()).Start(context.Background())

	require.NoError(t, err)
	require.NotContains(t, code.String(), testDeviceCode)
}
