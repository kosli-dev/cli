package requests

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// maxRedirects is the limit net/http holds a client with no redirect policy to.
const maxRedirects = 10

type sameOriginRedirectsKey struct{}

// SameOriginRedirects marks ctx so that a request made with it by a client
// from NewKosliClient is followed only to its own origin. A redirect that
// keeps the method (307, 308) is sent the request's body again, so a request
// whose body is a secret must not be followed to anywhere its sender did not
// name.
func SameOriginRedirects(ctx context.Context) context.Context {
	return context.WithValue(ctx, sameOriginRedirectsKey{}, true)
}

// CrossOriginRedirectError reports a redirect that was not followed because it
// leads away from the origin first asked. From and To are a scheme and a
// host as the addresses wrote them, with no path or query, which may carry a
// secret.
type CrossOriginRedirectError struct {
	From string
	To   string
}

func (e *CrossOriginRedirectError) Error() string {
	return fmt.Sprintf("redirect from %s to %s was not followed, as it is another address", e.From, e.To)
}

// Origin is the scheme, host name and port of address, in one form however
// they were written: lower case, and with the scheme's port when none is given.
func Origin(address *url.URL) string {
	return strings.ToLower(address.Scheme) + "://" + LowerHost(address.Hostname()) + ":" + effectivePort(address)
}

// LowerHost lowercases the ASCII letters of host and nothing else. Unicode
// lowercasing turns a capital dotted I into i, and so would call two hosts the
// same that Go connects to apart.
func LowerHost(host string) string {
	lower := []byte(host)
	for i, b := range lower {
		if 'A' <= b && b <= 'Z' {
			lower[i] = b + ('a' - 'A')
		}
	}
	return string(lower)
}

// CheckSameOriginRedirect is an http.Client CheckRedirect that follows a
// redirect only to the origin of the first request.
func CheckSameOriginRedirect(req *http.Request, via []*http.Request) error {
	if from, to := via[0].URL, req.URL; Origin(from) != Origin(to) {
		return crossOrigin(from, to)
	}
	return checkRedirectCount(via)
}

func crossOrigin(from, to *url.URL) error {
	return &CrossOriginRedirectError{From: schemeAndHost(from), To: schemeAndHost(to)}
}

func schemeAndHost(address *url.URL) string {
	return address.Scheme + "://" + address.Host
}

// RedirectedWithoutCredentialsError reports a request sent with credentials
// that a redirect took to another address, which it was then sent on from
// without them, and was answered 401. Renewing the credentials would not help,
// as they are not sent there. From and To are written as in
// CrossOriginRedirectError, To being the first other address.
type RedirectedWithoutCredentialsError struct {
	From string
	To   string
}

func (e *RedirectedWithoutCredentialsError) Error() string {
	return fmt.Sprintf("redirect from %s to %s was followed without your credentials, as it is another address, and was refused with %s",
		e.From, e.To, HTTPStatus(http.StatusUnauthorized))
}

// refusedElsewhere is the error of a 401 to a request sent with
// credentials whose last hop no longer carried them, or nil.
func refusedElsewhere(sent *http.Request, resp *http.Response) error {
	if resp.StatusCode != http.StatusUnauthorized || sent.Header.Get("Authorization") == "" || resp.Request == nil || resp.Request.Header.Get("Authorization") == sent.Header.Get("Authorization") {
		return nil
	}
	to := resp.Request.URL
	for hop := resp.Request; hop.Response != nil && hop.Response.Request != nil; hop = hop.Response.Request {
		if Origin(hop.URL) != Origin(sent.URL) {
			to = hop.URL
		}
	}
	return &RedirectedWithoutCredentialsError{From: schemeAndHost(sent.URL), To: schemeAndHost(to)}
}

// CheckCredentialRedirect is an http.Client CheckRedirect for a client that
// sends a third party's credentials. net/http drops only the credential
// headers it knows, and only those set on the request, so one its transport
// adds, or one of a vendor's own, would follow a redirect to any host.
//
// A host asked over plain http may still redirect to https on itself, as many
// do, since that exposes the credentials no further.
func CheckCredentialRedirect(req *http.Request, via []*http.Request) error {
	if isHTTPSUpgrade(via[0].URL, req.URL) {
		return checkRedirectCount(via)
	}
	err := CheckSameOriginRedirect(req, via)
	// Setting the base URL to plain http would send the credentials in clear text.
	downgrade := via[0].URL.Scheme == "https" && req.URL.Scheme == "http"
	if IsCrossOriginRedirectError(err) && !downgrade {
		return fmt.Errorf("%w. If %s is the right address, set the base URL to it", err, schemeAndHost(req.URL))
	}
	return err
}

// isHTTPSUpgrade reports whether to is the host of from, moved from http to
// https with both on their scheme's own port.
func isHTTPSUpgrade(from, to *url.URL) bool {
	host := LowerHost(from.Hostname())
	return Origin(from) == "http://"+host+":80" && Origin(to) == "https://"+host+":443"
}

// checkMarkedRedirect holds a request marked by SameOriginRedirects to its
// origin. Any other request is never followed from https onto plain http, and
// carries no Authorization header from the first hop that leaves its origin on.
func checkMarkedRedirect(req *http.Request, via []*http.Request) error {
	if marked, _ := req.Context().Value(sameOriginRedirectsKey{}).(bool); marked {
		return CheckSameOriginRedirect(req, via)
	}
	if leftOrigin(req, via) {
		if from, to := via[0].URL, req.URL; strings.EqualFold(from.Scheme, "https") && !strings.EqualFold(to.Scheme, "https") {
			return crossOrigin(from, to)
		}
		req.Header.Del("Authorization")
	}
	return checkRedirectCount(via)
}

// leftOrigin reports whether this hop, or any before it, is on another origin
// than the first request. Go copies the first request's headers onto every
// hop, so a hop that leads back to the origin must still be told apart.
func leftOrigin(req *http.Request, via []*http.Request) bool {
	origin := Origin(via[0].URL)
	return Origin(req.URL) != origin || slices.ContainsFunc(via[1:], func(hop *http.Request) bool {
		return Origin(hop.URL) != origin
	})
}

func checkRedirectCount(via []*http.Request) error {
	if len(via) >= maxRedirects {
		// Worded as net/http words it, which retryablehttp matches to not retry.
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	return nil
}

// IsCrossOriginRedirectError reports whether err is a redirect refused for
// leading to another origin, which a retry would only meet again.
func IsCrossOriginRedirectError(err error) bool {
	var refused *CrossOriginRedirectError
	return errors.As(err, &refused)
}
