// Package logintest is a stand-in for the Kosli server's OAuth endpoints, for
// tests of the device login. It answers from memory as RFC 8628 says a server
// does, and opens no socket.
package logintest

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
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
	AccessToken  = "access-token-never-shown"
	RefreshToken = "refresh-token-never-shown"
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
	LoginLifetime = 86400 * time.Second
	// LoginLeft is how long a login has left when it is refreshed.
	LoginLeft = 82800 * time.Second
)

// Answer is one HTTP answer from the server, or with Err set, no answer.
type Answer struct {
	Status      int
	ContentType string
	Body        string
	Err         error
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
		"refresh_token_expires_in": 86400,
		"login_name": "`+LoginName+`"
	}`)
	// Refreshed is the token response to a refresh. Like Authlib's, it does
	// not name who logged in.
	Refreshed = JSON(http.StatusOK, `{
		"access_token": "`+NewAccessToken+`",
		"token_type": "Bearer",
		"expires_in": 900,
		"refresh_token": "`+NewRefreshToken+`",
		"refresh_token_expires_in": 82800
	}`)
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

	mu          sync.Mutex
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
	var answer Answer
	switch req.URL.Path {
	case "/oauth/device_authorization":
		s.deviceForms = append(s.deviceForms, req.PostForm)
		answer = s.Device
	case "/oauth/token":
		s.tokenForms = append(s.tokenForms, req.PostForm)
		s.pollTimes = append(s.pollTimes, time.Now())
		if len(s.Tokens) == 0 {
			return nil, errors.New("logintest: no token answer configured")
		}
		answer = s.Tokens[min(len(s.tokenForms)-1, len(s.Tokens)-1)]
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
	return len(s.deviceForms) + len(s.tokenForms) + len(s.revokeForms)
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
