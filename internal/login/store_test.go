package login

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/login/logintest"
	"github.com/kosli-dev/cli/internal/security"
	"github.com/stretchr/testify/require"
	keyring "github.com/zalando/go-keyring"
)

func aLogin() *Login {
	return &Login{
		AccessToken:  logintest.AccessToken,
		ExpiresAt:    time.Date(2026, 12, 3, 12, 15, 0, 0, time.UTC),
		RefreshToken: logintest.RefreshToken,
		LoginName:    "jane@example.com",
		EndsAt:       time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC),
	}
}

func TestALoginIsStoredForTheHostItLoggedInTo(t *testing.T) {
	keyring.MockInit()
	other := aLogin()
	other.LoginName = "jane@elsewhere.example"

	require.NoError(t, Save("https://app.kosli.com", aLogin()))
	require.NoError(t, Save("https://app.us.kosli.com", other))

	stored, err := Load("https://app.kosli.com")
	require.NoError(t, err)
	require.Equal(t, aLogin(), stored)
	stored, err = Load("https://app.us.kosli.com")
	require.NoError(t, err)
	require.Equal(t, other, stored)
}

func TestTheSameHostWrittenDifferentlyIsTheSameLogin(t *testing.T) {
	keyring.MockInit()
	require.NoError(t, Save("https://App.Kosli.com/", aLogin()))

	for _, host := range []string{"https://app.kosli.com", "HTTPS://APP.KOSLI.COM", " https://app.kosli.com/ "} {
		stored, err := Load(host)
		require.NoError(t, err, host)
		require.Equal(t, aLogin(), stored, host)
	}
}

func TestAPortOrASchemeMakesADifferentHost(t *testing.T) {
	keyring.MockInit()
	require.NoError(t, Save("http://localhost:8001", aLogin()))

	for _, host := range []string{"http://localhost:8002", "http://localhost", "https://localhost:8001"} {
		_, err := Load(host)
		require.ErrorIs(t, err, ErrNotLoggedIn, host)
	}
}

func TestALookAlikeCapitalLetterMakesADifferentHost(t *testing.T) {
	keyring.MockInit()
	require.NoError(t, Save("https://app.kosli.com", aLogin()))
	require.NoError(t, Save("app.kosli.com", aLogin()))

	for _, host := range []string{"https://app.kosl\u0130.com", "app.kosl\u0130.com"} {
		_, err := Load(host)
		require.ErrorIs(t, err, ErrNotLoggedIn, host)
	}
}

func TestLoadWithNothingStored(t *testing.T) {
	keyring.MockInit()

	stored, err := Load("https://app.kosli.com")

	require.ErrorIs(t, err, ErrNotLoggedIn)
	require.Nil(t, stored)
}

// The entry's name and members are read by other commands and by other
// versions of the CLI, so this test pins them rather than round-tripping.
func TestTheStoredEntryHasTheDocumentedNameAndMembers(t *testing.T) {
	keyring.MockInit()
	require.NoError(t, Save("https://app.kosli.com", aLogin()))

	entry, err := security.GetSecretFromCredentialsStore("kosli-login https://app.kosli.com")
	require.NoError(t, err)

	var members map[string]any
	require.NoError(t, json.Unmarshal([]byte(entry), &members))
	require.Equal(t, map[string]any{
		"access_token":  logintest.AccessToken,
		"expires_at":    "2026-12-03T12:15:00Z",
		"refresh_token": logintest.RefreshToken,
		"login_name":    "jane@example.com",
		"ends_at":       "2026-12-04T12:00:00Z",
	}, members)
}

func TestAStoredLoginWithNoKnownEndHasNoEndMember(t *testing.T) {
	keyring.MockInit()
	stored := aLogin()
	stored.EndsAt = time.Time{}
	require.NoError(t, Save("https://app.kosli.com", stored))

	entry, err := security.GetSecretFromCredentialsStore("kosli-login https://app.kosli.com")
	require.NoError(t, err)
	require.NotContains(t, entry, "ends_at")
}

func TestLoadOfAnEntryThatIsNotALogin(t *testing.T) {
	keyring.MockInit()
	require.NoError(t, security.SetSecretInCredentialsStore("kosli-login https://app.kosli.com", "not json "+logintest.AccessToken))

	_, err := Load("https://app.kosli.com")

	require.Error(t, err)
	require.NotErrorIs(t, err, ErrNotLoggedIn)
	require.NotContains(t, err.Error(), logintest.AccessToken)
}

// An entry stored before login names were checked, or changed since, may hold
// a name that is not safe to print. It is loaded without one.
func TestLoadDropsAStoredLoginNameThatIsNotSafeToPrint(t *testing.T) {
	keyring.MockInit()
	stored := aLogin()
	stored.LoginName = "jane\x1b]8;;http://evil.example\x07"
	require.NoError(t, Save(logintest.Host, stored))

	loaded, err := Load(logintest.Host)

	require.NoError(t, err)
	require.Empty(t, loaded.LoginName)
	require.Equal(t, logintest.AccessToken, loaded.AccessToken)
}

func TestCheckStorePassesWhenTheStoreWorks(t *testing.T) {
	keyring.MockInit()

	require.NoError(t, CheckStore("https://app.kosli.com"))

	require.NoError(t, Save("https://app.kosli.com", aLogin()))
	require.NoError(t, CheckStore("https://app.kosli.com"))
}

func TestAnUnusableStoreIsReported(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret service"))

	for name, err := range map[string]error{
		"check": CheckStore("https://app.kosli.com"),
		"save":  Save("https://app.kosli.com", aLogin()),
	} {
		var unavailable *StoreUnavailableError
		require.ErrorAs(t, err, &unavailable, name)
		require.Contains(t, err.Error(), "no secret service", name)
		require.NotContains(t, err.Error(), logintest.AccessToken, name)
	}
}

func TestDeleteRemovesOnlyTheLoginForTheHost(t *testing.T) {
	keyring.MockInit()
	require.NoError(t, Save("https://app.kosli.com", aLogin()))
	require.NoError(t, Save("https://app.us.kosli.com", aLogin()))

	require.NoError(t, Delete("https://App.Kosli.com/"))

	_, err := Load("https://app.kosli.com")
	require.ErrorIs(t, err, ErrNotLoggedIn)
	_, err = Load("https://app.us.kosli.com")
	require.NoError(t, err)
}

func TestDeleteWithNothingStoredIsNotAnError(t *testing.T) {
	keyring.MockInit()

	require.NoError(t, Delete("https://app.kosli.com"))
}

func TestDeleteReportsAStoreThatCannotBeUsed(t *testing.T) {
	keyring.MockInitWithError(errors.New("no Secret Service"))
	t.Cleanup(keyring.MockInit)

	var unavailable *StoreUnavailableError
	require.ErrorAs(t, Delete("https://app.kosli.com"), &unavailable)
}
