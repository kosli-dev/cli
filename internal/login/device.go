// Package login signs a person in to a Kosli server with the OAuth 2.0 device
// authorization grant (RFC 8628), or with the authorization code grant and a
// redirect to a port of this computer (RFC 6749 section 4.1, RFC 7636), and
// keeps the result in the system credentials store.
package login

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kosli-dev/cli/internal/requests"
	"golang.org/x/oauth2"
)

// ClientID is the public OAuth client the Kosli server knows the CLI by. It
// has no secret.
const ClientID = "kosli-cli"

var (
	// ErrDenied reports that the person refused the login in the browser.
	ErrDenied = errors.New("the login was denied in the browser")
	// ErrExpired reports that the one-time code ran out before it was confirmed.
	ErrExpired = errors.New("the one-time code expired before the login was confirmed")
	// ErrCancelled reports that the wait was interrupted on this side.
	ErrCancelled = errors.New("the login was cancelled")
)

// NotOfferedError reports a server that has no device login: its metadata
// names no device authorization endpoint of its own, or its answer there was
// not a device authorization. Status is the HTTP status of that answer, or
// zero when the status was a success with a body that is not one.
type NotOfferedError struct {
	Host   string
	Status int
	// Elsewhere is the address the server's metadata names for a login when
	// that is not the server's own. Nothing is asked of it.
	Elsewhere string
}

func (e *NotOfferedError) Error() string {
	if e.Elsewhere != "" {
		return fmt.Sprintf("%s does not offer 'kosli auth login' itself: its metadata sends a login to %s, which is another address", e.Host, e.Elsewhere)
	}
	return fmt.Sprintf("%s does not offer 'kosli auth login'", e.Host)
}

// UnreachableError reports that no answer came back from the server.
type UnreachableError struct {
	Host string
	Err  error
}

func (e *UnreachableError) Error() string {
	return fmt.Sprintf("could not reach %s: %v", e.Host, e.Err)
}

func (e *UnreachableError) Unwrap() error { return e.Err }

// RefusedError reports an answer that ended the login for a reason other than
// the person denying it or the code expiring. It carries the OAuth error code
// and description when the server gave them, and never the answer's body,
// which may repeat what the CLI sent.
type RefusedError struct {
	Host        string
	Status      int
	Code        string
	Description string
}

func (e *RefusedError) Error() string {
	reason := "it gave an answer that is not a login"
	switch {
	case e.Code != "" && e.Description != "":
		reason = fmt.Sprintf("%s (%s)", e.Code, e.Description)
	case e.Code != "":
		reason = e.Code
	case e.Status != 0:
		reason = strings.TrimSpace(fmt.Sprintf("HTTP %d %s", e.Status, http.StatusText(e.Status)))
	}
	return fmt.Sprintf("%s refused the login: %s", e.Host, reason)
}

// Code is what a person needs to confirm a login in a browser.
type Code struct {
	// UserCode is the short code to check, or type, on the page.
	UserCode string
	// VerificationURI is the page to open.
	VerificationURI string
	// VerificationURIComplete is the same page with the code filled in. It is
	// empty when the server did not give one.
	VerificationURIComplete string

	// device holds the device code, which is as good as the login until it is
	// confirmed. It is unexported so that nothing outside the flow can print it.
	device *oauth2.DeviceAuthResponse
}

// String leaves the device code out, so a Code is safe to log.
func (c *Code) String() string {
	return fmt.Sprintf("code %s at %s", c.UserCode, c.VerificationURI)
}

// Login is a confirmed login, and the JSON shape it is stored in.
type Login struct {
	// AccessToken is the bearer token for API requests. It is opaque to the CLI.
	AccessToken string `json:"access_token"`
	// ExpiresAt is when the access token stops working, in UTC. It is the zero
	// time when the server gave no lifetime.
	ExpiresAt time.Time `json:"expires_at"`
	// RefreshToken buys a new access token until the login itself ends.
	RefreshToken string `json:"refresh_token"`
	// LoginName is who logged in, as the server names them. It is for display,
	// and is empty when the server gave no name that is safe to print.
	LoginName string `json:"login_name"`
	// EndsAt is when the login itself ends and can no longer be refreshed, in
	// UTC. It is the zero time when the server has not said.
	EndsAt time.Time `json:"ends_at,omitzero"`
}

// Flow is one host's login grants: the device authorization grant, the
// authorization code grant, and the refresh of the login either gives.
type Flow struct {
	host   string
	client *http.Client
	config oauth2.Config
	// lasting is how long the login is asked to last. Zero asks for no
	// length, and the server then gives the login its usual one.
	lasting time.Duration

	discovering sync.Mutex
	// discovered is the server's metadata once it has been read, and
	// discoveredNone says that the server answered and has none.
	discovered     *serverMetadata
	discoveredNone bool
}

// NewFlow returns the login flow for the Kosli server at host, a URL such as
// https://app.kosli.com. Every request is made with a copy of client that
// names the CLI and its platform in the User-Agent header.
func NewFlow(host string, client *http.Client) *Flow {
	base := strings.TrimRight(host, "/")
	return &Flow{
		host:   base,
		client: heldToOrigin(withUserAgent(client)),
		config: oauth2.Config{
			ClientID: ClientID,
			Endpoint: oauth2.Endpoint{
				TokenURL:  base + "/oauth/token",
				AuthStyle: oauth2.AuthStyleInParams,
			},
		},
	}
}

// Lasting has the flow ask the server for a login that lasts d, where the
// server would otherwise give it the usual length. It returns the flow.
func (f *Flow) Lasting(d time.Duration) *Flow {
	f.lasting = d
	return f
}

// lengthAsked is the request parameter that asks the server how long the
// login should last, in whole seconds, or nothing when no length is asked for.
func (f *Flow) lengthAsked() []oauth2.AuthCodeOption {
	if f.lasting <= 0 {
		return nil
	}
	seconds := strconv.FormatInt(int64(f.lasting/time.Second), 10)
	return []oauth2.AuthCodeOption{oauth2.SetAuthURLParam("duration_seconds", seconds)}
}

// Start asks the server for a one-time code, at the device authorization
// endpoint its metadata names.
func (f *Flow) Start(ctx context.Context) (*Code, error) {
	endpoint, err := f.deviceEndpoint(ctx)
	if err != nil {
		return nil, err
	}
	config := f.config
	config.Endpoint.DeviceAuthURL = endpoint
	device, err := config.DeviceAuth(f.withClient(ctx), f.lengthAsked()...)
	if err != nil {
		return nil, f.startError(ctx, err)
	}
	if device.DeviceCode == "" || !isUserCode(device.UserCode) || !f.isPageAddress(device.VerificationURI) {
		return nil, &NotOfferedError{Host: f.host}
	}
	if device.VerificationURIComplete != "" && !f.isPageAddress(device.VerificationURIComplete) {
		return nil, &NotOfferedError{Host: f.host}
	}
	return &Code{
		UserCode:                device.UserCode,
		VerificationURI:         device.VerificationURI,
		VerificationURIComplete: device.VerificationURIComplete,
		device:                  device,
	}, nil
}

// Wait polls the server until the person confirms or denies code in a browser,
// the code expires, or ctx is cancelled. It polls no more often than the
// server asked, and five seconds less often each time the server says to slow
// down.
func (f *Flow) Wait(ctx context.Context, code *Code) (*Login, error) {
	token, err := f.config.DeviceAccessToken(f.withClient(ctx), code.device)
	if err != nil {
		return nil, f.waitError(ctx, err)
	}
	return newLogin(token), nil
}

// newLogin is the login a token response begins.
func newLogin(token *oauth2.Token) *Login {
	return &Login{
		AccessToken:  token.AccessToken,
		ExpiresAt:    token.Expiry.UTC(),
		RefreshToken: token.RefreshToken,
		LoginName:    loginNameOf(token),
		EndsAt:       loginEnd(token),
	}
}

// loginNameOf is who the server says logged in with token, or empty when it
// does not say or names them in a way that is not safe to print.
func loginNameOf(token *oauth2.Token) string {
	name, _ := token.Extra("login_name").(string)
	return printableName(name)
}

// loginEnd is when the server says the login of token ends, or the zero time
// when it does not say.
func loginEnd(token *oauth2.Token) time.Time {
	seconds, ok := token.Extra("refresh_token_expires_in").(float64)
	if !ok || seconds <= 0 {
		return time.Time{}
	}
	return time.Now().Add(time.Duration(seconds) * time.Second).UTC()
}

func (f *Flow) withClient(ctx context.Context) context.Context {
	return context.WithValue(ctx, oauth2.HTTPClient, f.client)
}

func (f *Flow) startError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ErrCancelled
	}
	var retrieve *oauth2.RetrieveError
	if errors.As(err, &retrieve) {
		if retrieve.ErrorCode == "" {
			return &NotOfferedError{Host: f.host, Status: statusOf(retrieve)}
		}
		return f.refused(retrieve)
	}
	if transport := f.transportError(err); transport != nil {
		return transport
	}
	// What is left is a success whose body is not JSON: a web page, as a
	// server without the endpoint gives after redirecting to its sign-in page.
	return &NotOfferedError{Host: f.host}
}

func (f *Flow) waitError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ErrCancelled
	}
	// The library gives up when the code's lifetime has passed, by a deadline
	// of its own on the context it polls with.
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrExpired
	}
	var retrieve *oauth2.RetrieveError
	if errors.As(err, &retrieve) {
		switch retrieve.ErrorCode {
		case "access_denied":
			return ErrDenied
		case "expired_token":
			return ErrExpired
		}
		return f.refused(retrieve)
	}
	if transport := f.transportError(err); transport != nil {
		return transport
	}
	return &RefusedError{Host: f.host}
}

// transportError is the error for a request that got no answer to read, or
// whose answer was to go to another address, or nil when err is neither. A
// server that kept answering with an error until the client gave up was
// reached, so it is reported as refusing.
func (f *Flow) transportError(err error) error {
	var elsewhere *requests.CrossOriginRedirectError
	if errors.As(err, &elsewhere) {
		return &SentElsewhereError{Host: f.host, Elsewhere: printableName(elsewhere.To)}
	}
	var gaveUp *requests.GaveUpError
	if errors.As(err, &gaveUp) && gaveUp.Status != 0 {
		return &RefusedError{Host: f.host, Status: gaveUp.Status}
	}
	var transport *url.Error
	if errors.As(err, &transport) {
		return &UnreachableError{Host: f.host, Err: err}
	}
	return nil
}

func (f *Flow) refused(retrieve *oauth2.RetrieveError) *RefusedError {
	return &RefusedError{
		Host:        f.host,
		Status:      statusOf(retrieve),
		Code:        retrieve.ErrorCode,
		Description: retrieve.ErrorDescription,
	}
}

// isPageAddress reports whether address is one a browser can be sent to. The
// page's address is handed to the operating system to open, and what answered
// may not be a Kosli server, so nothing but https is accepted, and http only
// when the host itself is reached over http, as a local server is: a person
// who reached Kosli over https is not to be sent to sign in over plain http.
func (f *Flow) isPageAddress(address string) bool {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Host == "" {
		return false
	}
	return parsed.Scheme == "https" || (parsed.Scheme == "http" && f.overHTTP())
}

func (f *Flow) overHTTP() bool {
	host, err := url.Parse(f.host)
	return err == nil && host.Scheme == "http"
}

// isUserCode reports whether code is one to print: Kosli's codes are upper
// case letters and digits in hyphenated groups, and anything else, a control
// sequence above all, did not come from Kosli.
func isUserCode(code string) bool {
	if code == "" {
		return false
	}
	for _, char := range code {
		if (char < 'A' || char > 'Z') && (char < '0' || char > '9') && char != '-' {
			return false
		}
	}
	return true
}

// maxLoginNameLength is the most runes a login name to print may have. Kosli's
// login names are user names and email addresses, far shorter than this.
const maxLoginNameLength = 256

// printableName is name when it is one to print, and empty when it is not.
// A login name may come from a server that is not Kosli's, or from a stored
// entry that was changed, so a name with a control character or any other
// rune a terminal does not simply show, a control sequence above all, is
// dropped, as is one that is not UTF-8, blank, or too long to be a login name.
func printableName(name string) string {
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxLoginNameLength || strings.TrimSpace(name) == "" {
		return ""
	}
	for _, char := range name {
		if !unicode.IsPrint(char) && !isPrintableSpaceOrJoiner(char) {
			return ""
		}
	}
	return name
}

// isPrintableSpaceOrJoiner reports whether char is one of the few runes that
// unicode.IsPrint refuses and a name may still hold: the space, and the
// zero-width joiner and non-joiner, which shape emoji sequences and Persian
// and Indic names. The other format characters, direction controls among
// them, stay refused.
func isPrintableSpaceOrJoiner(char rune) bool {
	return char == ' ' || char == '‌' || char == '‍'
}

func statusOf(retrieve *oauth2.RetrieveError) int {
	if retrieve.Response == nil {
		return 0
	}
	return retrieve.Response.StatusCode
}
