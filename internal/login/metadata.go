package login

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"

	"github.com/kosli-dev/cli/internal/requests"
)

// metadataPath is where RFC 8414 puts an authorization server's metadata.
const metadataPath = "/.well-known/oauth-authorization-server"

// metadataLimit is the most of a metadata answer that is read. Kosli's is a
// few hundred bytes.
const metadataLimit = 1 << 20

// errNoMetadata reports a server that was reached and has no metadata: it is
// not an authorization server the CLI can log in to.
var errNoMetadata = errors.New("the server has no authorization server metadata")

// serverMetadata is what the CLI reads of a server's metadata.
type serverMetadata struct {
	// DeviceAuthorizationEndpoint is where a one-time code is asked for.
	DeviceAuthorizationEndpoint string `json:"device_authorization_endpoint"`
	// AuthorizationEndpoint is the page a login by redirect opens.
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	// ChallengeMethods are the PKCE methods the authorize page takes.
	ChallengeMethods []string `json:"code_challenge_methods_supported"`
}

// metadata is the server's metadata, asked for once however many of the
// flow's logins read it. It returns errNoMetadata when the server answers and
// has none. A server that gave no answer to read is asked again.
func (f *Flow) metadata(ctx context.Context) (*serverMetadata, error) {
	f.discovering.Lock()
	defer f.discovering.Unlock()
	switch {
	case f.discoveredNone:
		return nil, errNoMetadata
	case f.discovered != nil:
		return f.discovered, nil
	}
	metadata, err := f.fetchMetadata(ctx)
	f.discovered, f.discoveredNone = metadata, errors.Is(err, errNoMetadata)
	return metadata, err
}

func (f *Flow) fetchMetadata(ctx context.Context) (*serverMetadata, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, f.host+metadataPath, nil)
	if err != nil {
		return nil, &UnreachableError{Host: f.host, Err: err}
	}
	request.Header.Set("Accept", "application/json")
	response, err := f.client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ErrCancelled
		}
		// The metadata carries no secret, and a server behind a sign-in at
		// another address sends every path there: it has no metadata to read.
		var elsewhere *requests.CrossOriginRedirectError
		if errors.As(err, &elsewhere) {
			return nil, errNoMetadata
		}
		if transport := f.transportError(err); transport != nil {
			return nil, transport
		}
		return nil, &UnreachableError{Host: f.host, Err: err}
	}
	defer func() { _ = response.Body.Close() }()
	switch {
	case response.StatusCode == http.StatusNotFound:
		return nil, errNoMetadata
	case response.StatusCode < 200 || response.StatusCode > 299:
		return nil, &RefusedError{Host: f.host, Status: response.StatusCode}
	}

	// A read that fails is no answer, so it is not cached as no metadata.
	body, err := io.ReadAll(io.LimitReader(response.Body, metadataLimit))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ErrCancelled
		}
		return nil, &UnreachableError{Host: f.host, Err: err}
	}
	metadata := new(serverMetadata)
	// A body that is not JSON is a web page, as a server without the
	// metadata gives after redirecting to its sign-in page.
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(metadata); err != nil {
		return nil, errNoMetadata
	}
	return metadata, nil
}

// deviceEndpoint is where the server's metadata says a one-time code is asked
// for. There is no other place to ask: a server that names none does not
// offer the login.
func (f *Flow) deviceEndpoint(ctx context.Context) (string, error) {
	metadata, err := f.metadata(ctx)
	if errors.Is(err, errNoMetadata) {
		return "", &NotOfferedError{Host: f.host}
	}
	if err != nil {
		return "", err
	}
	return f.ownEndpoint(metadata.DeviceAuthorizationEndpoint)
}

// ownEndpoint is address when it is an http or https address on the host
// itself. The person chose the host to log in to, and what a login is given
// is swapped at the host's own token endpoint, so no part of a login goes
// anywhere else: not to another host, and not over http when the host was
// reached over https. An address that is none at all is a NotOfferedError,
// and one that is elsewhere is a NotOfferedError that names where.
func (f *Flow) ownEndpoint(address string) (string, error) {
	endpoint, err := url.Parse(address)
	if err != nil || endpoint.Hostname() == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") {
		return "", &NotOfferedError{Host: f.host}
	}
	host, err := url.Parse(f.host)
	if err != nil || requests.Origin(endpoint) != requests.Origin(host) {
		return "", &NotOfferedError{Host: f.host, Elsewhere: printableName(endpoint.Scheme + "://" + endpoint.Host)}
	}
	return address, nil
}
