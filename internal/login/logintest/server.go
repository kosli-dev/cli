// Package logintest is a stand-in for the Kosli server's OAuth endpoints, for
// tests of the login. It answers from memory as RFC 8628 and RFC 6749 say a
// server does, and opens no socket.
package logintest

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing/iotest"
	"time"
)

// The values a Server gives out. The device code and both tokens are secrets,
// and are named so that one turning up in output is easy to spot.
const (
	Host         = "https://kosli.example"
	UserCode     = "WDJB-MJHT"
	Page         = Host + "/settings/device"
	PageWithCode = Page + "?user_code=" + UserCode
	LoginName    = "jane@example.com"
	DeviceCode   = "device-code-never-shown"
	// AuthorizePage is where a browser is sent for a login by redirect.
	AuthorizePage = Host + "/settings/authorize"
	// AuthorizationCode is the one-time code a redirect carries.
	AuthorizationCode = "authorization-code-never-shown"
	AccessToken       = "access-token-never-shown"
	RefreshToken      = "refresh-token-never-shown"
	// NewAccessToken and NewRefreshToken are the pair a refresh gives.
	NewAccessToken  = "new-access-token-never-shown"
	NewRefreshToken = "new-refresh-token-never-shown"
	// Interval is the polling interval the server asks for.
	Interval = 5 * time.Second
	// CodeLifetime is how long the one-time code lasts.
	CodeLifetime = 600 * time.Second
	// TokenLifetime is how long the access token lasts.
	TokenLifetime = 900 * time.Second
	// LoginLifetime is how long a login lasts from when it is confirmed.
	LoginLifetime = 28800 * time.Second
	// LoginLeft is how long a login has left when it is refreshed.
	LoginLeft = 25200 * time.Second
)

// MetadataPath is where RFC 8414 puts an authorization server's metadata.
const MetadataPath = "/.well-known/oauth-authorization-server"

// Answer is one HTTP answer from the server, or with Err set, no answer.
type Answer struct {
	Status      int
	ContentType string
	Body        string
	Err         error
	// BodyErr, when set, is what reading the answer fails with after Body.
	BodyErr error
}

// JSON is an answer with a JSON body.
func JSON(status int, body string) Answer {
	return Answer{Status: status, ContentType: "application/json", Body: body}
}

// OAuthError is the answer RFC 6749 section 5.2 gives for an error code.
func OAuthError(code string) Answer {
	return JSON(http.StatusBadRequest, `{"error":"`+code+`"}`)
}

// HTML is an answer that is a web page.
func HTML(status int) Answer {
	return Answer{Status: status, ContentType: "text/html", Body: "<html>a web page</html>"}
}

// Interrupted is a successful answer whose connection is lost once body has
// been read.
func Interrupted(body string) Answer {
	return Answer{Status: http.StatusOK, ContentType: "application/json", Body: body, BodyErr: io.ErrUnexpectedEOF}
}

// Unreachable is no answer at all: the request fails with reason.
func Unreachable(reason string) Answer {
	return Answer{Err: errors.New(reason)}
}

var (
	// DeviceAuthorization is a successful device authorization response.
	DeviceAuthorization = JSON(http.StatusOK, `{
		"device_code": "`+DeviceCode+`",
		"user_code": "`+UserCode+`",
		"verification_uri": "`+Page+`",
		"verification_uri_complete": "`+PageWithCode+`",
		"expires_in": 600,
		"interval": 5
	}`)
	// Token is the token response to a confirmed login.
	Token = JSON(http.StatusOK, `{
		"access_token": "`+AccessToken+`",
		"token_type": "Bearer",
		"expires_in": 900,
		"refresh_token": "`+RefreshToken+`",
		"refresh_token_expires_in": 28800,
		"login_name": "`+LoginName+`"
	}`)
	// Refreshed is the token response to a refresh. Like Authlib's, it does
	// not name who logged in.
	Refreshed = JSON(http.StatusOK, `{
		"access_token": "`+NewAccessToken+`",
		"token_type": "Bearer",
		"expires_in": 900,
		"refresh_token": "`+NewRefreshToken+`",
		"refresh_token_expires_in": 25200
	}`)
	// Metadata is the authorization server metadata (RFC 8414) of a server
	// that offers a login by redirect.
	Metadata = metadataOf(Host)
	// NoMetadata is the answer of a server that has no metadata.
	NoMetadata = HTML(http.StatusNotFound)
	// Pending is the answer to a poll before the person has decided.
	Pending = OAuthError("authorization_pending")
	// SlowDown is the answer to a poll that came too soon.
	SlowDown = OAuthError("slow_down")
	// Denied is the answer to a poll after the person refused.
	Denied = OAuthError("access_denied")
	// Expired is the answer to a poll after the code ran out.
	Expired = OAuthError("expired_token")
	// Revoked is the answer to a revocation, whether or not the token was
	// known, as RFC 7009 says.
	Revoked = JSON(http.StatusOK, `{}`)
)

// metadataOf is the metadata of the Kosli server at host.
func metadataOf(host string) Answer {
	return JSON(http.StatusOK, `{
		"issuer": "`+host+`",
		"device_authorization_endpoint": "`+host+`/oauth/device_authorization",
		"token_endpoint": "`+host+`/oauth/token",
		"authorization_endpoint": "`+host+`/settings/authorize",
		"response_types_supported": ["code"],
		"code_challenge_methods_supported": ["S256"]
	}`)
}

// Server is the stand-in. It is an http.RoundTripper, so inside a
// testing/synctest bubble the bubble's clock decides when each poll happens
// and a test can assert the gaps between them.
type Server struct {
	// Device is the answer to the device authorization request.
	Device Answer
	// Tokens are the answers to successive polls. The last one repeats.
	Tokens []Answer
	// Revocation is the answer to a revocation.
	Revocation Answer
	// Metadata is the answer to a request for the server's metadata. A
	// server given none answers as Metadata does, for the host that was
	// asked, as every Kosli server that offers a login does.
	Metadata Answer
	// DevicePath is the path of the device authorization endpoint. It
	// defaults to the one Metadata names.
	DevicePath string

	mu          sync.Mutex
	metadata    int
	deviceForms []url.Values
	tokenForms  []url.Values
	revokeForms []url.Values
	pollTimes   []time.Time
	userAgents  map[string][]string
}

// Confirming is a server whose login is confirmed after the given number of
// polls that find it still pending.
func Confirming(pendingPolls int) *Server {
	tokens := []Answer{}
	for range pendingPolls {
		tokens = append(tokens, Pending)
	}
	return &Server{Device: DeviceAuthorization, Tokens: append(tokens, Token)}
}

// Redirecting is a server that offers a login by redirect, and swaps the
// redirect's code for a login.
func Redirecting() *Server {
	return &Server{Metadata: Metadata, Tokens: []Answer{Token}}
}

// Refreshing is a server that answers each refresh with answer.
func Refreshing(answer Answer) *Server {
	return &Server{Tokens: []Answer{answer}}
}

// Revoking is a server that answers each revocation with answer.
func Revoking(answer Answer) *Server {
	return &Server{Revocation: answer}
}

// Client is an HTTP client whose every request is answered by the server.
func (s *Server) Client() *http.Client {
	return &http.Client{Transport: s}
}

// RoundTrip implements http.RoundTripper.
func (s *Server) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// As a real transport does, a request whose context is done is not sent.
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	if err := req.ParseForm(); err != nil {
		return nil, err
	}
	if s.userAgents == nil {
		s.userAgents = map[string][]string{}
	}
	s.userAgents[req.URL.Path] = append(s.userAgents[req.URL.Path], req.Header.Get("User-Agent"))
	devicePath := s.DevicePath
	if devicePath == "" {
		devicePath = "/oauth/device_authorization"
	}
	var answer Answer
	switch req.URL.Path {
	case devicePath:
		s.deviceForms = append(s.deviceForms, req.PostForm)
		answer = s.Device
	case "/oauth/token":
		s.tokenForms = append(s.tokenForms, req.PostForm)
		s.pollTimes = append(s.pollTimes, time.Now())
		if len(s.Tokens) == 0 {
			return nil, errors.New("logintest: no token answer configured")
		}
		answer = s.Tokens[min(len(s.tokenForms)-1, len(s.Tokens)-1)]
	case MetadataPath:
		s.metadata++
		answer = s.Metadata
		if answer.Status == 0 && answer.Err == nil {
			answer = metadataOf(req.URL.Scheme + "://" + req.URL.Host)
		}
	case "/oauth/revoke":
		s.revokeForms = append(s.revokeForms, req.PostForm)
		answer = s.Revocation
	default:
		answer = Answer{Status: http.StatusNotFound, ContentType: "text/plain", Body: "not found"}
	}
	if answer.Err != nil {
		return nil, answer.Err
	}
	recorder := httptest.NewRecorder()
	recorder.Header().Set("Content-Type", answer.ContentType)
	recorder.WriteHeader(answer.Status)
	_, _ = recorder.WriteString(answer.Body)
	response := recorder.Result()
	response.Request = req
	if answer.BodyErr != nil {
		response.Body = io.NopCloser(io.MultiReader(response.Body, iotest.ErrReader(answer.BodyErr)))
	}
	return response, nil
}

// DeviceForms are the forms posted to the device authorization endpoint.
func (s *Server) DeviceForms() []url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]url.Values{}, s.deviceForms...)
}

// TokenForms are the forms posted to the token endpoint, one per poll.
func (s *Server) TokenForms() []url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]url.Values{}, s.tokenForms...)
}

// RevokeForms are the forms posted to the revocation endpoint.
func (s *Server) RevokeForms() []url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]url.Values{}, s.revokeForms...)
}

// UserAgents are the User-Agent headers of the requests sent to the endpoint
// at path, such as "/oauth/token", one per request.
func (s *Server) UserAgents(path string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.userAgents[path]...)
}

// Requests is how many requests the server has been sent.
func (s *Server) Requests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.deviceForms) + len(s.tokenForms) + len(s.revokeForms) + s.metadata
}

// PollGaps is the wait before each poll: from start to the first poll, then
// between each pair.
func (s *Server) PollGaps(start time.Time) []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	gaps := []time.Duration{}
	previous := start
	for _, polled := range s.pollTimes {
		gaps = append(gaps, polled.Sub(previous))
		previous = polled
	}
	return gaps
}

// Shown is the page a browser was shown.
type Shown struct {
	Status int
	Body   string
}

// Return does what a browser does once the person has decided at the
// authorize page it was opened at: it follows the server's redirect to the
// redirect address in authorizeURL, with answer as the query. The state of
// authorizeURL is added unless answer has a state of its own.
func Return(authorizeURL string, answer url.Values) (*Shown, error) {
	asked, err := url.Parse(authorizeURL)
	if err != nil {
		return nil, err
	}
	query := url.Values{}
	for name, values := range answer {
		query[name] = values
	}
	if !query.Has("state") {
		query.Set("state", asked.Query().Get("state"))
	}
	return Get(asked.Query().Get("redirect_uri") + "?" + query.Encode())
}

// Get is a browser asking for address.
func Get(address string) (*Shown, error) {
	// A transport of its own, so that no proxy named in the environment is
	// asked for a port of this computer.
	browser := &http.Client{Transport: &http.Transport{}, Timeout: 10 * time.Second}
	defer browser.CloseIdleConnections()
	response, err := browser.Get(address)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	return &Shown{Status: response.StatusCode, Body: string(body)}, nil
}
