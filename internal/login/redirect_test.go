package login

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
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

func TestReceiveRefusesARedirectWithAnotherStateAndSwapsNothing(t *testing.T) {
	for name, answer := range map[string]url.Values{
		"another state":               {"code": {logintest.AuthorizationCode}, "state": {"another-login's-state"}},
		"an empty state":              {"code": {logintest.AuthorizationCode}, "state": {""}},
		"another state with an error": {"error": {"access_denied"}, "state": {"another-login's-state"}},
	} {
		t.Run(name, func(t *testing.T) {
			server := logintest.Redirecting()
			flow, redirect := listen(t, server)
			returned := returning(redirect, answer)

			login, err := flow.Receive(context.Background(), redirect, redirectWait)

			require.ErrorIs(t, err, ErrStateMismatch)
			require.Nil(t, login)
			require.Empty(t, server.TokenForms())
			browser := <-returned
			require.NoError(t, browser.err)
			require.Equal(t, http.StatusBadRequest, browser.page.Status)
			require.Contains(t, browser.page.Body, "The login did not complete")
			require.NotContains(t, browser.page.Body, "You are logged in")
		})
	}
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
