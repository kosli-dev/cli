package login

import (
	"fmt"
	"net/http"

	"github.com/kosli-dev/cli/internal/requests"
)

// SentElsewhereError reports that the server answered a login request by
// sending it on to another address. The request was not made there.
type SentElsewhereError struct {
	Host string
	// Elsewhere is the scheme and host the server pointed to.
	Elsewhere string
}

func (e *SentElsewhereError) Error() string {
	return fmt.Sprintf("%s sent the login on to %s, which is another address, "+
		"so it was not followed and nothing was sent there", e.Host, e.Elsewhere)
}

// heldToOrigin is a copy of client that follows a redirect only on the origin
// a request was sent to. A login request carries a code or a token in its
// body, and a redirect that keeps the method is sent the body again, so the
// host a person chose must not be able to pass one on.
func heldToOrigin(client *http.Client) *http.Client {
	held := *client
	// For a client that follows redirects itself. Its own policy still has
	// its say on a redirect this one lets through.
	held.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := requests.CheckSameOriginRedirect(req, via); err != nil || client.CheckRedirect == nil {
			return err
		}
		return client.CheckRedirect(req, via)
	}
	// For the CLI's own client, whose redirects are followed inside its
	// transport, where CheckRedirect above is never asked.
	next := client.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	held.Transport = &sameOriginTransport{next: next}
	return &held
}

type sameOriginTransport struct {
	next http.RoundTripper
}

func (t *sameOriginTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return t.next.RoundTrip(req.Clone(requests.SameOriginRedirects(req.Context())))
}
