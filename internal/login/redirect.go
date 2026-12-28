package login

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sync/atomic"
	"time"

	"golang.org/x/oauth2"
)

// redirectPath is the path of the redirect address. The Kosli server takes a
// path of unreserved characters, and no query.
const redirectPath = "/callback"

// Redirect is a login by redirect that is waiting for the browser: the OAuth
// 2.0 authorization code grant with PKCE (RFC 6749 section 4.1, RFC 7636),
// with a port of this computer as the address the browser is sent back to.
type Redirect struct {
	// AuthorizeURL is the page to open in a browser on this computer.
	AuthorizeURL string

	listener net.Listener
	config   oauth2.Config
	state    string
	// verifier proves at the swap that the code was issued to this login. It
	// is unexported so that nothing outside the flow can print it.
	verifier string
}

// String leaves the verifier out, so a Redirect is safe to log.
func (r *Redirect) String() string {
	return "redirect to " + r.config.RedirectURL
}

// Close stops listening for the browser. Receive closes the Redirect itself:
// Close is for a login that is given up before Receive is called.
func (r *Redirect) Close() error {
	return r.listener.Close()
}

// listenLocal opens a free port that only this computer can reach. It is a
// variable so that a test can have it fail.
var listenLocal = func() (net.Listener, error) {
	// Not "localhost", which may resolve to an address other machines reach.
	return net.Listen("tcp4", "127.0.0.1:0")
}

// ListenError reports that no port of this computer could be opened for the
// browser to be sent back to. Nothing has been asked of the person yet.
type ListenError struct {
	Err error
}

func (e *ListenError) Error() string {
	return fmt.Sprintf("could not listen on a port of this computer for the browser to come back to: %v", e.Err)
}

func (e *ListenError) Unwrap() error { return e.Err }

// Listen finds the server's authorize page and starts listening, on a free
// port of 127.0.0.1, for the browser to be sent back from it.
func (f *Flow) Listen(ctx context.Context) (*Redirect, error) {
	// Cached metadata makes no request for a cancelled context to fail.
	if ctx.Err() != nil {
		return nil, ErrCancelled
	}
	page, err := f.authorizePage(ctx)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ErrCancelled
	}
	listener, err := listenLocal()
	if err != nil {
		return nil, &ListenError{Err: err}
	}
	config := f.config
	config.Endpoint.AuthURL = page
	config.RedirectURL = "http://" + listener.Addr().String() + redirectPath
	redirect := &Redirect{
		listener: listener,
		config:   config,
		state:    rand.Text(),
		verifier: oauth2.GenerateVerifier(),
	}
	asked := append(f.lengthAsked(), oauth2.S256ChallengeOption(redirect.verifier))
	redirect.AuthorizeURL = config.AuthCodeURL(redirect.state, asked...)
	return redirect, nil
}

// authorizePage is the address of the server's authorize page, as its
// metadata gives it.
func (f *Flow) authorizePage(ctx context.Context) (string, error) {
	metadata, err := f.metadata(ctx)
	if errors.Is(err, errNoMetadata) {
		return "", &RedirectNotOfferedError{Host: f.host}
	}
	if err != nil {
		return "", err
	}
	// The person signs in on this page, and its address is handed to the
	// operating system to open, so it is the host's own or it is not opened.
	page, err := f.ownEndpoint(metadata.AuthorizationEndpoint)
	var notOffered *NotOfferedError
	if errors.As(err, &notOffered) && notOffered.Elsewhere == "" {
		return "", &RedirectNotOfferedError{Host: f.host}
	}
	if err != nil {
		return "", err
	}
	if !slices.Contains(metadata.ChallengeMethods, "S256") {
		return "", &RedirectNotOfferedError{Host: f.host}
	}
	return page, nil
}

// RedirectNotOfferedError reports a server that has no login by redirect: its
// metadata names no authorize page that takes an S256 challenge, or it has no
// metadata.
type RedirectNotOfferedError struct {
	Host string
}

func (e *RedirectNotOfferedError) Error() string {
	return fmt.Sprintf("%s does not offer a login by redirect from the browser", e.Host)
}

// ErrNoRedirect reports that the browser was not sent back in the time allowed.
var ErrNoRedirect = errors.New("the browser did not come back with a login in time")

// ErrStateMismatch is ErrNoRedirect for a wait in which the browser was sent
// to the port with a state other than the one this login gave the authorize
// page. Such a request is refused and brings nothing, so it does not end the
// wait: this is what the wait ends with when no other redirect followed.
var ErrStateMismatch = fmt.Errorf("%w, and a redirect with a 'state' that is not this login's was refused", ErrNoRedirect)

// received is how a login by redirect ended.
type received struct {
	login *Login
	err   error
}

// Receive waits for the browser to be sent back to redirect, and swaps the
// code it brings for the login. It gives up when timeout has passed or ctx is
// cancelled. However it ends, the port is closed when it returns.
func (f *Flow) Receive(ctx context.Context, redirect *Redirect, timeout time.Duration) (*Login, error) {
	waiting, done := context.WithTimeout(ctx, timeout)
	defer done()
	ended := make(chan received, 1)
	var taken, wrongState atomic.Bool
	server := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		// The redirect is a short address. Any page open in the browser can
		// send requests here, and none of them needs more.
		MaxHeaderBytes: 16 << 10,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if status := redirect.strayStatus(r); status != 0 {
				http.Error(w, http.StatusText(status), status)
				return
			}
			// The state is what ties a redirect to the page this login
			// opened. A request with another did not come from that page,
			// so it must not be able to end the login, or to cost more
			// than this comparison: one flag is all that is kept of it.
			if !redirect.hasState(r.URL.Query().Get("state")) {
				wrongState.Store(true)
				http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
				return
			}
			// One redirect is answered. A second, which a reloaded tab
			// sends, would find its code already spent.
			if !taken.CompareAndSwap(false, true) {
				http.Error(w, http.StatusText(http.StatusGone), http.StatusGone)
				return
			}
			login, err := f.answer(waiting, redirect, r.URL.Query())
			if err != nil {
				showPage(w, notLoggedInPage)
			} else {
				showPage(w, loggedInPage)
			}
			ended <- received{login: login, err: err}
		}),
	}
	// The server closes the port only once it is serving, which it may not
	// yet be when the wait ends at once.
	defer func() { _ = redirect.Close() }()
	defer stop(ctx, server)
	go func() { _ = server.Serve(redirect.listener) }()

	select {
	case outcome := <-ended:
		// A swap that was cut short fails with whatever the transport makes
		// of it: what ended the login is that the wait did.
		if outcome.err != nil && waiting.Err() != nil {
			return nil, gaveUp(ctx, wrongState.Load())
		}
		return outcome.login, outcome.err
	case <-waiting.Done():
		return nil, gaveUp(ctx, wrongState.Load())
	}
}

// gaveUp is why a wait for the browser ended with no redirect answered: ctx,
// the caller's, was cancelled, or else the time allowed ran out, with or
// without a redirect that was refused for its state.
func gaveUp(ctx context.Context, wrongState bool) error {
	switch {
	case ctx.Err() != nil:
		return ErrCancelled
	case wrongState:
		return ErrStateMismatch
	}
	return ErrNoRedirect
}

// hasState reports whether state is the one this login gave the authorize
// page, in time that does not depend on how much of it is right.
func (r *Redirect) hasState(state string) bool {
	return subtle.ConstantTimeCompare([]byte(state), []byte(r.state)) == 1
}

// strayStatus is the HTTP status for a request that is not the redirect, or
// zero for one that is. A stray request does not end the login: a browser
// asks for a favicon of its own accord, and any page open in it can send a
// request to a port of this computer.
func (r *Redirect) strayStatus(request *http.Request) int {
	query := request.URL.Query()
	switch {
	// A name that another site made resolve to 127.0.0.1 is not this address.
	case request.Host != r.listener.Addr().String(), request.URL.Path != redirectPath:
		return http.StatusNotFound
	case request.Method != http.MethodGet:
		return http.StatusMethodNotAllowed
	case !query.Has("code") && !query.Has("error"):
		return http.StatusBadRequest
	}
	return 0
}

// answer is the login the redirect's query brings, or why it brings none.
func (f *Flow) answer(ctx context.Context, redirect *Redirect, query url.Values) (*Login, error) {
	if query.Has("error") {
		return nil, f.refusal(query)
	}
	if query.Get("code") == "" {
		return nil, &RefusedError{Host: f.host}
	}
	return f.swap(ctx, redirect, query.Get("code"))
}

// refusal is the error for a redirect that brings an error in place of a
// code, as RFC 6749 section 4.1.2.1 has a server send one.
func (f *Flow) refusal(query url.Values) error {
	code := query.Get("error")
	if code == "access_denied" {
		return ErrDenied
	}
	// The query comes through the browser and is printed, so the code and the
	// description are kept only when they are what a server would send.
	if !isErrorCode(code) {
		return &RefusedError{Host: f.host}
	}
	return &RefusedError{Host: f.host, Code: code, Description: printableName(query.Get("error_description"))}
}

// isErrorCode reports whether code has the form of an OAuth error code, such
// as invalid_request.
func isErrorCode(code string) bool {
	if code == "" || len(code) > 64 {
		return false
	}
	for _, char := range code {
		if (char < 'a' || char > 'z') && (char < '0' || char > '9') && char != '_' {
			return false
		}
	}
	return true
}

// swap exchanges the code a redirect brought, with the verifier, for the login.
func (f *Flow) swap(ctx context.Context, redirect *Redirect, code string) (*Login, error) {
	token, err := redirect.config.Exchange(f.withClient(ctx), code, oauth2.VerifierOption(redirect.verifier))
	if err != nil {
		return nil, f.swapError(err)
	}
	return newLogin(token), nil
}

func (f *Flow) swapError(err error) error {
	var retrieve *oauth2.RetrieveError
	if errors.As(err, &retrieve) {
		return f.refused(retrieve)
	}
	if transport := f.transportError(err); transport != nil {
		return transport
	}
	return &RefusedError{Host: f.host}
}

// stop closes the port once the browser has its answer, without waiting long
// for a browser that does not read it. The browser gets its answer after an
// interrupt too, so cancelling ctx does not cut the wait short.
func stop(ctx context.Context, server *http.Server) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		_ = server.Close()
	}
}

const (
	loggedInPage    = "You are logged in to the Kosli CLI. You can close this tab and go back to your terminal."
	notLoggedInPage = "The login did not complete. You can close this tab: your terminal says why."
)

// showPage answers the browser with message. The page is fixed text: nothing
// the browser sent is put on it.
func showPage(w http.ResponseWriter, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	// The address that was asked for holds the code.
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Connection", "close")
	_, _ = io.WriteString(w, `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>Kosli CLI</title></head>
<body style="font-family: sans-serif; margin: 4em auto; max-width: 30em; text-align: center">
<h1>Kosli CLI</h1>
<p>`+message+`</p>
</body>
</html>
`)
}
