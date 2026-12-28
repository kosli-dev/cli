package login

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/login/logintest"
	"github.com/stretchr/testify/require"
)

// redirectWait is long enough that no test reaches it unless it means to.
const redirectWait = 30 * time.Second

// browserReturn is what the stand-in browser was shown after following a
// redirect, or why it could not follow it.
type browserReturn struct {
	page *logintest.Shown
	err  error
}

// listen starts a login by redirect against server.
func listen(t *testing.T, server *logintest.Server) (*Flow, *Redirect) {
	t.Helper()
	flow := NewFlow(logintest.Host, server.Client())
	redirect, err := flow.Listen(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = redirect.Close() })
	return flow, redirect
}

// returning has a browser come back to redirect with answer, as it does once
// the person has decided at the authorize page.
func returning(redirect *Redirect, answer url.Values) <-chan browserReturn {
	returned := make(chan browserReturn, 1)
	go func() {
		page, err := logintest.Return(redirect.AuthorizeURL, answer)
		returned <- browserReturn{page: page, err: err}
	}()
	return returned
}

func authorized() url.Values {
	return url.Values{"code": {logintest.AuthorizationCode}}
}

func authorizeQuery(t *testing.T, redirect *Redirect) url.Values {
	t.Helper()
	asked, err := url.Parse(redirect.AuthorizeURL)
	require.NoError(t, err)
	return asked.Query()
}

func TestListenSendsTheBrowserToTheAuthorizePageInTheServersMetadata(t *testing.T) {
	_, redirect := listen(t, logintest.Redirecting())

	asked, err := url.Parse(redirect.AuthorizeURL)
	require.NoError(t, err)
	require.Equal(t, logintest.AuthorizePage, asked.Scheme+"://"+asked.Host+asked.Path)
	query := asked.Query()
	require.Equal(t, "code", query.Get("response_type"))
	require.Equal(t, "kosli-cli", query.Get("client_id"))
	require.Equal(t, "S256", query.Get("code_challenge_method"))
	require.Len(t, query.Get("code_challenge"), 43)
	require.GreaterOrEqual(t, len(query.Get("state")), 22)
	require.Regexp(t, `^http://127\.0\.0\.1:[1-9][0-9]*/callback$`, query.Get("redirect_uri"))
	require.Empty(t, query.Get("scope"))
}

func TestListenAsksForALoginOfTheLengthTheFlowWasGiven(t *testing.T) {
	flow := NewFlow(logintest.Host, logintest.Redirecting().Client()).Lasting(90 * time.Minute)

	redirect, err := flow.Listen(context.Background())

	require.NoError(t, err)
	t.Cleanup(func() { _ = redirect.Close() })
	query := authorizeQuery(t, redirect)
	require.Equal(t, []string{"5400"}, query["duration_seconds"])
	require.Len(t, query.Get("code_challenge"), 43)
}

func TestListenLeavesTheLengthToTheServerWhenTheFlowWasGivenNone(t *testing.T) {
	_, redirect := listen(t, logintest.Redirecting())

	require.NotContains(t, authorizeQuery(t, redirect), "duration_seconds")
}

func TestListenMakesANewStateAndChallengeEachTime(t *testing.T) {
	_, first := listen(t, logintest.Redirecting())
	_, second := listen(t, logintest.Redirecting())

	require.NotEqual(t, authorizeQuery(t, first).Get("state"), authorizeQuery(t, second).Get("state"))
	require.NotEqual(t, authorizeQuery(t, first).Get("code_challenge"), authorizeQuery(t, second).Get("code_challenge"))
}

func TestReceiveSwapsTheCodeAndVerifierForTheLogin(t *testing.T) {
	server := logintest.Redirecting()
	flow, redirect := listen(t, server)
	returned := returning(redirect, authorized())

	login, err := flow.Receive(context.Background(), redirect, redirectWait)

	require.NoError(t, err)
	require.Equal(t, logintest.AccessToken, login.AccessToken)
	require.Equal(t, logintest.RefreshToken, login.RefreshToken)
	require.Equal(t, logintest.LoginName, login.LoginName)
	require.WithinDuration(t, time.Now().Add(logintest.TokenLifetime), login.ExpiresAt, time.Minute)
	require.WithinDuration(t, time.Now().Add(logintest.LoginLifetime), login.EndsAt, time.Minute)

	require.Len(t, server.TokenForms(), 1)
	form := server.TokenForms()[0]
	asked := authorizeQuery(t, redirect)
	require.Equal(t, "authorization_code", form.Get("grant_type"))
	require.Equal(t, "kosli-cli", form.Get("client_id"))
	require.Equal(t, logintest.AuthorizationCode, form.Get("code"))
	require.Equal(t, asked.Get("redirect_uri"), form.Get("redirect_uri"))
	challenge := sha256.Sum256([]byte(form.Get("code_verifier")))
	require.Equal(t, asked.Get("code_challenge"), base64.RawURLEncoding.EncodeToString(challenge[:]))
	require.Empty(t, form.Get("client_secret"))

	browser := <-returned
	require.NoError(t, browser.err)
	require.Equal(t, http.StatusOK, browser.page.Status)
	require.Contains(t, browser.page.Body, "You are logged in to the Kosli CLI")
	require.Contains(t, browser.page.Body, "close this tab")
	require.NotContains(t, browser.page.Body, logintest.AuthorizationCode)
}

func TestALoginByRedirectNamesTheCLIInEveryRequest(t *testing.T) {
	server := logintest.Redirecting()
	flow, redirect := listen(t, server)
	returned := returning(redirect, authorized())

	_, err := flow.Receive(context.Background(), redirect, redirectWait)
	require.NoError(t, err)
	<-returned

	for _, path := range []string{logintest.MetadataPath, "/oauth/token"} {
		agents := server.UserAgents(path)
		require.Len(t, agents, 1, path)
		require.Regexp(t, `^Kosli/\S+ \(\S+; \S+\)$`, agents[0], path)
	}
}

// receive waits for the browser in the background.
func receive(flow *Flow, redirect *Redirect) <-chan received {
	ended := make(chan received, 1)
	go func() {
		login, err := flow.Receive(context.Background(), redirect, redirectWait)
		ended <- received{login: login, err: err}
	}()
	return ended
}

// receiveFor waits wait for the browser, in the background.
func receiveFor(flow *Flow, redirect *Redirect, wait time.Duration) <-chan received {
	ended := make(chan received, 1)
	go func() {
		login, err := flow.Receive(context.Background(), redirect, wait)
		ended <- received{login: login, err: err}
	}()
	return ended
}

// wrongStates are redirects that some other page, and not the Kosli server,
// sent the browser to.
func wrongStates() map[string]url.Values {
	return map[string]url.Values{
		"another state":               {"code": {logintest.AuthorizationCode}, "state": {"another-login's-state"}},
		"an empty state":              {"code": {logintest.AuthorizationCode}, "state": {""}},
		"another state with an error": {"error": {"access_denied"}, "state": {"another-login's-state"}},
	}
}

func requireRefusedWithNoDetail(t *testing.T, browser browserReturn) {
	t.Helper()
	require.NoError(t, browser.err)
	require.Equal(t, http.StatusBadRequest, browser.page.Status)
	require.Equal(t, "Bad Request\n", browser.page.Body)
}

func TestReceiveRefusesARedirectWithAnotherStateAndGoesOnWaiting(t *testing.T) {
	for name, answer := range wrongStates() {
		t.Run(name, func(t *testing.T) {
			server := logintest.Redirecting()
			flow, redirect := listen(t, server)
			ended := receive(flow, redirect)

			requireRefusedWithNoDetail(t, <-returning(redirect, answer))
			require.Empty(t, server.TokenForms())
			require.Empty(t, ended, "the login ended")

			returned := returning(redirect, authorized())
			outcome := <-ended
			require.NoError(t, outcome.err)
			require.Equal(t, logintest.AccessToken, outcome.login.AccessToken)
			require.Equal(t, http.StatusOK, (<-returned).page.Status)
			require.Len(t, server.TokenForms(), 1)
			require.Equal(t, logintest.AuthorizationCode, server.TokenForms()[0].Get("code"))
		})
	}
}

func TestReceiveThatSawOnlyAnotherStateSaysSoWhenTheWaitEnds(t *testing.T) {
	for name, answer := range wrongStates() {
		t.Run(name, func(t *testing.T) {
			server := logintest.Redirecting()
			flow, redirect := listen(t, server)
			ended := receiveFor(flow, redirect, 300*time.Millisecond)

			requireRefusedWithNoDetail(t, <-returning(redirect, answer))
			outcome := <-ended

			require.ErrorIs(t, outcome.err, ErrStateMismatch)
			require.ErrorIs(t, outcome.err, ErrNoRedirect)
			require.EqualError(t, outcome.err,
				"the browser did not come back with a login in time, and a redirect with a 'state' that is not this login's was refused")
			require.Nil(t, outcome.login)
			require.Empty(t, server.TokenForms())
			requirePortClosed(t, redirect)
		})
	}
}

func TestReceiveThatTimesOutWithNoRedirectAtAllSaysNothingOfAState(t *testing.T) {
	flow, redirect := listen(t, logintest.Redirecting())

	_, err := flow.Receive(context.Background(), redirect, 50*time.Millisecond)

	require.ErrorIs(t, err, ErrNoRedirect)
	require.NotErrorIs(t, err, ErrStateMismatch)
}

func TestReceiveInterruptedAfterAnotherStateIsCancelled(t *testing.T) {
	flow, redirect := listen(t, logintest.Redirecting())
	ctx, interrupt := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() {
		_, err := flow.Receive(ctx, redirect, redirectWait)
		ended <- err
	}()

	requireRefusedWithNoDetail(t, <-returning(redirect, url.Values{"code": {"x"}, "state": {"another"}}))
	interrupt()

	require.ErrorIs(t, <-ended, ErrCancelled)
}

func TestReceiveCompletesAfterAFloodOfRedirectsWithAnotherState(t *testing.T) {
	server := logintest.Redirecting()
	flow, redirect := listen(t, server)
	ended := receive(flow, redirect)
	forged := url.Values{"code": {logintest.AuthorizationCode}, "state": {"another"}}

	var flood sync.WaitGroup
	for range 8 {
		flood.Go(func() {
			for range 50 {
				browser := <-returning(redirect, forged)
				if browser.err != nil || browser.page.Status != http.StatusBadRequest {
					t.Errorf("a redirect with another state was not refused: %+v", browser)
				}
			}
		})
	}
	flood.Wait()
	require.Empty(t, ended, "the login ended")
	require.Empty(t, server.TokenForms())

	// The real redirect arrives while more of them are still coming. Once it
	// is answered the port closes, so those that come later are not answered.
	for range 8 {
		flood.Go(func() {
			for range 50 {
				if browser := <-returning(redirect, forged); browser.err == nil && browser.page.Status == http.StatusOK {
					t.Errorf("a redirect with another state was answered as a login")
				}
			}
		})
	}
	returned := returning(redirect, authorized())

	outcome := <-ended
	flood.Wait()
	require.NoError(t, outcome.err)
	require.Equal(t, logintest.AccessToken, outcome.login.AccessToken)
	require.Equal(t, http.StatusOK, (<-returned).page.Status)
	require.Len(t, server.TokenForms(), 1)
	require.Equal(t, logintest.AuthorizationCode, server.TokenForms()[0].Get("code"))
}

func TestReceiveDoesNotTakeAStrayRequestForTheRedirect(t *testing.T) {
	server := logintest.Redirecting()
	flow, redirect := listen(t, server)
	address := authorizeQuery(t, redirect).Get("redirect_uri")
	origin := strings.TrimSuffix(address, "/callback")
	withCode := "?code=x&state=" + redirect.state
	ended := receive(flow, redirect)

	for _, stray := range []struct {
		name, method, address, host string
		status                      int
	}{
		{name: "the browser's favicon", method: http.MethodGet, address: origin + "/favicon.ico", status: http.StatusNotFound},
		{name: "another path with a code", method: http.MethodGet, address: origin + "/" + withCode, status: http.StatusNotFound},
		{name: "a path below the redirect address", method: http.MethodGet, address: address + "/more" + withCode, status: http.StatusNotFound},
		{name: "neither a code nor an error", method: http.MethodGet, address: address, status: http.StatusBadRequest},
		{name: "a form posted by another page", method: http.MethodPost, address: address + withCode, status: http.StatusMethodNotAllowed},
		{name: "a name made to resolve to this computer", method: http.MethodGet, address: address + withCode, host: "rebound.example", status: http.StatusNotFound},
	} {
		request, err := http.NewRequest(stray.method, stray.address, nil)
		require.NoError(t, err, stray.name)
		request.Host = stray.host
		response, err := http.DefaultClient.Do(request)
		require.NoError(t, err, stray.name)
		_ = response.Body.Close()
		require.Equal(t, stray.status, response.StatusCode, stray.name)
	}
	require.Empty(t, server.TokenForms())

	returned := returning(redirect, authorized())
	outcome := <-ended
	require.NoError(t, outcome.err)
	require.Equal(t, logintest.AccessToken, outcome.login.AccessToken)
	require.Equal(t, http.StatusOK, (<-returned).page.Status)
}

func TestReceiveClosesThePortAfterOneRedirect(t *testing.T) {
	server := logintest.Redirecting()
	flow, redirect := listen(t, server)
	returned := returning(redirect, authorized())

	_, err := flow.Receive(context.Background(), redirect, redirectWait)
	require.NoError(t, err)
	<-returned

	_, err = logintest.Return(redirect.AuthorizeURL, authorized())
	require.ErrorContains(t, err, "connection refused")
	require.Len(t, server.TokenForms(), 1)
}

func TestReceiveSwapsOnlyTheFirstOfTwoRedirects(t *testing.T) {
	server := logintest.Redirecting()
	flow, redirect := listen(t, server)
	first := returning(redirect, authorized())
	second := returning(redirect, authorized())

	_, err := flow.Receive(context.Background(), redirect, redirectWait)
	require.NoError(t, err)

	loggedIn := 0
	for _, returned := range []<-chan browserReturn{first, second} {
		if browser := <-returned; browser.err == nil && browser.page.Status == http.StatusOK {
			loggedIn++
		}
	}
	require.Equal(t, 1, loggedIn)
	require.Len(t, server.TokenForms(), 1)
}

func TestReceiveReportsALoginDeniedInTheBrowser(t *testing.T) {
	server := logintest.Redirecting()
	flow, redirect := listen(t, server)
	returned := returning(redirect, url.Values{"error": {"access_denied"}, "error_description": {"The login was cancelled"}})

	login, err := flow.Receive(context.Background(), redirect, redirectWait)

	require.ErrorIs(t, err, ErrDenied)
	require.Nil(t, login)
	require.Empty(t, server.TokenForms())
	browser := <-returned
	require.NoError(t, browser.err)
	require.Equal(t, http.StatusOK, browser.page.Status)
	require.Contains(t, browser.page.Body, "The login did not complete")
	require.NotContains(t, browser.page.Body, "The login was cancelled")
}

func TestReceiveReportsWhyTheServerRefusedTheRequest(t *testing.T) {
	for name, tc := range map[string]struct {
		answer url.Values
		want   string
	}{
		"an error and why": {
			answer: url.Values{"error": {"invalid_request"}, "error_description": {"The 'code_challenge_method' must be S256"}},
			want:   "https://kosli.example refused the login: invalid_request (The 'code_challenge_method' must be S256)",
		},
		"an error alone": {
			answer: url.Values{"error": {"server_error"}},
			want:   "https://kosli.example refused the login: server_error",
		},
		"an error that comes with a code is still an error": {
			answer: url.Values{"error": {"server_error"}, "code": {logintest.AuthorizationCode}},
			want:   "https://kosli.example refused the login: server_error",
		},
		"a description that would write to the terminal": {
			answer: url.Values{"error": {"invalid_request"}, "error_description": {"\x1b]8;;http://evil.example\x07click"}},
			want:   "https://kosli.example refused the login: invalid_request",
		},
		"an error that is not an error code": {
			answer: url.Values{"error": {"\x1b[2Jlogged in"}, "error_description": {"all is well"}},
			want:   "https://kosli.example refused the login: it gave an answer that is not a login",
		},
		"an empty code": {
			answer: url.Values{"code": {""}},
			want:   "https://kosli.example refused the login: it gave an answer that is not a login",
		},
	} {
		t.Run(name, func(t *testing.T) {
			server := logintest.Redirecting()
			flow, redirect := listen(t, server)
			returned := returning(redirect, tc.answer)

			_, err := flow.Receive(context.Background(), redirect, redirectWait)

			var refused *RefusedError
			require.ErrorAs(t, err, &refused)
			require.EqualError(t, err, tc.want)
			require.Empty(t, server.TokenForms())
			browser := <-returned
			require.NoError(t, browser.err)
			require.Contains(t, browser.page.Body, "The login did not complete")
			require.NotContains(t, browser.page.Body, "evil.example")
		})
	}
}

func TestReceiveReportsASwapThatDidNotGiveALogin(t *testing.T) {
	for name, tc := range map[string]struct {
		token logintest.Answer
		want  string
	}{
		"the code is refused": {
			token: logintest.JSON(http.StatusBadRequest, `{"error":"invalid_grant","error_description":"The authorization code was refused"}`),
			want:  "https://kosli.example refused the login: invalid_grant (The authorization code was refused)",
		},
		"an answer that is a web page": {
			token: logintest.HTML(http.StatusOK),
			want:  "https://kosli.example refused the login: it gave an answer that is not a login",
		},
		"no answer": {
			token: logintest.Unreachable("connection reset by peer"),
			want:  `could not reach https://kosli.example: Post "https://kosli.example/oauth/token": connection reset by peer`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			server := logintest.Redirecting()
			server.Tokens = []logintest.Answer{tc.token}
			flow, redirect := listen(t, server)
			returned := returning(redirect, authorized())

			login, err := flow.Receive(context.Background(), redirect, redirectWait)

			require.EqualError(t, err, tc.want)
			require.Nil(t, login)
			require.NotContains(t, err.Error(), logintest.AuthorizationCode)
			browser := <-returned
			require.NoError(t, browser.err)
			require.Contains(t, browser.page.Body, "The login did not complete")
			require.NotContains(t, browser.page.Body, "You are logged in")
		})
	}
}

func requirePortClosed(t *testing.T, redirect *Redirect) {
	t.Helper()
	_, err := logintest.Return(redirect.AuthorizeURL, authorized())
	require.ErrorContains(t, err, "connection refused")
}

func TestReceiveGivesUpWhenTheBrowserDoesNotComeBackInTime(t *testing.T) {
	server := logintest.Redirecting()
	flow, redirect := listen(t, server)

	login, err := flow.Receive(context.Background(), redirect, 50*time.Millisecond)

	require.ErrorIs(t, err, ErrNoRedirect)
	require.Nil(t, login)
	requirePortClosed(t, redirect)
	require.Empty(t, server.TokenForms())
}

func TestReceiveStopsWhenInterrupted(t *testing.T) {
	server := logintest.Redirecting()
	flow, redirect := listen(t, server)
	ctx, interrupt := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, interrupt)

	login, err := flow.Receive(ctx, redirect, redirectWait)

	require.ErrorIs(t, err, ErrCancelled)
	require.Nil(t, login)
	requirePortClosed(t, redirect)
	require.Empty(t, server.TokenForms())
}

func TestReceiveInterruptedBeforeItStartsSwapsNothing(t *testing.T) {
	server := logintest.Redirecting()
	flow, redirect := listen(t, server)
	ctx, interrupt := context.WithCancel(context.Background())
	interrupt()

	_, err := flow.Receive(ctx, redirect, redirectWait)

	require.ErrorIs(t, err, ErrCancelled)
	requirePortClosed(t, redirect)
	require.Empty(t, server.TokenForms())
}

func metadataWith(fields string) logintest.Answer {
	return logintest.JSON(http.StatusOK, `{"issuer":"`+logintest.Host+`",`+fields+`}`)
}

func TestListenOnAServerWithoutTheFlow(t *testing.T) {
	for name, metadata := range map[string]logintest.Answer{
		"no metadata":                       logintest.HTML(http.StatusNotFound),
		"sign-in page after a redirect":     logintest.HTML(http.StatusOK),
		"metadata with no authorize page":   metadataWith(`"token_endpoint":"` + logintest.Host + `/oauth/token","code_challenge_methods_supported":["S256"]`),
		"an authorize page with no PKCE":    metadataWith(`"authorization_endpoint":"` + logintest.AuthorizePage + `"`),
		"an authorize page with plain only": metadataWith(`"authorization_endpoint":"` + logintest.AuthorizePage + `","code_challenge_methods_supported":["plain"]`),
		"an authorize page that is a file":  metadataWith(`"authorization_endpoint":"file:///Applications/Calculator.app","code_challenge_methods_supported":["S256"]`),
		"an authorize page with no host":    metadataWith(`"authorization_endpoint":"/settings/authorize","code_challenge_methods_supported":["S256"]`),
		"an empty authorize page":           metadataWith(`"authorization_endpoint":"","code_challenge_methods_supported":["S256"]`),
		"metadata of another shape":         logintest.JSON(http.StatusOK, `["authorization_endpoint"]`),
	} {
		t.Run(name, func(t *testing.T) {
			server := &logintest.Server{Metadata: metadata}

			redirect, err := NewFlow(logintest.Host, server.Client()).Listen(context.Background())

			var notOffered *RedirectNotOfferedError
			require.ErrorAs(t, err, &notOffered)
			require.EqualError(t, err, "https://kosli.example does not offer a login by redirect from the browser")
			require.Nil(t, redirect)
		})
	}
}

func TestListenWhenTheMetadataCannotBeRead(t *testing.T) {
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
			server := &logintest.Server{Metadata: tc.metadata}

			_, err := NewFlow(logintest.Host, server.Client()).Listen(context.Background())

			require.EqualError(t, err, tc.want)
		})
	}
}

func TestListenInterruptedAsksNothing(t *testing.T) {
	server := logintest.Redirecting()
	ctx, interrupt := context.WithCancel(context.Background())
	interrupt()

	_, err := NewFlow(logintest.Host, server.Client()).Listen(ctx)

	require.ErrorIs(t, err, ErrCancelled)
}

func TestListenInterruptedWithTheMetadataAlreadyReadOpensNoPort(t *testing.T) {
	flow, _ := listen(t, logintest.Redirecting())
	original := listenLocal
	defer func() { listenLocal = original }()
	opened := 0
	listenLocal = func() (net.Listener, error) {
		opened++
		return original()
	}
	ctx, interrupt := context.WithCancel(context.Background())
	interrupt()

	redirect, err := flow.Listen(ctx)
	if redirect != nil {
		t.Cleanup(func() { _ = redirect.Close() })
	}

	require.ErrorIs(t, err, ErrCancelled)
	require.Nil(t, redirect)
	require.Zero(t, opened)
}

// The lock is held as another login reading the metadata would hold it.
func TestListenInterruptedWhileWaitingForTheMetadataOpensNoPort(t *testing.T) {
	flow, _ := listen(t, logintest.Redirecting())
	original := listenLocal
	defer func() { listenLocal = original }()
	var opened atomic.Int32
	listenLocal = func() (net.Listener, error) {
		opened.Add(1)
		return original()
	}
	ctx, interrupt := context.WithCancel(context.Background())
	flow.discovering.Lock()
	ended := make(chan error, 1)
	go func() {
		redirect, err := flow.Listen(ctx)
		if redirect != nil {
			_ = redirect.Close()
		}
		ended <- err
	}()
	time.Sleep(50 * time.Millisecond)

	interrupt()
	flow.discovering.Unlock()

	require.ErrorIs(t, <-ended, ErrCancelled)
	require.Zero(t, opened.Load())
}

func TestListenOnAServerReachedOverHTTPTakesAnAuthorizePageOverHTTP(t *testing.T) {
	server := &logintest.Server{Metadata: metadataWith(
		`"authorization_endpoint":"http://localhost:8001/settings/authorize","code_challenge_methods_supported":["S256"]`)}

	redirect, err := NewFlow("http://localhost:8001", server.Client()).Listen(context.Background())

	require.NoError(t, err)
	t.Cleanup(func() { _ = redirect.Close() })
	require.Regexp(t, `^http://localhost:8001/settings/authorize\?`, redirect.AuthorizeURL)
}

func TestListenThatCannotOpenAPortSaysSo(t *testing.T) {
	original := listenLocal
	defer func() { listenLocal = original }()
	listenLocal = func() (net.Listener, error) { return nil, errors.New("bind: operation not permitted") }

	_, err := NewFlow(logintest.Host, logintest.Redirecting().Client()).Listen(context.Background())

	var listenErr *ListenError
	require.ErrorAs(t, err, &listenErr)
	require.EqualError(t, err, "could not listen on a port of this computer for the browser to come back to: bind: operation not permitted")
}

func TestAFlowAsksForTheMetadataOnce(t *testing.T) {
	server := &logintest.Server{
		Metadata: logintest.JSON(http.StatusOK, `{"device_authorization_endpoint":"`+logintest.Host+`/oauth/device_authorization"}`),
		Device:   logintest.DeviceAuthorization,
	}
	flow := NewFlow(logintest.Host, server.Client())

	_, err := flow.Listen(context.Background())
	var notOffered *RedirectNotOfferedError
	require.ErrorAs(t, err, &notOffered)
	_, err = flow.Start(context.Background())

	require.NoError(t, err)
	require.Len(t, server.UserAgents(logintest.MetadataPath), 1)
}

func TestAFlowAsksAgainForMetadataItCouldNotReach(t *testing.T) {
	server := &logintest.Server{Metadata: logintest.Unreachable("connection refused"), Device: logintest.DeviceAuthorization}
	flow := NewFlow(logintest.Host, server.Client())

	_, err := flow.Listen(context.Background())
	require.Error(t, err)
	server.Metadata = logintest.Metadata
	_, err = flow.Start(context.Background())

	require.NoError(t, err)
}

func TestAFlowAsksAgainForMetadataWhoseAnswerWasInterrupted(t *testing.T) {
	server := &logintest.Server{Metadata: logintest.Interrupted(`{"device_authorization_endpoint":`), Device: logintest.DeviceAuthorization}
	flow := NewFlow(logintest.Host, server.Client())

	_, err := flow.Listen(context.Background())
	var unreachable *UnreachableError
	require.ErrorAs(t, err, &unreachable)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	server.Metadata = logintest.Metadata
	_, err = flow.Start(context.Background())

	require.NoError(t, err)
	require.Len(t, server.UserAgents(logintest.MetadataPath), 2)
}

func TestAFlowAsksOnceForMetadataTheServerDoesNotHave(t *testing.T) {
	server := &logintest.Server{Metadata: logintest.HTML(http.StatusOK), Device: logintest.DeviceAuthorization}
	flow := NewFlow(logintest.Host, server.Client())

	_, err := flow.Listen(context.Background())
	var noRedirect *RedirectNotOfferedError
	require.ErrorAs(t, err, &noRedirect)
	_, err = flow.Start(context.Background())

	var notOffered *NotOfferedError
	require.ErrorAs(t, err, &notOffered)
	require.Len(t, server.UserAgents(logintest.MetadataPath), 1)
}

// interruptingTransport cancels the login once the server has answered.
type interruptingTransport struct {
	next      http.RoundTripper
	interrupt context.CancelFunc
}

func (t interruptingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	response, err := t.next.RoundTrip(req)
	t.interrupt()
	return response, err
}

func TestListenInterruptedWhileTheMetadataIsReadIsCancelled(t *testing.T) {
	server := &logintest.Server{Metadata: logintest.Interrupted(`{"device_authorization_endpoint":`)}
	ctx, interrupt := context.WithCancel(context.Background())
	client := &http.Client{Transport: interruptingTransport{next: server, interrupt: interrupt}}

	_, err := NewFlow(logintest.Host, client).Listen(ctx)

	require.ErrorIs(t, err, ErrCancelled)
}

func TestListenNeverSendsTheBrowserToAnotherHost(t *testing.T) {
	for name, tc := range map[string]struct {
		metadata, elsewhere string
	}{
		"another host": {
			metadata:  `"authorization_endpoint":"https://other.example/settings/authorize","code_challenge_methods_supported":["S256"]`,
			elsewhere: "https://other.example",
		},
		"plain http": {
			metadata:  `"authorization_endpoint":"http://kosli.example/settings/authorize","code_challenge_methods_supported":["S256"]`,
			elsewhere: "http://kosli.example",
		},
		"another port": {
			metadata:  `"authorization_endpoint":"https://kosli.example:8443/settings/authorize","code_challenge_methods_supported":["S256"]`,
			elsewhere: "https://kosli.example:8443",
		},
		"a user's host": {
			metadata:  `"authorization_endpoint":"https://kosli.example@other.example/settings/authorize","code_challenge_methods_supported":["S256"]`,
			elsewhere: "https://other.example",
		},
		"another host that takes no S256 challenge": {
			metadata:  `"authorization_endpoint":"https://other.example/settings/authorize"`,
			elsewhere: "https://other.example",
		},
	} {
		t.Run(name, func(t *testing.T) {
			server := &logintest.Server{Metadata: metadataWith(tc.metadata)}

			redirect, err := NewFlow(logintest.Host, server.Client()).Listen(context.Background())

			var notOffered *NotOfferedError
			require.ErrorAs(t, err, &notOffered)
			require.EqualError(t, err,
				"https://kosli.example does not offer 'kosli auth login' itself: its metadata sends a login to "+tc.elsewhere+", which is another address")
			var fallBack *RedirectNotOfferedError
			require.False(t, errors.As(err, &fallBack), "a caller would log in with a one-time code")
			require.Nil(t, redirect)
		})
	}
}

func TestListenTakesAnAuthorizePageOnTheHostWrittenAnotherWay(t *testing.T) {
	server := &logintest.Server{Metadata: metadataWith(
		`"authorization_endpoint":"HTTPS://KOSLI.example:443/settings/authorize","code_challenge_methods_supported":["S256"]`)}

	redirect, err := NewFlow(logintest.Host, server.Client()).Listen(context.Background())

	require.NoError(t, err)
	t.Cleanup(func() { _ = redirect.Close() })
}

func TestStopLetsTheBrowserReadItsAnswerAfterAnInterrupt(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	answering := make(chan struct{})
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(answering)
		time.Sleep(100 * time.Millisecond)
		showPage(w, notLoggedInPage)
	})}
	go func() { _ = server.Serve(listener) }()
	page := make(chan string, 1)
	go func() {
		response, err := http.Get("http://" + listener.Addr().String())
		if err != nil {
			page <- err.Error()
			return
		}
		defer func() { _ = response.Body.Close() }()
		body, _ := io.ReadAll(response.Body)
		page <- string(body)
	}()
	<-answering
	ctx, interrupt := context.WithCancel(context.Background())
	interrupt()

	stop(ctx, server)

	require.Contains(t, <-page, notLoggedInPage)
}
