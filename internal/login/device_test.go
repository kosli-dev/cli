package login

import (
	"context"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kosli-dev/cli/internal/login/logintest"
	"github.com/kosli-dev/cli/internal/requests"
	"github.com/stretchr/testify/require"
)

func TestStartAsksTheHostForACodeAsTheKosliCLI(t *testing.T) {
	server := &logintest.Server{Device: logintest.DeviceAuthorization}

	code, err := NewFlow(logintest.Host+"/", server.Client()).Start(context.Background())

	require.NoError(t, err)
	require.Equal(t, logintest.UserCode, code.UserCode)
	require.Equal(t, logintest.Page, code.VerificationURI)
	require.Equal(t, logintest.PageWithCode, code.VerificationURIComplete)
	require.Len(t, server.DeviceForms(), 1)
	require.Equal(t, "kosli-cli", server.DeviceForms()[0].Get("client_id"))
	require.Empty(t, server.DeviceForms()[0].Get("scope"))
}

func TestStartOnAServerWithoutTheFlow(t *testing.T) {
	for name, device := range map[string]logintest.Answer{
		"not found":                               logintest.HTML(http.StatusNotFound),
		"sign-in page after a redirect":           logintest.HTML(http.StatusOK),
		"JSON that is not a device authorization": logintest.JSON(http.StatusOK, `{"hello":"world"}`),
	} {
		t.Run(name, func(t *testing.T) {
			server := &logintest.Server{Device: device}

			_, err := NewFlow(logintest.Host, server.Client()).Start(context.Background())

			var notOffered *NotOfferedError
			require.ErrorAs(t, err, &notOffered)
			require.Contains(t, err.Error(), logintest.Host)
			require.Contains(t, err.Error(), "does not offer")
			require.NotContains(t, err.Error(), "<html>")
		})
	}
}

func TestStartRefusedByTheServerIsReportedByItsCodeOnly(t *testing.T) {
	server := &logintest.Server{Device: logintest.JSON(http.StatusUnauthorized,
		`{"error":"invalid_client","error_description":"unknown client","secret":"body-never-shown"}`)}

	_, err := NewFlow(logintest.Host, server.Client()).Start(context.Background())

	var refused *RefusedError
	require.ErrorAs(t, err, &refused)
	require.Contains(t, err.Error(), "invalid_client")
	require.Contains(t, err.Error(), "unknown client")
	require.NotContains(t, err.Error(), "body-never-shown")
}

func TestStartWhenTheServerCannotBeReached(t *testing.T) {
	server := &logintest.Server{Device: logintest.Unreachable("connection refused")}

	_, err := NewFlow(logintest.Host, server.Client()).Start(context.Background())

	var unreachable *UnreachableError
	require.ErrorAs(t, err, &unreachable)
	require.Contains(t, err.Error(), "could not reach "+logintest.Host)
	require.Contains(t, err.Error(), "connection refused")
}

// waitFor starts the flow against server and waits for its outcome inside a
// synctest bubble, so the polling interval passes on a fake clock.
func waitFor(t *testing.T, server *logintest.Server, check func(login *Login, err error, start time.Time)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		flow := NewFlow(logintest.Host, server.Client())
		code, err := flow.Start(t.Context())
		require.NoError(t, err)
		start := time.Now()

		login, err := flow.Wait(t.Context(), code)

		check(login, err, start)
	})
}

func TestWaitPollsUntilTheLoginIsConfirmed(t *testing.T) {
	server := &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{logintest.Pending, logintest.Pending, logintest.Token}}

	waitFor(t, server, func(login *Login, err error, start time.Time) {
		require.NoError(t, err)
		require.Equal(t, &Login{
			AccessToken:  logintest.AccessToken,
			ExpiresAt:    time.Now().Add(logintest.TokenLifetime).UTC(),
			RefreshToken: logintest.RefreshToken,
			LoginName:    logintest.LoginName,
			EndsAt:       time.Now().Add(logintest.LoginLifetime).UTC(),
		}, login)
		require.Equal(t, []time.Duration{logintest.Interval, logintest.Interval, logintest.Interval}, server.PollGaps(start))
		form := server.TokenForms()[0]
		require.Equal(t, "kosli-cli", form.Get("client_id"))
		require.Equal(t, "urn:ietf:params:oauth:grant-type:device_code", form.Get("grant_type"))
		require.Equal(t, logintest.DeviceCode, form.Get("device_code"))
	})
}

func TestWaitSlowsDownByFiveSecondsWhenTold(t *testing.T) {
	server := &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{logintest.Pending, logintest.SlowDown, logintest.Pending, logintest.Token}}

	waitFor(t, server, func(login *Login, err error, start time.Time) {
		require.NoError(t, err)
		require.Equal(t,
			[]time.Duration{logintest.Interval, logintest.Interval, 2 * logintest.Interval, 2 * logintest.Interval},
			server.PollGaps(start))
	})
}

func TestWaitWhenTheLoginIsDenied(t *testing.T) {
	server := &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{logintest.Pending, logintest.Denied}}

	waitFor(t, server, func(login *Login, err error, start time.Time) {
		require.ErrorIs(t, err, ErrDenied)
		require.Nil(t, login)
		require.Len(t, server.TokenForms(), 2)
	})
}

func TestWaitWhenTheServerSaysTheCodeExpired(t *testing.T) {
	server := &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{logintest.Pending, logintest.Expired}}

	waitFor(t, server, func(login *Login, err error, start time.Time) {
		require.ErrorIs(t, err, ErrExpired)
		require.Nil(t, login)
	})
}

func TestWaitStopsPollingWhenTheCodeLifetimeHasPassed(t *testing.T) {
	server := &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{logintest.Pending}}

	waitFor(t, server, func(login *Login, err error, start time.Time) {
		require.ErrorIs(t, err, ErrExpired)
		require.Equal(t, logintest.CodeLifetime, time.Since(start))
	})
}

func TestWaitCancelledPartWay(t *testing.T) {
	server := &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{logintest.Pending}}

	synctest.Test(t, func(t *testing.T) {
		flow := NewFlow(logintest.Host, server.Client())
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
		require.Len(t, server.TokenForms(), 2)
	})
}

func TestWaitWhenTheServerStopsAnswering(t *testing.T) {
	server := &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{logintest.Pending, logintest.Unreachable("connection reset")}}

	waitFor(t, server, func(login *Login, err error, start time.Time) {
		var unreachable *UnreachableError
		require.ErrorAs(t, err, &unreachable)
		require.Contains(t, err.Error(), "connection reset")
	})
}

func TestWaitRefusedForAnotherReasonNeverShowsTheAnswerBody(t *testing.T) {
	for name, token := range map[string]logintest.Answer{
		"an OAuth error": logintest.JSON(http.StatusBadRequest, `{"error":"invalid_grant","device_code":"`+logintest.DeviceCode+`"}`),
		"not OAuth":      logintest.HTML(http.StatusInternalServerError),
	} {
		t.Run(name, func(t *testing.T) {
			server := &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{token}}

			waitFor(t, server, func(login *Login, err error, start time.Time) {
				var refused *RefusedError
				require.ErrorAs(t, err, &refused)
				require.NotContains(t, err.Error(), logintest.DeviceCode)
				require.NotContains(t, err.Error(), "<html>")
			})
		})
	}
}

func TestWaitWhenTheServerDoesNotSayWhenTheLoginEnds(t *testing.T) {
	server := &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{
		logintest.JSON(http.StatusOK, `{"access_token":"`+logintest.AccessToken+`","token_type":"Bearer","expires_in":900,"refresh_token":"`+logintest.RefreshToken+`"}`),
	}}

	waitFor(t, server, func(login *Login, err error, start time.Time) {
		require.NoError(t, err)
		require.True(t, login.EndsAt.IsZero())
	})
}

func TestWaitWithoutALoginNameStillLogsIn(t *testing.T) {
	server := &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{
		logintest.JSON(http.StatusOK, `{"access_token":"`+logintest.AccessToken+`","token_type":"Bearer","expires_in":900,"refresh_token":"`+logintest.RefreshToken+`"}`),
	}}

	waitFor(t, server, func(login *Login, err error, start time.Time) {
		require.NoError(t, err)
		require.Empty(t, login.LoginName)
		require.Equal(t, logintest.AccessToken, login.AccessToken)
	})
}

func TestTheCodeDoesNotPrintItsDeviceCode(t *testing.T) {
	server := &logintest.Server{Device: logintest.DeviceAuthorization}

	code, err := NewFlow(logintest.Host, server.Client()).Start(context.Background())

	require.NoError(t, err)
	require.NotContains(t, code.String(), logintest.DeviceCode)
}

// The page is opened in a browser, so an address that is not a web address is
// not one to hand to the operating system.
func TestStartRefusesAPageThatIsNotAWebAddress(t *testing.T) {
	for name, fields := range map[string]string{
		"the page":               `"verification_uri": "file:///Applications/Calculator.app"`,
		"the page with the code": `"verification_uri": "` + logintest.Page + `", "verification_uri_complete": "javascript:alert(1)"`,
	} {
		t.Run(name, func(t *testing.T) {
			server := &logintest.Server{Device: logintest.JSON(http.StatusOK,
				`{"device_code": "`+logintest.DeviceCode+`", "user_code": "WDJB-MJHT", `+fields+`}`)}

			_, err := NewFlow(logintest.Host, server.Client()).Start(context.Background())

			var notOffered *NotOfferedError
			require.ErrorAs(t, err, &notOffered)
		})
	}
}

// Signing in to Kosli over plain http gives the password away to anything in
// the path, so a host reached over https is not to send the browser to http.
func TestStartRefusesAPlainHTTPPageFromAnHTTPSHost(t *testing.T) {
	insecurePage := "http://kosli.example/settings/device"
	for name, fields := range map[string]string{
		"the page":               `"verification_uri": "` + insecurePage + `"`,
		"the page with the code": `"verification_uri": "` + logintest.Page + `", "verification_uri_complete": "` + insecurePage + `?user_code=WDJB-MJHT"`,
	} {
		t.Run(name, func(t *testing.T) {
			server := &logintest.Server{Device: logintest.JSON(http.StatusOK,
				`{"device_code": "`+logintest.DeviceCode+`", "user_code": "WDJB-MJHT", `+fields+`}`)}

			_, err := NewFlow(logintest.Host, server.Client()).Start(context.Background())

			var notOffered *NotOfferedError
			require.ErrorAs(t, err, &notOffered)
		})
	}
}

func TestStartAcceptsAPlainHTTPPageFromAnHTTPHost(t *testing.T) {
	host := "http://localhost:8001"
	page := host + "/settings/device"
	server := &logintest.Server{Device: logintest.JSON(http.StatusOK,
		`{"device_code": "`+logintest.DeviceCode+`", "user_code": "WDJB-MJHT", "verification_uri": "`+page+`", "verification_uri_complete": "`+page+`?user_code=WDJB-MJHT"}`)}

	code, err := NewFlow(host, server.Client()).Start(context.Background())

	require.NoError(t, err)
	require.Equal(t, page, code.VerificationURI)
	require.Equal(t, page+"?user_code=WDJB-MJHT", code.VerificationURIComplete)
}

// The retrying client gives up on a server that keeps answering with an error,
// and the server did answer: it was reached.
func TestAServerThatKeptAnsweringWithAnErrorWasReached(t *testing.T) {
	gaveUp := logintest.Unreachable("")
	gaveUp.Err = &requests.GaveUpError{Attempts: 4, Status: http.StatusServiceUnavailable}

	t.Run("starting", func(t *testing.T) {
		server := &logintest.Server{Device: gaveUp}

		_, err := NewFlow(logintest.Host, server.Client()).Start(context.Background())

		var refused *RefusedError
		require.ErrorAs(t, err, &refused)
		require.Equal(t, http.StatusServiceUnavailable, refused.Status)
		require.NotContains(t, err.Error(), "could not reach")
	})
	t.Run("waiting", func(t *testing.T) {
		server := &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{gaveUp}}

		waitFor(t, server, func(login *Login, err error, start time.Time) {
			var refused *RefusedError
			require.ErrorAs(t, err, &refused)
			require.Equal(t, http.StatusServiceUnavailable, refused.Status)
		})
	})
}

// The user code is printed to the terminal, and what answered may not be a
// Kosli server, so a code that could carry terminal control sequences is not
// one to print.
func TestStartRefusesAUserCodeThatIsNotLettersDigitsAndHyphens(t *testing.T) {
	for name, userCode := range map[string]string{
		"an escape sequence": `\u001b[2JWDJB-MJHT`,
		"a carriage return":  `WDJB\rMJHT`,
		"a space":            `WDJB MJHT`,
		"lower case":         `wdjb-mjht`,
	} {
		t.Run(name, func(t *testing.T) {
			server := &logintest.Server{Device: logintest.JSON(http.StatusOK,
				`{"device_code": "`+logintest.DeviceCode+`", "user_code": "`+userCode+`", "verification_uri": "`+logintest.Page+`"}`)}

			_, err := NewFlow(logintest.Host, server.Client()).Start(context.Background())

			var notOffered *NotOfferedError
			require.ErrorAs(t, err, &notOffered)
		})
	}
}
