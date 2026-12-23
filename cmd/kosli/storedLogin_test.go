package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kosli-dev/cli/internal/login"
	"github.com/kosli-dev/cli/internal/login/logintest"
	"github.com/kosli-dev/cli/internal/requests"
	shellwords "github.com/mattn/go-shellwords"
	"github.com/stretchr/testify/require"
	keyring "github.com/zalando/go-keyring"
)

// kosliStandIn is a Kosli server that answers every request with an empty
// list and records the Authorization header of each.
type kosliStandIn struct {
	*httptest.Server
	mu         sync.Mutex
	authorized []string
}

func newKosliStandIn(t *testing.T) *kosliStandIn {
	t.Helper()
	return newKosliAnswering(t, http.StatusOK, `[]`)
}

// newKosliAnswering is a kosliStandIn that answers every request with status
// and the JSON body.
func newKosliAnswering(t *testing.T, status int, body string) *kosliStandIn {
	t.Helper()
	s := &kosliStandIn{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.authorized = append(s.authorized, r.Header.Get("Authorization"))
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *kosliStandIn) Authorizations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.authorized...)
}

// listEnvironments runs kosli list environments against host with extra
// arguments, reading no config file.
func listEnvironments(t *testing.T, host, extra string) (string, error) {
	t.Helper()
	noConfig := filepath.Join(t.TempDir(), "none.yml")
	_, output, _, _, err := executeCommandC(fmt.Sprintf(
		"list environments --org acme --host %s --config-file %s %s", host, noConfig, extra))
	return output, err
}

func storedLoginFor(host, accessToken string) *login.Login {
	return &login.Login{
		AccessToken:  accessToken,
		ExpiresAt:    time.Now().Add(time.Hour).UTC(),
		RefreshToken: "refresh-token-never-shown",
		LoginName:    "jane@example.com",
	}
}

func TestACommandWithNoTokenSendsTheStoredLogin(t *testing.T) {
	keyring.MockInit()
	server := newKosliStandIn(t)
	require.NoError(t, login.Save(server.URL, storedLoginFor(server.URL, "stored-access-token")))

	_, err := listEnvironments(t, server.URL, "")
	require.NoError(t, err)
	require.Equal(t, []string{"Bearer stored-access-token"}, server.Authorizations())
}

func TestAnAPITokenWinsOverTheStoredLogin(t *testing.T) {
	keyring.MockInit()
	server := newKosliStandIn(t)
	require.NoError(t, login.Save(server.URL, storedLoginFor(server.URL, "stored-access-token")))

	_, err := listEnvironments(t, server.URL, "--api-token given-token")
	require.NoError(t, err)
	t.Setenv("KOSLI_API_TOKEN", "env-token")
	_, err = listEnvironments(t, server.URL, "")
	require.NoError(t, err)

	require.Equal(t, []string{"Bearer given-token", "Bearer env-token"}, server.Authorizations())
}

func TestALoginStoredForAnotherHostIsNotSent(t *testing.T) {
	keyring.MockInit()
	server := newKosliStandIn(t)
	require.NoError(t, login.Save("https://app.kosli.com", storedLoginFor("https://app.kosli.com", "stored-access-token")))

	_, err := listEnvironments(t, server.URL, "")
	require.ErrorContains(t, err, "--api-token is not set")
	require.Empty(t, server.Authorizations())
}

func TestWithNoStoredLoginATokenIsStillRequired(t *testing.T) {
	keyring.MockInit()
	server := newKosliStandIn(t)

	_, err := listEnvironments(t, server.URL, "")
	require.ErrorContains(t, err, "--api-token is not set")
	require.ErrorContains(t, err, "Usage: kosli list environments")
	require.Empty(t, server.Authorizations())
}

func TestWithNoCredentialsStoreATokenIsStillRequired(t *testing.T) {
	keyring.MockInitWithError(errors.New("no Secret Service here"))
	server := newKosliStandIn(t)

	_, err := listEnvironments(t, server.URL, "")
	require.ErrorContains(t, err, "--api-token is not set")
	require.NotContains(t, err.Error(), "Secret Service")
}

// withTokenEndpoint has the stored login refreshed by server for the rest of
// the test, wherever the command's host is.
func withTokenEndpoint(t *testing.T, server *logintest.Server) {
	t.Helper()
	original := loginHTTPClient
	loginHTTPClient = server.Client
	t.Cleanup(func() { loginHTTPClient = original })
}

func TestACommandWithAnExpiredStoredLoginSendsTheRefreshedToken(t *testing.T) {
	keyring.MockInit()
	server := newKosliStandIn(t)
	expired := storedLoginFor(server.URL, "expired-access-token")
	expired.ExpiresAt = time.Now().Add(-time.Minute).UTC()
	require.NoError(t, login.Save(server.URL, expired))
	withTokenEndpoint(t, logintest.Refreshing(logintest.Refreshed))

	_, err := listEnvironments(t, server.URL, "")
	require.NoError(t, err)
	require.Equal(t, []string{"Bearer " + logintest.NewAccessToken}, server.Authorizations())
}

func TestACommandWhoseRefreshIsRefusedSaysTheLoginHasExpired(t *testing.T) {
	keyring.MockInit()
	server := newKosliStandIn(t)
	expired := storedLoginFor(server.URL, "expired-access-token")
	expired.ExpiresAt = time.Now().Add(-time.Minute).UTC()
	require.NoError(t, login.Save(server.URL, expired))
	withTokenEndpoint(t, logintest.Refreshing(logintest.OAuthError("invalid_grant")))

	_, err := listEnvironments(t, server.URL, "")
	require.ErrorContains(t, err, "your Kosli login has expired. Run `kosli auth login --host "+server.URL+"`")
	require.Empty(t, server.Authorizations())

	require.NotContains(t, err.Error(), "Usage:", "logging in again is the remedy, not the command's flags")

	_, err = login.Load(server.URL)
	require.ErrorIs(t, err, login.ErrNotLoggedIn, "the ended login is removed")
}

func TestTheExpiredLoginMessageNamesOnlyAHostThatIsNotTheDefault(t *testing.T) {
	require.EqualError(t, loginExpiredError(defaultHost), "your Kosli login has expired. Run `kosli auth login`")
	require.EqualError(t, loginExpiredError("https://app.us.kosli.com/"), "your Kosli login has expired. Run `kosli auth login --host https://app.us.kosli.com`")
}

func TestADryRunNeitherReadsNorRefreshesTheStoredLogin(t *testing.T) {
	keyring.MockInit()
	server := newKosliStandIn(t)
	expired := storedLoginFor(server.URL, "expired-access-token")
	expired.ExpiresAt = time.Now().Add(-time.Minute).UTC()
	require.NoError(t, login.Save(server.URL, expired))
	tokenEndpoint := logintest.Refreshing(logintest.Refreshed)
	withTokenEndpoint(t, tokenEndpoint)

	noConfig := filepath.Join(t.TempDir(), "none.yml")
	for _, dryRun := range []string{"--dry-run", "-D"} {
		_, _, _, _, _ = executeCommandC(fmt.Sprintf(
			"archive flow some-flow --org acme --host %s --config-file %s %s", server.URL, noConfig, dryRun))
	}
	t.Setenv("KOSLI_DRY_RUN", "true")
	_, _, _, _, _ = executeCommandC(fmt.Sprintf(
		"archive flow some-flow --org acme --host %s --config-file %s", server.URL, noConfig))

	require.Zero(t, tokenEndpoint.Requests(), "no refresh is sent")
	require.Empty(t, server.Authorizations(), "nothing is sent to Kosli")
	stored, err := login.Load(server.URL)
	require.NoError(t, err)
	require.Equal(t, expired, stored)
}

func TestACommandWhoseRefreshReachesNoServerSaysSoAndKeepsTheLogin(t *testing.T) {
	keyring.MockInit()
	server := newKosliStandIn(t)
	expired := storedLoginFor(server.URL, "expired-access-token")
	expired.ExpiresAt = time.Now().Add(-time.Minute).UTC()
	require.NoError(t, login.Save(server.URL, expired))
	withTokenEndpoint(t, logintest.Refreshing(logintest.Unreachable("connection refused")))

	_, err := listEnvironments(t, server.URL, "")
	require.ErrorContains(t, err, "your Kosli login could not be refreshed, and is kept: could not reach "+server.URL)
	require.NotContains(t, err.Error(), "Usage:")
	require.NotContains(t, err.Error(), "expired")
	require.NotContains(t, err.Error(), "--api-token")
	require.Empty(t, server.Authorizations())

	stored, err := login.Load(server.URL)
	require.NoError(t, err)
	require.Equal(t, expired, stored, "the login is kept")
}

func TestACommandWhoseRefreshIsRefusedForAnotherReasonSaysTheLoginIsKept(t *testing.T) {
	keyring.MockInit()
	server := newKosliStandIn(t)
	expired := storedLoginFor(server.URL, "expired-access-token")
	expired.ExpiresAt = time.Now().Add(-time.Minute).UTC()
	require.NoError(t, login.Save(server.URL, expired))
	withTokenEndpoint(t, logintest.Refreshing(logintest.OAuthError("invalid_client")))

	_, err := listEnvironments(t, server.URL, "")
	require.ErrorContains(t, err, "your Kosli login could not be refreshed, and is kept: ")
	require.ErrorContains(t, err, "invalid_client")
	require.NotContains(t, err.Error(), "expired")
	require.NotContains(t, err.Error(), "Usage:")

	stored, err := login.Load(server.URL)
	require.NoError(t, err)
	require.Equal(t, expired, stored, "the login is kept")
}

// The refresh token was not sent on, so it still works at the host itself.
func TestARefreshTheHostSentElsewhereSaysTheLoginIsKept(t *testing.T) {
	sent := &login.SentElsewhereError{Host: "https://app.kosli.com", Elsewhere: "https://elsewhere.example"}

	err := storedLoginTokenError("https://app.kosli.com", sent)

	require.ErrorIs(t, err, sent)
	require.ErrorContains(t, err, "your Kosli login could not be refreshed, and is kept: "+
		"https://app.kosli.com sent the login on to https://elsewhere.example")
}

// newKosliAccepting is a kosliStandIn that answers 401 to any bearer token but
// accepted, and an empty list to that one.
func newKosliAccepting(t *testing.T, accepted string) *kosliStandIn {
	t.Helper()
	s := &kosliStandIn{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.authorized = append(s.authorized, r.Header.Get("Authorization"))
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+accepted {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Invalid token"}`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(s.Close)
	return s
}

// runListEnvironments runs kosli list environments against host as main does,
// so that the error is the one a person would see.
func runListEnvironments(t *testing.T, host, extra string) error {
	t.Helper()
	noConfig := filepath.Join(t.TempDir(), "none.yml")
	args, err := shellwords.Parse(fmt.Sprintf(
		"kosli list environments --org acme --host %s --config-file %s %s", host, noConfig, extra))
	require.NoError(t, err)
	_, _, err = runBufferedInnerMain(context.Background(), args)
	return err
}

func TestACommandWhoseStoredLoginIsRejectedRenewsItAndSendsTheRequestAgain(t *testing.T) {
	keyring.MockInit()
	server := newKosliAccepting(t, logintest.NewAccessToken)
	require.NoError(t, login.Save(server.URL, storedLoginFor(server.URL, "rejected-access-token")))
	withTokenEndpoint(t, logintest.Refreshing(logintest.Refreshed))

	err := runListEnvironments(t, server.URL, "")
	require.NoError(t, err)
	require.Equal(t, []string{"Bearer rejected-access-token", "Bearer " + logintest.NewAccessToken}, server.Authorizations())

	stored, err := login.Load(server.URL)
	require.NoError(t, err)
	require.Equal(t, logintest.NewAccessToken, stored.AccessToken)
}

func TestACommandWhoseRenewedLoginIsAlsoRejectedSaysTheLoginHasExpired(t *testing.T) {
	keyring.MockInit()
	server := newKosliAnswering(t, http.StatusUnauthorized, `{"message":"Invalid token"}`)
	require.NoError(t, login.Save(server.URL, storedLoginFor(server.URL, "rejected-access-token")))
	withTokenEndpoint(t, logintest.Refreshing(logintest.Refreshed))

	err := runListEnvironments(t, server.URL, "")
	require.ErrorContains(t, err, "your Kosli login has expired. Run `kosli auth login --host "+server.URL+"`")
	require.NotContains(t, err.Error(), "Invalid token")
	require.Len(t, server.Authorizations(), 2, "the request is sent again once only")

	_, err = login.Load(server.URL)
	require.NoError(t, err, "only a refused refresh shows the login has ended; `kosli auth login` replaces it")
}

func TestACommandWhoseRejectedLoginCannotBeRenewedSaysTheLoginHasExpiredAndRemovesIt(t *testing.T) {
	keyring.MockInit()
	server := newKosliAnswering(t, http.StatusUnauthorized, `{"message":"Invalid token"}`)
	require.NoError(t, login.Save(server.URL, storedLoginFor(server.URL, "rejected-access-token")))
	withTokenEndpoint(t, logintest.Refreshing(logintest.OAuthError("invalid_grant")))

	err := runListEnvironments(t, server.URL, "")
	require.ErrorContains(t, err, "your Kosli login has expired. Run `kosli auth login --host "+server.URL+"`")
	require.Len(t, server.Authorizations(), 1)

	_, err = login.Load(server.URL)
	require.ErrorIs(t, err, login.ErrNotLoggedIn)
}

func TestACommandWhoseRenewalReachesNoServerSaysTheLoginIsKept(t *testing.T) {
	keyring.MockInit()
	server := newKosliAnswering(t, http.StatusUnauthorized, `{"message":"Invalid token"}`)
	stored := storedLoginFor(server.URL, "rejected-access-token")
	require.NoError(t, login.Save(server.URL, stored))
	withTokenEndpoint(t, logintest.Refreshing(logintest.Unreachable("connection refused")))

	err := runListEnvironments(t, server.URL, "")
	require.ErrorContains(t, err, "your Kosli login could not be refreshed, and is kept: could not reach "+server.URL)

	kept, err := login.Load(server.URL)
	require.NoError(t, err)
	require.Equal(t, stored, kept)
}

func TestARejectedAPITokenKeepsTheServersMessage(t *testing.T) {
	keyring.MockInit()
	server := newKosliAnswering(t, http.StatusUnauthorized, `{"message":"Invalid token"}`)
	require.NoError(t, login.Save(server.URL, storedLoginFor(server.URL, "stored-access-token")))

	err := runListEnvironments(t, server.URL, "--api-token given-token")
	require.ErrorContains(t, err, "Invalid token")
	require.NotContains(t, err.Error(), "expired")

	t.Setenv("KOSLI_API_TOKEN", "env-token")
	err = runListEnvironments(t, server.URL, "")
	require.ErrorContains(t, err, "Invalid token")
	require.NotContains(t, err.Error(), "expired")
}

func TestAStoredLoginRefusedByTheOrgPassesOnTheServersMessage(t *testing.T) {
	keyring.MockInit()
	server := newKosliAnswering(t, http.StatusForbidden, `{"message":"acme does not accept personal credentials"}`)
	require.NoError(t, login.Save(server.URL, storedLoginFor(server.URL, "stored-access-token")))

	err := runListEnvironments(t, server.URL, "")
	require.ErrorContains(t, err, "acme does not accept personal credentials")
	require.NotContains(t, err.Error(), "expired")
}

// recordingKosli answers every request with an empty list, from memory, and
// records the Authorization header of each. Unlike a kosliStandIn it opens no
// socket, so it can be used inside a synctest bubble.
type recordingKosli struct {
	mu         sync.Mutex
	authorized []string
}

func (r *recordingKosli) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.authorized = append(r.authorized, req.Header.Get("Authorization"))
	r.mu.Unlock()
	recorder := httptest.NewRecorder()
	recorder.Header().Set("Content-Type", "application/json")
	_, _ = recorder.WriteString(`[]`)
	return recorder.Result(), nil
}

func (r *recordingKosli) Authorizations() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.authorized...)
}

// withRecordingKosli has kosliClient send to a recordingKosli for the rest
// of the test.
func withRecordingKosli(t *testing.T) *recordingKosli {
	t.Helper()
	keepKosliClient(t)
	kosli := &recordingKosli{}
	kosliClient = &requests.Client{HttpClient: &http.Client{Transport: kosli}, Logger: logger}
	return kosli
}

func getEnvironments(g *GlobalOpts) error {
	_, err := kosliClient.Do(&requests.RequestParams{
		Context: context.Background(),
		Method:  http.MethodGet,
		URL:     g.Host + "/api/v2/environments/" + g.Org,
		Token:   g.ApiToken,
	})
	return err
}

func TestARequestLongAfterTheCommandStartedCarriesARefreshedToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		keyring.MockInit()
		require.NoError(t, login.Save(logintest.Host, storedLoginFor(logintest.Host, logintest.AccessToken)))
		withTokenEndpoint(t, logintest.Refreshing(logintest.Refreshed))
		kosli := withRecordingKosli(t)
		g := &GlobalOpts{Host: logintest.Host, Org: "acme"}

		require.NoError(t, RequireGlobalFlags(g, []string{"Org", "ApiToken"}))
		require.NoError(t, getEnvironments(g))
		time.Sleep(time.Hour)
		require.NoError(t, getEnvironments(g))

		require.Equal(t, []string{"Bearer " + logintest.AccessToken, "Bearer " + logintest.NewAccessToken}, kosli.Authorizations())
	})
}

func TestAnAPITokenIsSentAsGivenHoweverLongTheCommandRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		keyring.MockInit()
		require.NoError(t, login.Save(logintest.Host, storedLoginFor(logintest.Host, logintest.AccessToken)))
		tokenEndpoint := logintest.Refreshing(logintest.Refreshed)
		withTokenEndpoint(t, tokenEndpoint)
		kosli := withRecordingKosli(t)
		g := &GlobalOpts{Host: logintest.Host, Org: "acme", ApiToken: "given-token"}

		require.NoError(t, RequireGlobalFlags(g, []string{"Org", "ApiToken"}))
		require.NoError(t, getEnvironments(g))
		time.Sleep(time.Hour)
		require.NoError(t, getEnvironments(g))

		require.Equal(t, []string{"Bearer given-token", "Bearer given-token"}, kosli.Authorizations())
		require.Zero(t, tokenEndpoint.Requests())
	})
}

func TestALoginThatEndsPartWayThroughACommandSaysTheLoginHasExpired(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		keyring.MockInit()
		require.NoError(t, login.Save(logintest.Host, storedLoginFor(logintest.Host, logintest.AccessToken)))
		withTokenEndpoint(t, logintest.Refreshing(logintest.OAuthError("invalid_grant")))
		kosli := withRecordingKosli(t)
		g := &GlobalOpts{Host: logintest.Host, Org: "acme"}

		require.NoError(t, RequireGlobalFlags(g, []string{"Org", "ApiToken"}))
		require.NoError(t, getEnvironments(g))
		time.Sleep(time.Hour)
		err := getEnvironments(g)

		require.EqualError(t, err, "your Kosli login has expired. Run `kosli auth login --host "+logintest.Host+"`")
		require.Len(t, kosli.Authorizations(), 1)
	})
}

func TestAnEnvironmentAutoCreatedWithARejectedTokenKeepsTheAPIError(t *testing.T) {
	server := newKosliAnswering(t, http.StatusUnauthorized, `{"message":"Invalid token"}`)
	original, originalClient := global, kosliClient
	global = &GlobalOpts{Host: server.URL, Org: "acme", ApiToken: "rejected-token"}
	t.Cleanup(func() { global, kosliClient = original, originalClient })
	var err error
	kosliClient, err = requests.NewKosliClient("", 1, false, logger)
	require.NoError(t, err)

	err = createEnvironmentForSnapshot(context.Background(), "prod", "K8S")
	var apiErr *requests.APIError
	require.ErrorAs(t, err, &apiErr, "so that a rejected stored login is recognised as one")
	require.Equal(t, http.StatusUnauthorized, apiErr.StatusCode)
}
