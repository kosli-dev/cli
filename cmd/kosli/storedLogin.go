package main

import (
	"context"
	"errors"

	"github.com/kosli-dev/cli/internal/login"
)

// useStoredLogin sets the API token to the access token of the login stored
// for the host. Having no login leaves the token unset, so that the command
// fails as it always has. So does having no credentials store, as on most CI
// runners, where nobody has logged in and a token is the way in.
func useStoredLogin(global *GlobalOpts) error {
	token, err := login.Token(context.Background(), global.Host, loginHTTPClient())
	var unavailable *login.StoreUnavailableError
	switch {
	case errors.Is(err, login.ErrNotLoggedIn):
		return nil
	case errors.As(err, &unavailable):
		logger.Debug("the stored login could not be read: %v", err)
		return nil
	case err != nil:
		return err
	}
	logger.Debug("using the login stored for %s", login.HostKey(global.Host))
	global.ApiToken = token
	return nil
}
