package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/kosli-dev/cli/internal/login"
	"github.com/pkg/browser"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

const loginShortDesc = `Log in to Kosli from the command line.`

const loginLongDesc = loginShortDesc + `

The command shows a one-time code and the address of a page on the Kosli host. Open the
page in a browser, sign in to Kosli if you are not signed in, type the code into the page,
and approve the login. Only type a code that ^kosli login^ showed you yourself. The
browser can be on any device: use ^--no-browser^, or run the command where there is no
terminal, and it only prints the address.

With ^--web^ there is no code to copy. The command opens a page on the Kosli host in your
browser, and once you approve the login there, the browser is sent back to a port of this
computer (^127.0.0.1^) that the command listens on until then. The browser must be on the
computer the command runs on, so it does not work over SSH. With ^--no-browser^ as well,
the command prints the page's address and leaves opening it to you. It gives up if you
have not approved within five minutes.

The command waits until you approve, and then keeps your login in the system credentials
store (Keychain on macOS, Credential Manager on Windows, the Secret Service on Linux) for
the host you logged in to. Nothing is kept if you refuse the login in the browser, the
code expires, or you interrupt the command.

You log in to one host at a time: the one set with ^--host^, ^KOSLI_HOST^ or
^kosli config --host^.`

const loginExample = `
# log in to Kosli
kosli login

# log in to another Kosli host
kosli login --host https://app.us.kosli.com

# log in with no code to copy, when your browser is on this computer
kosli login --web

# log in from a machine with no browser, such as one reached over SSH
kosli login --no-browser
`

const loginUseAnAPIToken = "use an API token instead (--api-token or KOSLI_API_TOKEN)"

// The edges of kosli login that reach outside the process. They are variables
// so that tests can stand in for the Kosli server, the browser and the
// terminal.
var (
	loginHTTPClient  = func() *http.Client { return kosliClient.HttpClient }
	loginOpenBrowser = openInBrowser
	loginIsTerminal  = isTerminal
	// loginRedirectWait is how long a login by redirect waits for the browser
	// to come back. The person may have to sign in to Kosli first.
	loginRedirectWait = 5 * time.Minute
)

type loginOptions struct {
	noBrowser bool
	web       bool
}

func newLoginCmd(out io.Writer) *cobra.Command {
	o := new(loginOptions)
	cmd := &cobra.Command{
		Use:     "login",
		Short:   loginShortDesc,
		Long:    loginLongDesc,
		Example: loginExample,
		// Hidden until short-lived tokens are announced. It has no
		// docgen.DocHiddenAnnotation, so no docs page is generated for it either.
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			return o.run(ctx, cmd.InOrStdin())
		},
	}

	cmd.Flags().BoolVar(&o.noBrowser, "no-browser", false, loginNoBrowserFlag)
	cmd.Flags().BoolVar(&o.web, "web", false, loginWebFlag)

	return cmd
}

func (o *loginOptions) run(ctx context.Context, in io.Reader) error {
	if hosts := strings.Split(global.Host, ","); len(hosts) > 1 {
		return fmt.Errorf("'kosli login' logs in to one host at a time, and --host names %d. Run it once for each host, with --host", len(hosts))
	}
	host := login.HostKey(global.Host)
	if global.DryRun {
		logger.Info("This is a dry run: not logging in to %s", host)
		return nil
	}
	// Checked first, so that nobody confirms a login that cannot then be kept.
	if err := login.CheckStore(host); err != nil {
		return fmt.Errorf("%w. 'kosli login' keeps the login there; %s", err, loginUseAnAPIToken)
	}

	flow := login.NewFlow(host, loginHTTPClient())
	confirm := o.confirmWithCode
	if o.web {
		confirm = o.confirmByRedirect
	}
	confirmed, err := confirm(ctx, flow, host, in)
	if err != nil {
		return err
	}
	if err := login.Replace(host, confirmed); err != nil {
		return fmt.Errorf("you confirmed the login, but it could not be kept: %w", err)
	}
	logger.Debug("the login for %s is in the system credentials store", host)

	if confirmed.LoginName == "" {
		logger.Info("Logged in to %s.", host)
	} else {
		logger.Info("Logged in as %s.", confirmed.LoginName)
	}
	return nil
}

// confirmWithCode has the person confirm the login by a one-time code, on a
// page that can be opened on any device.
func (o *loginOptions) confirmWithCode(ctx context.Context, flow *login.Flow, host string, in io.Reader) (*login.Login, error) {
	logger.Debug("asking %s for a one-time code", host)
	code, err := flow.Start(ctx)
	if err != nil {
		return nil, loginNotStarted(err)
	}

	logger.Info("First copy your one-time code: %s", code.UserCode)
	if o.noBrowser || !loginIsTerminal(in) {
		logger.Info("Then open %s in a browser on any device.", code.VerificationURI)
	} else {
		logger.Info("Press Enter to open %s in your browser, or open it yourself on any device.", code.VerificationURI)
		// Polling does not wait for Enter: the page may be opened on another
		// device, and then Enter is never pressed.
		go openBrowserOnEnter(in, code)
	}
	logger.Info("\nWaiting for you to confirm...")

	confirmed, err := flow.Wait(ctx, code)
	if err != nil {
		return nil, loginNotCompleted(err)
	}
	return confirmed, nil
}

// confirmByRedirect has the person confirm the login on a page that sends
// their browser back to a port of this computer, so there is no code to copy.
func (o *loginOptions) confirmByRedirect(ctx context.Context, flow *login.Flow, host string, _ io.Reader) (*login.Login, error) {
	logger.Debug("asking %s where its authorize page is", host)
	redirect, err := flow.Listen(ctx)
	var notOffered *login.RedirectNotOfferedError
	if errors.As(err, &notOffered) {
		return nil, fmt.Errorf("%w. Run 'kosli login' without --web to confirm with a one-time code instead", err)
	}
	if err != nil {
		return nil, err
	}
	logger.Debug("listening for the %s", redirect)

	if o.noBrowser {
		logger.Info("Open this address in a browser on this computer, to log in to %s:\n%s", host, redirect.AuthorizeURL)
	} else {
		logger.Info("Opening this address in your browser, to log in to %s:\n%s", host, redirect.AuthorizeURL)
		logger.Info("If no browser opens, open the address yourself in a browser on this computer.")
		if err := loginOpenBrowser(redirect.AuthorizeURL); err != nil {
			logger.Debug("opening a browser failed: %v", err)
			logger.Info("Could not open a browser here. Open the address yourself, in a browser on this computer.")
		}
	}
	logger.Info("\nWaiting for you to confirm...")

	confirmed, err := flow.Receive(ctx, redirect, loginRedirectWait)
	if errors.Is(err, login.ErrNoRedirect) {
		// A request the server will not redirect, for an address or a client
		// it does not accept, is answered in the browser alone and ends here
		// too, so the other way to log in is named.
		return nil, fmt.Errorf("%w: 'kosli login --web' waited %s. Nothing was stored. "+
			"Run it again, or run 'kosli login' to confirm with a one-time code instead", err, loginRedirectWait)
	}
	if err != nil {
		return nil, loginNotCompleted(err)
	}
	return confirmed, nil
}

// openBrowserOnEnter opens the login page once Enter is pressed. It returns
// without opening anything if stdin ends first.
func openBrowserOnEnter(in io.Reader, code *login.Code) {
	if _, err := bufio.NewReader(in).ReadString('\n'); err != nil {
		return
	}
	page := code.VerificationURIComplete
	if page == "" {
		page = code.VerificationURI
	}
	if err := loginOpenBrowser(page); err != nil {
		logger.Debug("opening a browser failed: %v", err)
		logger.Info("Could not open a browser here. Open %s in a browser on any device.", code.VerificationURI)
	}
}

// loginNotStarted words a failure to get a one-time code.
func loginNotStarted(err error) error {
	var notOffered *login.NotOfferedError
	if errors.As(err, &notOffered) {
		return fmt.Errorf("%w. Check --host, or use an API token (--api-token or KOSLI_API_TOKEN)", err)
	}
	return err
}

// loginNotCompleted words a login that got a code and then did not finish.
func loginNotCompleted(err error) error {
	if errors.Is(err, login.ErrExpired) {
		return fmt.Errorf("%w. Run 'kosli login' again for a new code", err)
	}
	return fmt.Errorf("%w. Nothing was stored", err)
}

func isTerminal(in io.Reader) bool {
	file, ok := in.(*os.File)
	return ok && term.IsTerminal(int(file.Fd()))
}

func openInBrowser(address string) error {
	// The opener's own output (xdg-open's complaints, for one) would land in
	// the middle of the prompt, and what to do instead is said there anyway.
	browser.Stdout = io.Discard
	browser.Stderr = io.Discard
	return browser.OpenURL(address)
}
