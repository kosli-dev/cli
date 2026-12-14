package main

import (
	"bytes"
	"testing"
	"time"

	log "github.com/kosli-dev/cli/internal/logger"
	"github.com/kosli-dev/cli/internal/login"
	"github.com/kosli-dev/cli/internal/login/logintest"
	"github.com/kosli-dev/cli/internal/security"
	"github.com/stretchr/testify/require"
	keyring "github.com/zalando/go-keyring"
)

var whoamiNow = time.Date(2026, 12, 4, 9, 30, 0, 0, time.UTC)

// whoamiRun is one run of kosli auth whoami at whoamiNow.
type whoamiRun struct {
	// host is the value of --host. It defaults to the stand-in's host.
	host     string
	apiToken string
	debug    bool
}

func (r whoamiRun) do(t *testing.T) (string, error) {
	t.Helper()
	output := new(bytes.Buffer)
	originalLogger, originalGlobal := logger, global
	defer func() { logger, global = originalLogger, originalGlobal }()

	host := r.host
	if host == "" {
		host = logintest.Host
	}
	logger = log.NewLogger(output, output, r.debug)
	global = &GlobalOpts{Host: host, ApiToken: r.apiToken, Debug: r.debug}

	err := (&whoamiOptions{now: func() time.Time { return whoamiNow }}).run()
	return output.String(), err
}

func storeALoginEndingAt(t *testing.T, endsAt time.Time, loginName string) {
	t.Helper()
	keyring.MockInit()
	require.NoError(t, login.Save(logintest.Host, &login.Login{
		AccessToken:  logintest.AccessToken,
		ExpiresAt:    whoamiNow.Add(time.Minute),
		RefreshToken: logintest.RefreshToken,
		LoginName:    loginName,
		EndsAt:       endsAt,
	}))
}

func endsAtText(endsAt time.Time) string {
	return endsAt.Local().Format("2006-01-02 15:04 MST")
}

func TestWhoamiShowsTheUserTheHostAndWhenTheLoginEnds(t *testing.T) {
	endsAt := whoamiNow.Add(2*time.Hour + 30*time.Minute)
	storeALoginEndingAt(t, endsAt, logintest.LoginName)

	output, err := whoamiRun{}.do(t)

	require.NoError(t, err)
	require.Equal(t, "Logged in to https://kosli.example as jane@example.com.\n"+
		"The login ends at "+endsAtText(endsAt)+", in 2h30m.\n", output)
}

func TestWhoamiWithLessThanAMinuteLeft(t *testing.T) {
	endsAt := whoamiNow.Add(20 * time.Second)
	storeALoginEndingAt(t, endsAt, logintest.LoginName)

	output, err := whoamiRun{}.do(t)

	require.NoError(t, err)
	require.Contains(t, output, "The login ends at "+endsAtText(endsAt)+", in less than a minute.\n")
}

func TestWhoamiWhenTheEndOfTheLoginIsNotKnown(t *testing.T) {
	storeALoginEndingAt(t, time.Time{}, logintest.LoginName)

	output, err := whoamiRun{}.do(t)

	require.NoError(t, err)
	require.Equal(t, "Logged in to https://kosli.example as jane@example.com.\n"+
		"When the login ends is not known yet: the host says so when the login is next refreshed.\n", output)
}

func TestWhoamiWhenTheServerGaveNoLoginName(t *testing.T) {
	storeALoginEndingAt(t, whoamiNow.Add(time.Hour), "")

	output, err := whoamiRun{}.do(t)

	require.NoError(t, err)
	require.Contains(t, output, "Logged in to https://kosli.example.\n")
}

func TestWhoamiNeverPrintsAStoredLoginNameThatHoldsControlCharacters(t *testing.T) {
	storeALoginEndingAt(t, whoamiNow.Add(time.Hour), "jane\x1b]8;;http://evil.example\x07")

	output, err := whoamiRun{}.do(t)

	require.NoError(t, err)
	require.Contains(t, output, "Logged in to https://kosli.example.\n")
	require.NotContains(t, output, "\x1b")
	require.NotContains(t, output, "evil.example")
}

func TestWhoamiOfALoginThatHasEnded(t *testing.T) {
	storeALoginEndingAt(t, whoamiNow, logintest.LoginName)

	_, err := whoamiRun{}.do(t)

	require.EqualError(t, err, "your Kosli login has expired. Run `kosli auth login --host https://kosli.example`")
}

func TestWhoamiWhenNotLoggedIn(t *testing.T) {
	keyring.MockInit()

	_, err := whoamiRun{}.do(t)

	require.EqualError(t, err, "not logged in to https://kosli.example. Run `kosli auth login --host https://kosli.example`")
}

func TestWhoamiOfAnEntryThatIsNotALogin(t *testing.T) {
	keyring.MockInit()
	require.NoError(t, security.SetSecretInCredentialsStore("kosli-login "+logintest.Host, "not json"))

	_, err := whoamiRun{}.do(t)

	var unreadable *login.UnreadableError
	require.ErrorAs(t, err, &unreadable)
}

func TestWhoamiSaysAnAPITokenIsUsedInPlaceOfTheLogin(t *testing.T) {
	storeALoginEndingAt(t, whoamiNow.Add(time.Hour), logintest.LoginName)

	output, err := whoamiRun{apiToken: "an-api-token-never-shown"}.do(t)

	require.NoError(t, err)
	require.Contains(t, output, "An API token is set, so commands use it and not this login.\n")
	require.NotContains(t, output, "an-api-token-never-shown")
}

func TestWhoamiNeverPrintsAToken(t *testing.T) {
	storeALoginEndingAt(t, whoamiNow.Add(time.Hour), logintest.LoginName)

	output, err := whoamiRun{debug: true}.do(t)

	require.NoError(t, err)
	require.NotContains(t, output, logintest.AccessToken)
	require.NotContains(t, output, logintest.RefreshToken)
}

func TestWhoamiRefusesMoreThanOneHost(t *testing.T) {
	keyring.MockInit()

	_, err := whoamiRun{host: "https://a.example,https://b.example"}.do(t)

	require.EqualError(t, err, "'kosli auth whoami' shows the login to one host at a time, and --host names 2. "+
		"Run it once for each host, with --host")
}

func TestWhoamiIsListedAndTakesNoArguments(t *testing.T) {
	cmd := newWhoamiCmd()

	require.False(t, cmd.Hidden)
	require.Error(t, cmd.Args(cmd, []string{"extra"}))
}
