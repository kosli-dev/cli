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

The command ends the login that ^kosli login^ made for the host: it asks the host to revoke
the login, so that it can no longer be refreshed from anywhere, and then removes it from the
system credentials store.

An access token the login was given just before you log out still works until it expires,
a few minutes later. The command removes its own copy at once, so this matters only if the
token was copied somewhere else.

You log out of one host at a time: the one set with ^--host^, ^KOSLI_HOST^ or
^kosli config --host^.`

const logoutExample = `
# log out of Kosli
kosli logout

# log out of another Kosli host
kosli logout --host https://app.us.kosli.com
`

type logoutOptions struct{}

func newLogoutCmd() *cobra.Command {
	o := new(logoutOptions)
	return &cobra.Command{
		Use:     "logout",
		Short:   logoutShortDesc,
		Long:    logoutLongDesc,
		Example: logoutExample,
		// Hidden for as long as kosli login is.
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
		return fmt.Errorf("'kosli logout' logs out of one host at a time, and --host names %d. Run it once for each host, with --host", len(hosts))
	}
	host := login.HostKey(global.Host)
	if global.DryRun {
		logger.Info("This is a dry run: not logging out of %s", host)
		return nil
	}

	stored, err := login.Load(host)
	if errors.Is(err, login.ErrNotLoggedIn) {
		logger.Info("Not logged in to %s.", host)
		return nil
	}
	if err != nil {
		return err
	}

	logger.Debug("asking %s to revoke the login", host)
	if err := login.NewFlow(host, loginHTTPClient()).Revoke(ctx, stored); err != nil {
		return err
	}
	if err := login.Delete(host); err != nil {
		return fmt.Errorf("the login was revoked, but it could not be removed from the store: %w", err)
	}
	logger.Debug("the login for %s is no longer in the system credentials store", host)
	logger.Info("Logged out of %s.", host)
	return nil
}
