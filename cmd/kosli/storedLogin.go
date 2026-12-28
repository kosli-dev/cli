package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/kosli-dev/cli/internal/login"
	"github.com/kosli-dev/cli/internal/requests"
	"github.com/spf13/cobra"
)

// storedLoginError reports a problem with the stored login. None of the
// command's flags would put it right, so it is shown without the usage line.
type storedLoginError struct{ error }

// errorBeforePrintingUsageUnlessLogin is ErrorBeforePrintingUsage for the
// error of RequireGlobalFlags, which shows a stored-login error as it is.
func errorBeforePrintingUsageUnlessLogin(cmd *cobra.Command, err error) error {
	var loginErr *storedLoginError
	if errors.As(err, &loginErr) {
		return err
	}
	return ErrorBeforePrintingUsage(cmd, err.Error())
}

// useStoredLogin sets the API token to the access token of the login stored
// for the host. Having no login leaves the token unset, so that the command
// fails as it always has. So does having no credentials store, as on most CI
// runners, where nobody has logged in and a token is the way in.
//
// The access token outlives only a few minutes of the command, so each
// request sent with it carries instead the login's access token of the
// moment, refreshed as needed.
func useStoredLogin(global *GlobalOpts) error {
	host := global.Host
	source := login.NewSource(host, loginHTTPClient())
	// Without cancellation: a refresh spends a single-use token, so one cut
	// short loses the stored login.
	token, err := source.Token(context.Background()) //nolint:forbidigo // must not be cancelled
	var unavailable *login.StoreUnavailableError
	switch {
	case errors.Is(err, login.ErrNotLoggedIn):
		return nil
	case errors.As(err, &unavailable):
		logger.Debug("the stored login could not be read: %v", err)
		return nil
	case err != nil:
		return storedLoginTokenError(host, err)
	}
	logger.Debug("using the login stored for %s", login.HostKey(host))
	global.ApiToken = token
	global.usingStoredLogin = true
	kosliClient.UseTokenSource(token, func(ctx context.Context) (string, error) {
		token, err := source.Token(ctx)
		if err != nil {
			return "", storedLoginTokenError(host, err)
		}
		return token, nil
	})
	// A token rejected before it expired may be put right by a refresh, which
	// spares the person a 'kosli auth login'.
	kosliClient.RenewSourcedToken(func(ctx context.Context, rejected string) (string, error) {
		token, err := source.Renew(ctx, rejected)
		if err != nil {
			return "", storedLoginTokenError(host, err)
		}
		logger.Debug("renewed the login stored for %s", login.HostKey(host))
		return token, nil
	})
	return nil
}

// storedLoginTokenError is the error shown when the login stored for host
// gave no access token. A login gone part-way through a command, removed by
// 'kosli auth logout' or by another command whose refresh was refused, has ended
// as far as this command is concerned.
func storedLoginTokenError(host string, err error) error {
	var unreachable *login.UnreachableError
	var refused *login.RefusedError
	var sentElsewhere *login.SentElsewhereError
	switch {
	case errors.Is(err, login.ErrLoginEnded), errors.Is(err, login.ErrNotLoggedIn):
		return loginExpiredError(host)
	case errors.As(err, &unreachable), errors.As(err, &refused), errors.As(err, &sentElsewhere):
		// Only invalid_grant ends a login: after any other failure the next
		// command can refresh it, so logging in again is not the remedy.
		return fmt.Errorf("your Kosli login could not be refreshed, and is kept: %w", err)
	}
	return err
}

// storedLoginRejected is the expired-login error when err is Kosli refusing
// the stored login's access token, and err otherwise. A 403 is left alone: the
// login was accepted, and logging in again would not change the answer.
func storedLoginRejected(err error) error {
	var apiErr *requests.APIError
	if global.usingStoredLogin && errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusUnauthorized {
		return loginExpiredError(global.Host)
	}
	return err
}

// loginExpiredError is worded as kosli-dev/server#8441 asks.
func loginExpiredError(host string) error {
	return fmt.Errorf("your Kosli login has expired. Run `%s`", loginCommand(host))
}

// loginCommand is the command that logs in to host. Any other host is named,
// because a bare 'kosli auth login' logs in to the default one.
func loginCommand(host string) string {
	command := "kosli auth login"
	if login.HostKey(host) != login.HostKey(defaultHost) {
		command += " --host " + login.HostKey(host)
	}
	return command
}
