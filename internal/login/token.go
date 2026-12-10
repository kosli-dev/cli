package login

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

// ErrLoginEnded reports that the stored login can no longer be refreshed: it
// reached its end, was revoked, or was stored with no refresh token.
var ErrLoginEnded = errors.New("the login has ended")

// refreshMargin is how long before its expiry an access token is refreshed, so
// that it does not run out while a command is still using it.
const refreshMargin = time.Minute

// Token returns an access token for host from the login stored for it,
// refreshing the login first when its access token has expired or is about
// to. It returns ErrNotLoggedIn when no login is stored. Any request it makes
// is made with client.
func Token(ctx context.Context, host string, client *http.Client) (string, error) {
	current, err := currentLogin(ctx, host, client)
	if err != nil {
		return "", err
	}
	return current.AccessToken, nil
}

// TokenSource returns a function that gives, each time it is called, an
// access token for host as Token does. The store is read again only once the
// token it last gave is about to expire, so that a command sending many
// requests reads it once in each token's lifetime. So a command that is
// running when 'kosli logout' removes the login goes on with the token it
// holds until that token is about to expire, as the host still accepts it.
func TokenSource(host string, client *http.Client) func(context.Context) (string, error) {
	var mu sync.Mutex
	var current *Login
	return func(ctx context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if current == nil || current.needsRefresh(time.Now()) {
			latest, err := currentLogin(ctx, host, client)
			if err != nil {
				return "", err
			}
			current = latest
		}
		return current.AccessToken, nil
	}
}

// currentLogin is the login stored for host, refreshed first when its access
// token needs it.
func currentLogin(ctx context.Context, host string, client *http.Client) (*Login, error) {
	stored, err := Load(host)
	if err != nil {
		return nil, err
	}
	if !stored.needsRefresh(time.Now()) {
		return stored, nil
	}

	// A refresh token works once, so two commands that refresh at the same
	// moment would leave one of them logged out. The second waits here, and
	// then finds what the first stored.
	unlock, lockErr := lockHost(host)
	if lockErr == nil {
		defer unlock()
		if stored, err = Load(host); err != nil {
			return nil, err
		}
		if !stored.needsRefresh(time.Now()) {
			return stored, nil
		}
	}

	refreshed, err := NewFlow(host, client).Refresh(ctx, stored)
	if errors.Is(err, ErrLoginEnded) {
		// Where no lock could be taken, or the store is shared by machines
		// that cannot share one, another process may have refreshed first.
		// What it stored is used, and is not written over.
		return newerLogin(host, stored, lockErr == nil)
	}
	if err != nil {
		return nil, err
	}
	// The refresh token just used no longer works, so the new one is kept
	// before anything else happens.
	if err := Save(host, refreshed); err != nil {
		// Not wrapped: a store that has just read the login is not a missing
		// one, and a caller that ignores a missing store must not ignore this.
		return nil, fmt.Errorf("the login was refreshed, but it could not be kept, so it has ended: %v", err)
	}
	return refreshed, nil
}

// newerLogin returns the login stored for host since stale was read, or
// ErrLoginEnded when there is none. When stale is still the one stored and
// the host's lock is held, it is removed: it can never be refreshed again.
func newerLogin(host string, stale *Login, locked bool) (*Login, error) {
	latest, err := Load(host)
	if err != nil {
		return nil, ErrLoginEnded
	}
	if latest.RefreshToken == stale.RefreshToken {
		// Without the lock, a login stored after the read above would be the
		// one removed. The ended one is left for a command that holds it.
		// Failing to remove it changes nothing for this command either, and
		// the next one finds the login ended in the same way.
		if locked {
			_ = Delete(host)
		}
		return nil, ErrLoginEnded
	}
	if latest.needsRefresh(time.Now()) {
		return nil, ErrLoginEnded
	}
	return latest, nil
}

// needsRefresh reports whether the access token has expired, or will have
// within refreshMargin of now. One stored with no lifetime never does.
func (l *Login) needsRefresh(now time.Time) bool {
	return !l.ExpiresAt.IsZero() && now.Add(refreshMargin).After(l.ExpiresAt)
}

// Refresh exchanges the refresh token of stored for a new access token and a
// new refresh token. stored's refresh token does not work again afterwards.
func (f *Flow) Refresh(ctx context.Context, stored *Login) (*Login, error) {
	if stored.RefreshToken == "" {
		return nil, ErrLoginEnded
	}
	// Passed with no access token, so the library refreshes whatever the
	// expiry, and the decision of when to stays with needsRefresh.
	token, err := f.config.TokenSource(f.withClient(ctx), &oauth2.Token{RefreshToken: stored.RefreshToken}).Token()
	if err != nil {
		return nil, f.refreshError(ctx, err)
	}
	loginName, _ := token.Extra("login_name").(string)
	if loginName == "" {
		loginName = stored.LoginName
	}
	// A refresh never moves the end of a login, so the one already stored
	// still holds when the server does not say.
	endsAt := loginEnd(token)
	if endsAt.IsZero() {
		endsAt = stored.EndsAt
	}
	return &Login{
		AccessToken:  token.AccessToken,
		ExpiresAt:    token.Expiry.UTC(),
		RefreshToken: token.RefreshToken,
		LoginName:    loginName,
		EndsAt:       endsAt,
	}, nil
}

func (f *Flow) refreshError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ErrCancelled
	}
	var retrieve *oauth2.RetrieveError
	if errors.As(err, &retrieve) {
		if retrieve.ErrorCode == "invalid_grant" {
			return ErrLoginEnded
		}
		return f.refused(retrieve)
	}
	if transport := f.transportError(err); transport != nil {
		return transport
	}
	return &RefusedError{Host: f.host}
}
