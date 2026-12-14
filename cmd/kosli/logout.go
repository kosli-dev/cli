package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/kosli-dev/cli/internal/login"
	"github.com/spf13/cobra"
)

const logoutShortDesc = `Log out of Kosli from the command line.`

const logoutLongDesc = logoutShortDesc + `

The command ends the login that ^kosli auth login^ made for the host: it asks the host to revoke
the login, so that it can no longer be refreshed from anywhere, and then removes it from the
system credentials store.

An access token the login was given just before you log out still works until it expires,
a few minutes later. The command removes its own copy at once, so this matters only if the
token was copied somewhere else.

You log out of one host at a time: the one set with ^--host^, ^KOSLI_HOST^ or
^kosli config --host^.`

const logoutExample = `
# log out of Kosli
kosli auth logout

# log out of another Kosli host
kosli auth logout --host https://app.us.kosli.com
`

type logoutOptions struct{}

func newLogoutCmd() *cobra.Command {
	o := new(logoutOptions)
	return &cobra.Command{
		Use:     "logout",
		Short:   logoutShortDesc,
		Long:    logoutLongDesc,
		Example: logoutExample,
		// Hidden for as long as kosli auth login is.
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			return o.run(ctx)
		},
	}
}

func (o *logoutOptions) run(ctx context.Context) error {
	if hosts := strings.Split(global.Host, ","); len(hosts) > 1 {
		return fmt.Errorf("'kosli auth logout' logs out of one host at a time, and --host names %d. Run it once for each host, with --host", len(hosts))
	}
	host := login.HostKey(global.Host)
	if global.DryRun {
		logger.Info("This is a dry run: not logging out of %s", host)
		return nil
	}

	logger.Debug("logging out of %s", host)
	err := login.Logout(ctx, host, loginHTTPClient())
	var unreadable *login.UnreadableError
	var notRevoked *login.NotRevokedError
	switch {
	case errors.Is(err, login.ErrNotLoggedIn):
		logger.Info("Not logged in to %s.", host)
		return nil
	case errors.As(err, &unreadable):
		logger.Info("The login stored for %s could not be read, so it was removed without being revoked.", host)
		return nil
	case errors.Is(err, login.ErrCancelled):
		return errors.New("the logout was interrupted. Nothing was removed")
	case errors.As(err, &notRevoked):
		return fmt.Errorf("the login was removed from this machine, but it was not revoked (%w). "+
			"Until it ends, a copy of it made elsewhere can still be used", notRevoked.Err)
	case err != nil:
		return err
	}
	logger.Info("Logged out of %s.", host)
	return nil
}
