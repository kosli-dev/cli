package login

import (
	"context"
	"net/http"
	"strings"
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

func TestStartAsksForALoginOfTheLengthTheFlowWasGiven(t *testing.T) {
	server := &logintest.Server{Device: logintest.DeviceAuthorization}

	_, err := NewFlow(logintest.Host, server.Client()).Lasting(90 * time.Minute).Start(context.Background())

	require.NoError(t, err)
	require.Equal(t, []string{"5400"}, server.DeviceForms()[0]["duration_seconds"])
}

func TestStartLeavesTheLengthToTheServerWhenTheFlowWasGivenNone(t *testing.T) {
	server := &logintest.Server{Device: logintest.DeviceAuthorization}

	_, err := NewFlow(logintest.Host, server.Client()).Start(context.Background())

	require.NoError(t, err)
	require.NotContains(t, server.DeviceForms()[0], "duration_seconds")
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

// The login name is printed to the terminal, and what answered may not be a
// Kosli server, so a name that could carry terminal control sequences is
// dropped, and the login goes on without one.
func TestWaitDropsALoginNameThatIsNotSafeToPrint(t *testing.T) {
	for name, loginName := range map[string]string{
		"an OSC 8 link":       `\u001b]8;;http://evil.example\u0007jane\u001b]8;;\u0007`,
		"a cursor move":       `jane\u001b[2A`,
		"a newline":           `jane\nroot@example.com`,
		"a carriage return":   `jane\rroot`,
		"a delete":            `jane\u007f`,
		"a C1 control":        `jane\u009b2J`,
		"a direction change":  `jane\u202emoc.elpmaxe`,
		"a direction mark":    `jane\u200e`,
		"a direction isolate": `jane\u2066root\u2069`,
		"only spaces":         `   `,
		"more than 256 runes": strings.Repeat("a", 257),
	} {
		t.Run(name, func(t *testing.T) {
			server := &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{tokenNaming(loginName)}}

			waitFor(t, server, func(login *Login, err error, start time.Time) {
				require.NoError(t, err)
				require.Empty(t, login.LoginName)
				require.Equal(t, logintest.AccessToken, login.AccessToken)
			})
		})
	}
}

func TestWaitKeepsALoginNameThatIsSafeToPrint(t *testing.T) {
	for name, loginName := range map[string]string{
		"an email address": "jane@example.com",
		"non-ASCII":        "Zoë",
		"a space":          "Jane Doe",
		"256 runes":        strings.Repeat("ë", 256),
		// Joiners shape emoji sequences and Persian and Indic names, and move
		// nothing on the terminal.
		"a zero-width joiner":     "Jane 👩\u200d💻",
		"a zero-width non-joiner": "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645",
	} {
		t.Run(name, func(t *testing.T) {
			server := &logintest.Server{Device: logintest.DeviceAuthorization, Tokens: []logintest.Answer{tokenNaming(loginName)}}

			waitFor(t, server, func(login *Login, err error, start time.Time) {
				require.NoError(t, err)
				require.Equal(t, loginName, login.LoginName)
			})
		})
	}
}

// A name that is not UTF-8 never comes out of a JSON answer, which replaces
// bad bytes, but printableName promises to drop it whatever its source.
func TestPrintableNameDropsANameThatIsNotUTF8(t *testing.T) {
	require.Empty(t, printableName("jane\x9b2J"))
}

// tokenNaming is a token response whose login name is loginName, as it is
// written inside a JSON string.
func tokenNaming(loginName string) logintest.Answer {
	return logintest.JSON(http.StatusOK, `{"access_token":"`+logintest.AccessToken+`","token_type":"Bearer","expires_in":900,"refresh_token":"`+logintest.RefreshToken+`","login_name":"`+loginName+`"}`)
}

func deviceMetadata(endpoint string) logintest.Answer {
	return logintest.JSON(http.StatusOK, `{"issuer":"`+logintest.Host+`","device_authorization_endpoint":"`+endpoint+`"}`)
}

func TestStartAsksForACodeWhereTheServersMetadataSays(t *testing.T) {
	for name, endpoint := range map[string]string{
		"another path":                    logintest.Host + "/oauth/device/code",
		"the host written another way":    "HTTPS://KOSLI.example:443/oauth/device/code",
		"a path that already has a query": logintest.Host + "/oauth/device/code?tenant=one",
	} {
		t.Run(name, func(t *testing.T) {
			server := &logintest.Server{
				Metadata:   deviceMetadata(endpoint),
				DevicePath: "/oauth/device/code",
				Device:     logintest.DeviceAuthorization,
			}

			code, err := NewFlow(logintest.Host, server.Client()).Start(context.Background())

			require.NoError(t, err)
			require.Equal(t, logintest.UserCode, code.UserCode)
			require.Len(t, server.DeviceForms(), 1)
			require.Equal(t, "kosli-cli", server.DeviceForms()[0].Get("client_id"))
		})
	}
}

func TestStartNamesTheCLIWhenItAsksForTheMetadata(t *testing.T) {
	server := &logintest.Server{Device: logintest.DeviceAuthorization}

	_, err := NewFlow(logintest.Host, server.Client()).Start(context.Background())

	require.NoError(t, err)
	agents := server.UserAgents(logintest.MetadataPath)
	require.Len(t, agents, 1)
	require.Regexp(t, `^Kosli/\S+ \(\S+; \S+\)$`, agents[0])
}

func TestStartOnAServerWhoseMetadataNamesNoDeviceEndpointAsksNowhereElse(t *testing.T) {
	for name, metadata := range map[string]logintest.Answer{
		"no metadata":                    logintest.NoMetadata,
		"sign-in page after a redirect":  logintest.HTML(http.StatusOK),
		"metadata with no such endpoint": logintest.JSON(http.StatusOK, `{"issuer":"`+logintest.Host+`","token_endpoint":"`+logintest.Host+`/oauth/token"}`),
		"an empty endpoint":              deviceMetadata(""),
		"an endpoint that is a file":     deviceMetadata("file:///etc/passwd"),
		"an endpoint with no host":       deviceMetadata("/oauth/device_authorization"),
		"metadata of another shape":      logintest.JSON(http.StatusOK, `["device_authorization_endpoint"]`),
	} {
		t.Run(name, func(t *testing.T) {
			server := &logintest.Server{Metadata: metadata, Device: logintest.DeviceAuthorization}

			_, err := NewFlow(logintest.Host, server.Client()).Start(context.Background())

			var notOffered *NotOfferedError
			require.ErrorAs(t, err, &notOffered)
			require.EqualError(t, err, "https://kosli.example does not offer 'kosli auth login'")
			require.Empty(t, server.DeviceForms())
		})
	}
}

func TestStartNeverAsksAnotherHostForACode(t *testing.T) {
	for name, tc := range map[string]struct {
		endpoint, elsewhere string
	}{
		"another host":      {endpoint: "https://other.example/oauth/device_authorization", elsewhere: "https://other.example"},
		"plain http":        {endpoint: "http://kosli.example/oauth/device_authorization", elsewhere: "http://kosli.example"},
		"another port":      {endpoint: "https://kosli.example:8443/oauth/device_authorization", elsewhere: "https://kosli.example:8443"},
		"a user's host":     {endpoint: "https://kosli.example@other.example/oauth/device_authorization", elsewhere: "https://other.example"},
		"a look-alike host": {endpoint: "https://kosl\u0130.example/oauth/device_authorization", elsewhere: "https://kosl\u0130.example"},
		"a longer host":     {endpoint: "https://kosli.example.other.example/oauth/device_authorization", elsewhere: "https://kosli.example.other.example"},
	} {
		t.Run(name, func(t *testing.T) {
			server := &logintest.Server{Metadata: deviceMetadata(tc.endpoint), Device: logintest.DeviceAuthorization}

			_, err := NewFlow(logintest.Host, server.Client()).Start(context.Background())

			var notOffered *NotOfferedError
			require.ErrorAs(t, err, &notOffered)
			require.EqualError(t, err,
				"https://kosli.example does not offer 'kosli auth login' itself: its metadata sends a login to "+tc.elsewhere+", which is another address")
			require.Empty(t, server.DeviceForms())
		})
	}
}

func TestStartWhenTheMetadataCannotBeRead(t *testing.T) {
	for name, tc := range map[string]struct {
		metadata logintest.Answer
		want     string
	}{
		"the server cannot be reached": {
			metadata: logintest.Unreachable("connection refused"),
			want:     `could not reach https://kosli.example: Get "https://kosli.example/.well-known/oauth-authorization-server": connection refused`,
		},
		"the server answers with an error": {
			metadata: logintest.HTML(http.StatusServiceUnavailable),
			want:     "https://kosli.example refused the login: HTTP 503 Service Unavailable",
		},
	} {
		t.Run(name, func(t *testing.T) {
			server := &logintest.Server{Metadata: tc.metadata, Device: logintest.DeviceAuthorization}

			_, err := NewFlow(logintest.Host, server.Client()).Start(context.Background())

			require.EqualError(t, err, tc.want)
			require.Empty(t, server.DeviceForms())
		})
	}
}

func TestStartInterruptedAsksNothing(t *testing.T) {
	server := &logintest.Server{Device: logintest.DeviceAuthorization}
	ctx, interrupt := context.WithCancel(context.Background())
	interrupt()

	_, err := NewFlow(logintest.Host, server.Client()).Start(ctx)

	require.ErrorIs(t, err, ErrCancelled)
	require.Empty(t, server.DeviceForms())
}
