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
	"runtime"
	"strings"
	"time"

	"github.com/kosli-dev/cli/internal/login"
	"github.com/pkg/browser"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

const loginShortDesc = `Log in to Kosli from the command line.`

const loginLongDesc = loginShortDesc + `

The command opens a page on the Kosli host in your browser. Sign in to Kosli there if you
are not signed in, and approve the login: the browser is then sent back to a port of this
computer (^127.0.0.1^) that the command listens on until then, so there is nothing to
copy or type. The command gives up if you have not approved within five minutes.

That only works when the browser is on the computer the command runs on. With
^--device-code^ the command shows a one-time code and the address of a page on the Kosli
host instead. Open the page in a browser on any device, type the code into the page, and
approve the login. Only type a code that ^kosli auth login^ showed you yourself. At a terminal
the command offers to open the page for you; with ^--no-browser^ it uses a one-time code
and only prints the address.

The command uses a one-time code by itself where a browser on this computer would not do:
where there is no terminal, in an SSH session, on Linux with no display, and on a Kosli
host that does not offer the login through the browser alone. It says so when it does.

The command waits until you approve, and then keeps your login in the system credentials
store (Keychain on macOS, Credential Manager on Windows, the Secret Service on Linux) for
the host you logged in to. Nothing is kept if you refuse the login in the browser, the
wait or the code runs out, or you interrupt the command.

The login lasts 8 hours, or as long as ^--duration^ says, from 1 hour to 12 hours.
After that, log in again. Like any flag, ^--duration^ can also be set with an environment
variable, ^KOSLI_DURATION^, or as ^duration^ in the Kosli config file.

You log in to one host at a time: the one set with ^--host^, ^KOSLI_HOST^ or
^kosli config --host^.`

const loginExample = `
# log in to Kosli, in the browser on this computer
kosli auth login

# log in to another Kosli host
kosli auth login --host https://app.us.kosli.com

# log in with a one-time code, when your browser is on another computer
kosli auth login --device-code

# log in from a machine with no browser, such as one reached over SSH
kosli auth login --no-browser

# log in for two hours only
kosli auth login --duration 2h
`

const loginUseAnAPIToken = "use an API token instead (--api-token or KOSLI_API_TOKEN)"

// The edges of kosli auth login that reach outside the process. They are variables
// so that tests can stand in for the Kosli server, the browser, the terminal
// and the session the command runs in.
var (
	loginHTTPClient  = func() *http.Client { return kosliClient.HttpClient }
	loginOpenBrowser = openInBrowser
	loginIsTerminal  = isTerminal
	loginGetenv      = os.Getenv
	loginGOOS        = runtime.GOOS
	loginListen      = func(ctx context.Context, flow *login.Flow) (*login.Redirect, error) { return flow.Listen(ctx) }
	// loginRedirectWait is how long a login by redirect waits for the browser
	// to come back. The person may have to sign in to Kosli first.
	loginRedirectWait = 5 * time.Minute
)

// A login lasts loginDefaultDuration unless --duration says otherwise, within
// the limits the Kosli server holds a login to.
const (
	loginDefaultDuration  = 8 * time.Hour
	loginShortestDuration = time.Hour
	loginLongestDuration  = 12 * time.Hour
)

type loginOptions struct {
	noBrowser  bool
	deviceCode bool
	duration   time.Duration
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

	cmd.Flags().BoolVar(&o.deviceCode, "device-code", false, loginDeviceCodeFlag)
	cmd.Flags().BoolVar(&o.noBrowser, "no-browser", false, loginNoBrowserFlag)
	cmd.Flags().DurationVarP(&o.duration, "duration", "d", loginDefaultDuration, loginDurationFlag)

	return cmd
}

func (o *loginOptions) run(ctx context.Context, in io.Reader) error {
	if hosts := strings.Split(global.Host, ","); len(hosts) > 1 {
		return fmt.Errorf("'kosli auth login' logs in to one host at a time, and --host names %d. Run it once for each host, with --host", len(hosts))
	}
	// Checked here, as the server tells a login by redirect of a length it
	// refuses only in the browser.
	if o.duration < loginShortestDuration || o.duration > loginLongestDuration || o.duration%time.Second != 0 {
		return fmt.Errorf("--duration must be from 1h to 12h, in whole seconds: %s is not", o.duration)
	}
	host := login.HostKey(global.Host)
	if global.DryRun {
		logger.Info("This is a dry run: not logging in to %s", host)
		return nil
	}
	// Checked first, so that nobody confirms a login that cannot then be kept.
	if err := login.CheckStore(host); err != nil {
		return fmt.Errorf("%w. 'kosli auth login' keeps the login there; %s", err, loginUseAnAPIToken)
	}

	confirmed, err := o.confirm(ctx, login.NewFlow(host, loginHTTPClient()).Lasting(o.duration), host, in)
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

// confirm has the person confirm the login in the browser on this computer,
// or by a one-time code where that was asked for or a browser here would not
// do. A one-time code that was not asked for is explained in one line.
func (o *loginOptions) confirm(ctx context.Context, flow *login.Flow, host string, in io.Reader) (*login.Login, error) {
	remote := remoteSession(loginGOOS, loginGetenv)
	// Opening a browser where the session is remote would open it on a
	// machine the person is not sitting at.
	offerBrowser := !o.noBrowser && remote == "" && loginIsTerminal(in)
	withCode := func(why string) (*login.Login, error) {
		if why != "" {
			logger.Info("Logging in with a one-time code, as %s.", why)
		}
		return confirmWithCode(ctx, flow, host, in, offerBrowser)
	}
	switch {
	case o.deviceCode, o.noBrowser:
		return withCode("")
	case !loginIsTerminal(in):
		return withCode("there is no terminal here")
	case remote != "":
		return withCode(remote)
	}

	logger.Debug("asking %s where its authorize page is", host)
	redirect, err := loginListen(ctx, flow)
	var notOffered *login.RedirectNotOfferedError
	var noPort *login.ListenError
	switch {
	// Temporary: until every Kosli host offers the login by redirect, one
	// that does not is logged in to with a one-time code, and not refused.
	case errors.As(err, &notOffered):
		logger.Debug("%v: logging in with a one-time code", err)
		return withCode("")
	case errors.As(err, &noPort):
		logger.Debug("%v", err)
		return withCode("no port of this computer could be opened for your browser to come back to")
	case err != nil:
		return nil, loginNotStarted(err)
	}
	return confirmByRedirect(ctx, flow, host, redirect)
}

// remoteSession says why a browser opened on this computer would not be one
// the person can use, or is empty when nothing says so. It errs towards
// empty: a person wrongly sent to the browser is told how to ask for a
// one-time code, and one wrongly given a code has only more to type.
func remoteSession(goos string, getenv func(string) string) string {
	for _, name := range []string{"SSH_CONNECTION", "SSH_TTY", "SSH_CLIENT"} {
		if getenv(name) != "" {
			return "this is an SSH session"
		}
	}
	// macOS and Windows have a display without saying so in the environment.
	if goos == "linux" && getenv("DISPLAY") == "" && getenv("WAYLAND_DISPLAY") == "" {
		return "there is no display here to open a browser on"
	}
	return ""
}

// confirmWithCode has the person confirm the login by a one-time code, on a
// page that can be opened on any device.
func confirmWithCode(ctx context.Context, flow *login.Flow, host string, in io.Reader, offerBrowser bool) (*login.Login, error) {
	logger.Debug("asking %s for a one-time code", host)
	code, err := flow.Start(ctx)
	if err != nil {
		return nil, loginNotStarted(err)
	}

	logger.Info("First copy your one-time code: %s", code.UserCode)
	if !offerBrowser {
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

const loginUseADeviceCode = "run 'kosli auth login --device-code'"

// confirmByRedirect has the person confirm the login on a page that sends
// their browser back to redirect, a port of this computer, so there is no
// code to copy.
func confirmByRedirect(ctx context.Context, flow *login.Flow, host string, redirect *login.Redirect) (*login.Login, error) {
	logger.Debug("listening for the %s", redirect)

	logger.Info("Opening this address in your browser, to log in to %s:\n%s", host, redirect.AuthorizeURL)
	logger.Info("If no browser opens, open the address yourself in a browser on this computer.")
	logger.Info("If your browser is on another computer, stop this and %s.", loginUseADeviceCode)
	if err := loginOpenBrowser(redirect.AuthorizeURL); err != nil {
		logger.Debug("opening a browser failed: %v", err)
		logger.Info("Could not open a browser here. Open the address yourself in a browser on this computer, or stop this and %s.", loginUseADeviceCode)
	}
	logger.Info("\nWaiting for you to confirm...")

	confirmed, err := flow.Receive(ctx, redirect, loginRedirectWait)
	if errors.Is(err, login.ErrNoRedirect) {
		// A request the server will not redirect, for an address or a client
		// it does not accept, is answered in the browser alone and ends here
		// too, so the other way to log in is named.
		return nil, fmt.Errorf("%w: 'kosli auth login' waited %s. Nothing was stored. "+
			"Run it again, or %s to confirm with a one-time code instead", err, loginRedirectWait, loginUseADeviceCode)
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

// loginNotStarted words a failure to start a login.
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
		return fmt.Errorf("%w. Run 'kosli auth login' again for a new code", err)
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
