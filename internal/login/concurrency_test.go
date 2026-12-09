package login

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/login/logintest"
	"github.com/stretchr/testify/require"
	keyring "github.com/zalando/go-keyring"
)

// lockedStore is the credentials store behind a mutex, because go-keyring's
// mock is not safe for concurrent use and the system stores are.
type lockedStore struct {
	mu sync.Mutex
}

func (s *lockedStore) get(name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return systemStore{}.get(name)
}

func (s *lockedStore) set(name, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return systemStore{}.set(name, value)
}

func (s *lockedStore) delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return systemStore{}.delete(name)
}

// concurrently has the store and the host locks safe to use from goroutines
// for the rest of the test.
func concurrently(t *testing.T) {
	t.Helper()
	keyring.MockInit()
	originalStore, originalLockDir := credentials, lockDir
	credentials = &lockedStore{}
	dir := t.TempDir()
	lockDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { credentials, lockDir = originalStore, originalLockDir })
}

func expire(t *testing.T) {
	t.Helper()
	stored, err := Load(logintest.Host)
	require.NoError(t, err)
	stored.ExpiresAt = time.Now().Add(-time.Minute).UTC()
	require.NoError(t, Save(logintest.Host, stored))
}

func TestTenRefreshesAtOnceAllSucceedAndLeaveTheLoginWorking(t *testing.T) {
	concurrently(t)
	storedLogin(t, -time.Minute)
	server := logintest.NewRotating(logintest.RefreshToken)
	server.Delay = 20 * time.Millisecond

	var wg sync.WaitGroup
	tokens := make([]string, 10)
	errs := make([]error, 10)
	for i := range 10 {
		wg.Go(func() {
			tokens[i], errs[i] = Token(context.Background(), logintest.Host, server.Client())
		})
	}
	wg.Wait()

	for i := range 10 {
		require.NoError(t, errs[i], "command %d", i)
		require.Equal(t, "access-token-1", tokens[i], "command %d", i)
	}
	require.Equal(t, 1, server.Accepted(), "the server is asked once")
	require.Zero(t, server.Refused())

	expire(t)
	token, err := Token(context.Background(), logintest.Host, server.Client())
	require.NoError(t, err)
	require.Equal(t, "access-token-2", token)
}

func TestWithNoLockARefreshThatLostTheRaceUsesTheNewerLogin(t *testing.T) {
	concurrently(t)
	lockDir = func() (string, error) { return filepath.Join(t.TempDir(), "missing", "\x00"), nil }
	before := storedLogin(t, -time.Minute)
	server := logintest.NewRotating(logintest.RefreshToken)
	var once sync.Once
	newer := &Login{}
	server.BeforeRefresh = func() {
		once.Do(func() {
			access, refresh, ok := server.Refresh(before.RefreshToken)
			require.True(t, ok)
			*newer = Login{AccessToken: access, RefreshToken: refresh, ExpiresAt: time.Now().Add(15 * time.Minute).UTC(), LoginName: before.LoginName}
			require.NoError(t, Save(logintest.Host, newer))
		})
	}

	token, err := Token(context.Background(), logintest.Host, server.Client())
	require.NoError(t, err)
	require.Equal(t, newer.AccessToken, token)

	stored, err := Load(logintest.Host)
	require.NoError(t, err)
	require.Equal(t, newer, stored, "the newer login is not written over")
}

func TestARefusedRefreshWithTheStoreUnchangedHasEnded(t *testing.T) {
	concurrently(t)
	storedLogin(t, -time.Minute)
	server := logintest.NewRotating("a-refresh-token-this-login-never-had")

	_, err := Token(context.Background(), logintest.Host, server.Client())
	require.ErrorIs(t, err, ErrLoginEnded)
}

func TestWithNoLockARefusedRefreshLeavesTheLoginForALockedRefreshToRemove(t *testing.T) {
	concurrently(t)
	lockDir = func() (string, error) { return filepath.Join(t.TempDir(), "missing", "\x00"), nil }
	before := storedLogin(t, -time.Minute)

	_, err := Token(context.Background(), logintest.Host, logintest.NewRotating("a-refresh-token-this-login-never-had").Client())
	require.ErrorIs(t, err, ErrLoginEnded)

	stored, err := Load(logintest.Host)
	require.NoError(t, err)
	require.Equal(t, before, stored, "with no lock, a login stored after the second read could be the one removed")
}

func TestWithNoLockARefusedRefreshLeavesANewerLoginStored(t *testing.T) {
	concurrently(t)
	lockDir = func() (string, error) { return filepath.Join(t.TempDir(), "missing", "\x00"), nil }
	storedLogin(t, -time.Minute)
	newer := &Login{AccessToken: "newer-access-token", RefreshToken: "newer-refresh-token", ExpiresAt: time.Now().Add(-time.Minute).UTC()}
	server := logintest.NewRotating("a-refresh-token-this-login-never-had")
	server.BeforeRefresh = func() { require.NoError(t, Save(logintest.Host, newer)) }

	_, err := Token(context.Background(), logintest.Host, server.Client())
	require.ErrorIs(t, err, ErrLoginEnded)

	stored, err := Load(logintest.Host)
	require.NoError(t, err)
	require.Equal(t, newer, stored, "only the login that was refused is removed")
}

func TestALoginThatFinishesDuringARefreshIsNotWrittenOver(t *testing.T) {
	concurrently(t)
	storedLogin(t, -time.Minute)
	server := logintest.NewRotating(logintest.RefreshToken)
	newLogin := &Login{AccessToken: "account-b-access", RefreshToken: "account-b-refresh", LoginName: "bob@example.com"}
	var loggedIn sync.WaitGroup
	server.BeforeRefresh = func() {
		loggedIn.Go(func() {
			require.NoError(t, Replace(logintest.Host, newLogin))
		})
		// Long enough for a login that did not wait to have been saved.
		time.Sleep(50 * time.Millisecond)
	}

	_, err := Token(context.Background(), logintest.Host, server.Client())
	require.NoError(t, err)
	loggedIn.Wait()

	stored, err := Load(logintest.Host)
	require.NoError(t, err)
	require.Equal(t, newLogin, stored)
}

func TestALogoutDuringARefreshWaitsForItAndLeavesNothingStored(t *testing.T) {
	concurrently(t)
	storedLogin(t, -time.Minute)
	server := logintest.NewRotating(logintest.RefreshToken)
	loggedOut := make(chan error, 1)
	var once sync.Once
	server.AfterRefresh = func() {
		once.Do(func() {
			go func() { loggedOut <- Logout(context.Background(), logintest.Host, server.Client()) }()
			// A logout that does not wait for the refresh finishes here,
			// before the refreshed login is stored, and the refresh then
			// stores a login the host has ended.
			select {
			case err := <-loggedOut:
				loggedOut <- err
			case <-time.After(200 * time.Millisecond):
			}
		})
	}

	_, err := Token(context.Background(), logintest.Host, server.Client())
	require.NoError(t, err)
	require.NoError(t, <-loggedOut)

	_, err = Load(logintest.Host)
	require.ErrorIs(t, err, ErrNotLoggedIn)
	require.Equal(t, []string{"refresh-token-1"}, server.Revoked(), "the refreshed login is the one revoked")
}
