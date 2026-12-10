package login

import (
	"net/http"
	"runtime"

	"github.com/kosli-dev/cli/internal/version"
)

// userAgent names the CLI and the platform it runs on, in the product and
// comment form of RFC 9110, such as "Kosli/v2.63.1 (macOS; arm64)". The server
// shows it on the approval page and keeps it on the login, so a person can
// tell their logins apart. It leaves out the host and user names, which would
// identify the person or their machine.
func userAgent(cliVersion, goos, goarch string) string {
	return "Kosli/" + cliVersion + " (" + osName(goos) + "; " + goarch + ")"
}

func osName(goos string) string {
	switch goos {
	case "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	case "freebsd":
		return "FreeBSD"
	}
	return goos
}

// withUserAgent is a copy of client whose every request carries the CLI's
// user agent. The oauth2 library builds its own requests, so the header is set
// in the transport rather than on each request. A nil client is taken as
// http.DefaultClient.
func withUserAgent(client *http.Client) *http.Client {
	if client == nil {
		client = http.DefaultClient
	}
	wrapped := *client
	next := client.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	wrapped.Transport = &userAgentTransport{
		next:  next,
		value: userAgent(version.GetVersion(), runtime.GOOS, runtime.GOARCH),
	}
	return &wrapped
}

type userAgentTransport struct {
	next  http.RoundTripper
	value string
}

// RoundTrip sets the header on a clone, as a RoundTripper must not change the
// request it is given.
func (t *userAgentTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("User-Agent", t.value)
	return t.next.RoundTrip(clone)
}
