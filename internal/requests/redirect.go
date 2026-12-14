package requests

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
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
	return strings.ToLower(address.Scheme) + "://" + strings.ToLower(address.Hostname()) + ":" + effectivePort(address)
}

// CheckSameOriginRedirect is an http.Client CheckRedirect that follows a
// redirect only to the origin of the first request.
func CheckSameOriginRedirect(req *http.Request, via []*http.Request) error {
	if from, to := via[0].URL, req.URL; Origin(from) != Origin(to) {
		return &CrossOriginRedirectError{From: from.Scheme + "://" + from.Host, To: to.Scheme + "://" + to.Host}
	}
	return checkRedirectCount(via)
}

// checkMarkedRedirect holds a request marked by SameOriginRedirects to its
// origin, and leaves every other request to the limit it had before.
func checkMarkedRedirect(req *http.Request, via []*http.Request) error {
	if marked, _ := req.Context().Value(sameOriginRedirectsKey{}).(bool); marked {
		return CheckSameOriginRedirect(req, via)
	}
	return checkRedirectCount(via)
}

func checkRedirectCount(via []*http.Request) error {
	if len(via) >= maxRedirects {
		// Worded as net/http words it, which retryablehttp matches to not retry.
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	return nil
}

func isCrossOriginRedirectError(err error) bool {
	var refused *CrossOriginRedirectError
	return errors.As(err, &refused)
}
