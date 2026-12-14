package login

import (
	"context"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/login/logintest"
	"github.com/kosli-dev/cli/internal/version"
	"github.com/stretchr/testify/require"
)

func wantUserAgent() string {
	return "Kosli/" + version.GetVersion() + " (" + osName(runtime.GOOS) + "; " + runtime.GOARCH + ")"
}

func TestOSNameIsTheFriendlyNameOfTheOperatingSystem(t *testing.T) {
	for goos, want := range map[string]string{
		"darwin":  "macOS",
		"windows": "Windows",
		"linux":   "Linux",
		"freebsd": "FreeBSD",
		"plan9":   "plan9",
	} {
		require.Equal(t, want, osName(goos), goos)
	}
}

func TestUserAgentNamesTheCLIItsVersionAndPlatform(t *testing.T) {
	require.Equal(t, "Kosli/v2.63.1 (macOS; arm64)", userAgent("v2.63.1", "darwin", "arm64"))
}

func TestStartNamesTheCLIInItsUserAgent(t *testing.T) {
	server := &logintest.Server{Device: logintest.DeviceAuthorization}

	_, err := NewFlow(logintest.Host, server.Client()).Start(context.Background())

	require.NoError(t, err)
	require.Equal(t, []string{wantUserAgent()}, server.UserAgents("/oauth/device_authorization"))
}

func TestEveryPollNamesTheCLIInItsUserAgent(t *testing.T) {
	server := logintest.Confirming(2)

	waitFor(t, server, func(login *Login, err error, start time.Time) {
		require.NoError(t, err)
		require.Equal(t, []string{wantUserAgent(), wantUserAgent(), wantUserAgent()}, server.UserAgents("/oauth/token"))
	})
}

func TestRefreshNamesTheCLIInItsUserAgent(t *testing.T) {
	server := logintest.Refreshing(logintest.Refreshed)

	_, err := NewFlow(logintest.Host, server.Client()).Refresh(context.Background(), aLogin())

	require.NoError(t, err)
	require.Equal(t, []string{wantUserAgent()}, server.UserAgents("/oauth/token"))
}

func TestRevokeNamesTheCLIInItsUserAgent(t *testing.T) {
	server := logintest.Revoking(logintest.Revoked)

	err := NewFlow(logintest.Host, server.Client()).Revoke(context.Background(), aLogin())

	require.NoError(t, err)
	require.Equal(t, []string{wantUserAgent()}, server.UserAgents("/oauth/revoke"))
}

func TestTheGivenClientIsKeptAsItIs(t *testing.T) {
	server := &logintest.Server{Device: logintest.DeviceAuthorization}
	stopAtRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	jar := new(cookieJar)
	client := &http.Client{Transport: server, CheckRedirect: stopAtRedirect, Jar: jar, Timeout: time.Minute}

	flow := NewFlow(logintest.Host, client)

	require.Same(t, server, client.Transport)
	require.Equal(t, time.Minute, flow.client.Timeout)
	require.Same(t, jar, flow.client.Jar)
	first, err := http.NewRequest(http.MethodPost, logintest.Host+"/oauth/token", nil)
	require.NoError(t, err)
	next, err := http.NewRequest(http.MethodGet, logintest.Host+"/login", nil)
	require.NoError(t, err)
	require.ErrorIs(t, flow.client.CheckRedirect(next, []*http.Request{first}), http.ErrUseLastResponse)
}

func TestTheCallersRequestIsNotChanged(t *testing.T) {
	server := logintest.Revoking(logintest.Revoked)
	flow := NewFlow(logintest.Host, server.Client())
	req, err := http.NewRequest(http.MethodPost, logintest.Host+"/oauth/revoke", strings.NewReader("token=x"))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := flow.client.Do(req)

	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Empty(t, req.Header.Get("User-Agent"))
	require.Equal(t, []string{wantUserAgent()}, server.UserAgents("/oauth/revoke"))
}

type cookieJar struct{ http.CookieJar }

// A nil client commonly means the default one, and NewFlow is exported.
func TestANilClientIsTakenAsTheDefaultOne(t *testing.T) {
	var wrapped *http.Client
	require.NotPanics(t, func() { wrapped = withUserAgent(nil) })
	transport, ok := wrapped.Transport.(*userAgentTransport)
	require.True(t, ok)
	require.Equal(t, http.DefaultTransport, transport.next)
}
