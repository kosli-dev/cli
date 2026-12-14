package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kosli-dev/cli/internal/login"
	"github.com/spf13/cobra"
)

const whoamiShortDesc = `Show who you are logged in to Kosli as.`

const whoamiLongDesc = whoamiShortDesc + `

The command shows the login that ^kosli auth login^ stored for the host: who it acts as, and when
it ends. A login lasts a fixed time from when you logged in, however often it is refreshed;
after it ends, run ^kosli auth login^ again.

It reads the login from the system credentials store and asks the host nothing. It never
shows a token.

When an API token is set, with ^--api-token^, ^KOSLI_API_TOKEN^ or ^kosli config^, commands
use the API token and not the login, and the command says so.

It shows the login to one host at a time: the one set with ^--host^, ^KOSLI_HOST^ or
^kosli config --host^.`

const whoamiExample = `
# show who you are logged in to Kosli as
kosli auth whoami

# show who you are logged in to another Kosli host as
kosli auth whoami --host https://app.us.kosli.com
`

const whoamiTimeLayout = "2006-01-02 15:04 MST"

type whoamiOptions struct {
	now func() time.Time
}

func newWhoamiCmd() *cobra.Command {
	o := &whoamiOptions{now: time.Now}
	return &cobra.Command{
		Use:     "whoami",
		Short:   whoamiShortDesc,
		Long:    whoamiLongDesc,
		Example: whoamiExample,
		// Hidden for as long as kosli auth login is.
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return o.run()
		},
	}
}

func (o *whoamiOptions) run() error {
	if hosts := strings.Split(global.Host, ","); len(hosts) > 1 {
		return fmt.Errorf("'kosli auth whoami' shows the login to one host at a time, and --host names %d. Run it once for each host, with --host", len(hosts))
	}
	host := login.HostKey(global.Host)

	stored, err := login.Load(host)
	if errors.Is(err, login.ErrNotLoggedIn) {
		return fmt.Errorf("not logged in to %s. Run `%s`", host, loginCommand(host))
	}
	if err != nil {
		return err
	}
	now := o.now()
	if !stored.EndsAt.IsZero() && !now.Before(stored.EndsAt) {
		return loginExpiredError(host)
	}

	if stored.LoginName == "" {
		logger.Info("Logged in to %s.", host)
	} else {
		logger.Info("Logged in to %s as %s.", host, stored.LoginName)
	}
	if stored.EndsAt.IsZero() {
		logger.Info("When the login ends is not known yet: the host says so when the login is next refreshed.")
	} else {
		logger.Info("The login ends at %s, in %s.", stored.EndsAt.Local().Format(whoamiTimeLayout), timeLeft(stored.EndsAt.Sub(now)))
	}
	if global.ApiToken != "" {
		logger.Info("An API token is set, so commands use it and not this login.")
	}
	return nil
}

// timeLeft is left in hours and minutes, rounded down so that a login is
// never said to last longer than it does.
func timeLeft(left time.Duration) string {
	if left < time.Minute {
		return "less than a minute"
	}
	minutes := int(left / time.Minute)
	return fmt.Sprintf("%dh%02dm", minutes/60, minutes%60)
}
