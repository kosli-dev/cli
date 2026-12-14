package login

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kosli-dev/cli/internal/login/logintest"
	"github.com/kosli-dev/cli/internal/requests"
	"github.com/stretchr/testify/require"
	keyring "github.com/zalando/go-keyring"
)

func storedLogin(t *testing.T, expiresIn time.Duration) *Login {
	t.Helper()
	keyring.MockInit()
	stored := aLogin()
	stored.ExpiresAt = time.Now().Add(expiresIn).UTC()
	require.NoError(t, Save(logintest.Host, stored))
	return stored
}

func TestTokenIsTheStoredAccessTokenForTheHost(t *testing.T) {
	storedLogin(t, time.Hour)

	token, err := Token(context.Background(), logintest.Host, new(logintest.Server).Client())
	require.NoError(t, err)
	require.Equal(t, logintest.AccessToken, token)
}

func TestTokenForAHostWithNoLoginIsNotLoggedIn(t *testing.T) {
	keyring.MockInit()
	require.NoError(t, Save("https://other.example", aLogin()))

	_, err := Token(context.Background(), logintest.Host, new(logintest.Server).Client())
	require.ErrorIs(t, err, ErrNotLoggedIn)
}

func TestAnExpiredAccessTokenIsRefreshedAndTheNewPairStored(t *testing.T) {
	storedLogin(t, -time.Minute)
	server := logintest.Refreshing(logintest.Refreshed)

	token, err := Token(context.Background(), logintest.Host, server.Client())
	require.NoError(t, err)
	require.Equal(t, logintest.NewAccessToken, token)

	forms := server.TokenForms()
	require.Len(t, forms, 1)
	require.Equal(t, "refresh_token", forms[0].Get("grant_type"))
	require.Equal(t, logintest.RefreshToken, forms[0].Get("refresh_token"))
	require.Equal(t, ClientID, forms[0].Get("client_id"))

	stored, err := Load(logintest.Host)
	require.NoError(t, err)
	require.Equal(t, logintest.NewAccessToken, stored.AccessToken)
	require.Equal(t, logintest.NewRefreshToken, stored.RefreshToken)
	require.WithinDuration(t, time.Now().Add(logintest.TokenLifetime), stored.ExpiresAt, 5*time.Second)
}

func TestAnAccessTokenAboutToExpireIsRefreshed(t *testing.T) {
	storedLogin(t, 30*time.Second)
	server := logintest.Refreshing(logintest.Refreshed)

	token, err := Token(context.Background(), logintest.Host, server.Client())
	require.NoError(t, err)
	require.Equal(t, logintest.NewAccessToken, token)
}

func TestAnAccessTokenWithTimeLeftIsUsedWithoutAskingTheServer(t *testing.T) {
	storedLogin(t, 5*time.Minute)
	server := logintest.Refreshing(logintest.Refreshed)

	token, err := Token(context.Background(), logintest.Host, server.Client())
	require.NoError(t, err)
	require.Equal(t, logintest.AccessToken, token)
	require.Zero(t, server.Requests())
}

func TestALoginStoredWithNoLifetimeIsNeverRefreshed(t *testing.T) {
	keyring.MockInit()
	stored := aLogin()
	stored.ExpiresAt = time.Time{}
	require.NoError(t, Save(logintest.Host, stored))
	server := logintest.Refreshing(logintest.Refreshed)

	token, err := Token(context.Background(), logintest.Host, server.Client())
	require.NoError(t, err)
	require.Equal(t, logintest.AccessToken, token)
	require.Zero(t, server.Requests())
}

func TestARefreshStoresWhenTheServerSaysTheLoginEnds(t *testing.T) {
	storedLogin(t, -time.Minute)

	_, err := Token(context.Background(), logintest.Host, logintest.Refreshing(logintest.Refreshed).Client())
	require.NoError(t, err)

	stored, err := Load(logintest.Host)
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().Add(logintest.LoginLeft), stored.EndsAt, 5*time.Second)
}

func TestARefreshThatDoesNotSayWhenTheLoginEndsKeepsTheStoredEnd(t *testing.T) {
	keyring.MockInit()
	stored := aLogin()
	stored.ExpiresAt = time.Now().Add(-time.Minute).UTC()
	stored.EndsAt = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	require.NoError(t, Save(logintest.Host, stored))
	server := logintest.Refreshing(logintest.JSON(http.StatusOK,
		`{"access_token":"`+logintest.NewAccessToken+`","token_type":"Bearer","expires_in":900,"refresh_token":"`+logintest.NewRefreshToken+`"}`))

	_, err := Token(context.Background(), logintest.Host, server.Client())
	require.NoError(t, err)

	refreshed, err := Load(logintest.Host)
	require.NoError(t, err)
	require.Equal(t, stored.EndsAt, refreshed.EndsAt)
}

func TestARefreshKeepsWhoLoggedIn(t *testing.T) {
	storedLogin(t, -time.Minute)

	_, err := Token(context.Background(), logintest.Host, logintest.Refreshing(logintest.Refreshed).Client())
	require.NoError(t, err)

	stored, err := Load(logintest.Host)
	require.NoError(t, err)
	require.Equal(t, aLogin().LoginName, stored.LoginName)
}

func TestARefusedRefreshHasEndedTheLoginAndRemovesIt(t *testing.T) {
	storedLogin(t, -time.Minute)

	_, err := Token(context.Background(), logintest.Host, logintest.Refreshing(logintest.OAuthError("invalid_grant")).Client())
	require.ErrorIs(t, err, ErrLoginEnded)

	_, err = Load(logintest.Host)
	require.ErrorIs(t, err, ErrNotLoggedIn)
}

func TestAnExpiredLoginWithNoRefreshTokenHasEndedWithoutAskingTheServer(t *testing.T) {
	keyring.MockInit()
	stored := aLogin()
	stored.ExpiresAt = time.Now().Add(-time.Minute).UTC()
	stored.RefreshToken = ""
	require.NoError(t, Save(logintest.Host, stored))
	server := logintest.Refreshing(logintest.Refreshed)

	_, err := Token(context.Background(), logintest.Host, server.Client())
	require.ErrorIs(t, err, ErrLoginEnded)
	require.Zero(t, server.Requests())

	_, err = Load(logintest.Host)
	require.ErrorIs(t, err, ErrNotLoggedIn)
}

// undeletableStore is a credentials store that reads and writes, and refuses
// to delete.
type undeletableStore struct{ systemStore }

func (undeletableStore) delete(string) error {
	return errors.New("the keychain is locked")
}

func TestARefusedRefreshOfALoginThatCannotBeRemovedHasStillEnded(t *testing.T) {
	storedLogin(t, -time.Minute)
	original := credentials
	credentials = undeletableStore{}
	t.Cleanup(func() { credentials = original })

	_, err := Token(context.Background(), logintest.Host, logintest.Refreshing(logintest.OAuthError("invalid_grant")).Client())
	require.ErrorIs(t, err, ErrLoginEnded)
}

func TestARefreshThatReachesNoServerKeepsTheLogin(t *testing.T) {
	before := storedLogin(t, -time.Minute)

	_, err := Token(context.Background(), logintest.Host, logintest.Refreshing(logintest.Unreachable("connection refused")).Client())
	var unreachable *UnreachableError
	require.ErrorAs(t, err, &unreachable)

	stored, err := Load(logintest.Host)
	require.NoError(t, err)
	require.Equal(t, before, stored)
}

// The retrying client gives up on a server that keeps answering 500, and
// passes on no answer to read.
func TestARefreshAnsweredWithAServerErrorKeepsTheLogin(t *testing.T) {
	gaveUp := logintest.Unreachable("")
	gaveUp.Err = &requests.GaveUpError{Attempts: 4, Status: http.StatusInternalServerError}
	answers := map[string]logintest.Answer{
		"answered once":         logintest.HTML(http.StatusInternalServerError),
		"after retries ran out": gaveUp,
	}
	for name, answer := range answers {
		t.Run(name, func(t *testing.T) {
			before := storedLogin(t, -time.Minute)

			_, err := Token(context.Background(), logintest.Host, logintest.Refreshing(answer).Client())
			var refused *RefusedError
			require.ErrorAs(t, err, &refused)
			require.Equal(t, http.StatusInternalServerError, refused.Status)

			stored, err := Load(logintest.Host)
			require.NoError(t, err)
			require.Equal(t, before, stored)
		})
	}
}

func TestARefreshRefusedForAnotherReasonSaysWhyAndQuotesNoBody(t *testing.T) {
	storedLogin(t, -time.Minute)
	answer := logintest.JSON(http.StatusBadRequest, `{"error":"invalid_client","error_description":"unknown client","echo":"`+logintest.RefreshToken+`"}`)

	_, err := Token(context.Background(), logintest.Host, logintest.Refreshing(answer).Client())
	var refused *RefusedError
	require.ErrorAs(t, err, &refused)
	require.Equal(t, "invalid_client", refused.Code)
	require.NotContains(t, err.Error(), logintest.RefreshToken)
}

// refusingWrites is a credentials store that reads, and refuses every write,
// as one does that locks between a read and a write, or refuses an entry
// grown past its size limit.
type refusingWrites struct{ systemStore }

func (refusingWrites) set(string, string) error {
	return errors.New("the keychain is locked")
}

func TestARefreshThatCannotBeKeptSaysSoAndIsNotTakenForNoStore(t *testing.T) {
	storedLogin(t, -time.Minute)
	original := credentials
	credentials = refusingWrites{}
	t.Cleanup(func() { credentials = original })

	_, err := Token(context.Background(), logintest.Host, logintest.Refreshing(logintest.Refreshed).Client())
	require.ErrorContains(t, err, "could not be kept")
	require.ErrorContains(t, err, "the keychain is locked")
	var unavailable *StoreUnavailableError
	require.False(t, errors.As(err, &unavailable), "a store that read the login is not one that is missing")
}

func TestATokenSourceGivesTheStoredAccessTokenUntilItIsAboutToExpire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		storedLogin(t, 5*time.Minute)
		server := logintest.Refreshing(logintest.Refreshed)
		source := NewSource(logintest.Host, server.Client()).Token

		token, err := source(t.Context())
		require.NoError(t, err)
		require.Equal(t, logintest.AccessToken, token)

		time.Sleep(3 * time.Minute)
		token, err = source(t.Context())
		require.NoError(t, err)
		require.Equal(t, logintest.AccessToken, token)
		require.Zero(t, server.Requests())

		time.Sleep(90 * time.Second)
		token, err = source(t.Context())
		require.NoError(t, err)
		require.Equal(t, logintest.NewAccessToken, token)
		require.Len(t, server.TokenForms(), 1)
	})
}

func TestATokenSourceReadsTheStoreOnlyWhenItsTokenIsAboutToExpire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stored := storedLogin(t, 5*time.Minute)
		source := NewSource(logintest.Host, new(logintest.Server).Client()).Token
		_, err := source(t.Context())
		require.NoError(t, err)

		// Another command refreshes the login in the meantime.
		other := *stored
		other.AccessToken = "another-commands-access-token"
		other.ExpiresAt = time.Now().Add(15 * time.Minute).UTC()
		require.NoError(t, Save(logintest.Host, &other))

		token, err := source(t.Context())
		require.NoError(t, err)
		require.Equal(t, logintest.AccessToken, token, "the token still has time left")

		time.Sleep(4*time.Minute + time.Second)
		token, err = source(t.Context())
		require.NoError(t, err)
		require.Equal(t, "another-commands-access-token", token)
	})
}

func TestATokenSourceWithNoLoginIsNotLoggedIn(t *testing.T) {
	keyring.MockInit()

	_, err := NewSource(logintest.Host, new(logintest.Server).Client()).Token(context.Background())
	require.ErrorIs(t, err, ErrNotLoggedIn)
}

func TestRenewRefreshesALoginWhoseAccessTokenWasRejectedBeforeItExpired(t *testing.T) {
	storedLogin(t, time.Hour)
	server := logintest.Refreshing(logintest.Refreshed)

	token, err := NewSource(logintest.Host, server.Client()).Renew(context.Background(), logintest.AccessToken)
	require.NoError(t, err)
	require.Equal(t, logintest.NewAccessToken, token)
	require.Equal(t, 1, server.Requests())

	stored, err := Load(logintest.Host)
	require.NoError(t, err)
	require.Equal(t, logintest.NewAccessToken, stored.AccessToken)
}

func TestAfterARenewalTheSourceGivesTheRenewedToken(t *testing.T) {
	storedLogin(t, time.Hour)
	server := logintest.Refreshing(logintest.Refreshed)
	source := NewSource(logintest.Host, server.Client())
	first, err := source.Token(context.Background())
	require.NoError(t, err)

	_, err = source.Renew(context.Background(), first)
	require.NoError(t, err)
	token, err := source.Token(context.Background())
	require.NoError(t, err)
	require.Equal(t, logintest.NewAccessToken, token)
	require.Equal(t, 1, server.Requests())
}

func TestRenewUsesALoginStoredSinceTheRejectedTokenWasGiven(t *testing.T) {
	storedLogin(t, time.Hour)
	server := logintest.Refreshing(logintest.Refreshed)

	token, err := NewSource(logintest.Host, server.Client()).Renew(context.Background(), "a-token-another-command-had")
	require.NoError(t, err)
	require.Equal(t, logintest.AccessToken, token)
	require.Zero(t, server.Requests())
}

func TestARefusedRenewalHasEndedTheLoginAndRemovesIt(t *testing.T) {
	storedLogin(t, time.Hour)
	server := logintest.Refreshing(logintest.OAuthError("invalid_grant"))

	_, err := NewSource(logintest.Host, server.Client()).Renew(context.Background(), logintest.AccessToken)
	require.ErrorIs(t, err, ErrLoginEnded)

	_, err = Load(logintest.Host)
	require.ErrorIs(t, err, ErrNotLoggedIn)
}

func TestAfterARefusedRenewalTheSourceGivesNoToken(t *testing.T) {
	storedLogin(t, time.Hour)
	server := logintest.Refreshing(logintest.OAuthError("invalid_grant"))
	source := NewSource(logintest.Host, server.Client())
	first, err := source.Token(context.Background())
	require.NoError(t, err)

	_, err = source.Renew(context.Background(), first)
	require.ErrorIs(t, err, ErrLoginEnded)
	_, err = source.Token(context.Background())
	require.ErrorIs(t, err, ErrNotLoggedIn)
}
