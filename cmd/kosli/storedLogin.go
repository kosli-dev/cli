package main

import (
	"context"
	"errors"

	"github.com/kosli-dev/cli/internal/login"
)

// useStoredLogin sets the API token to the access token of the login stored
// for the host. Having no login leaves the token unset, so that the command
// fails as it always has.
func useStoredLogin(global *GlobalOpts) error {
	token, err := login.Token(context.Background(), global.Host, loginHTTPClient())
	if errors.Is(err, login.ErrNotLoggedIn) {
		return nil
	}
	if err != nil {
		return err
	}
	logger.Debug("using the login stored for %s", login.HostKey(global.Host))
	global.ApiToken = token
	return nil
}
