package login

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"time"
)

const (
	testHost       = "https://kosli.example"
	testDeviceCode = "device-code-never-shown"
	testAccess     = "access-token-never-shown"
	testRefresh    = "refresh-token-never-shown"
)

// answer is one HTTP answer from the stub authorization server.
type answer struct {
	status      int
	contentType string
	body        string
	err         error
}

func jsonAnswer(status int, body string) answer {
	return answer{status: status, contentType: "application/json", body: body}
}

func oauthError(code string) answer {
	return jsonAnswer(http.StatusBadRequest, `{"error":"`+code+`"}`)
}

var (
	deviceAnswer = jsonAnswer(http.StatusOK, `{
		"device_code": "`+testDeviceCode+`",
		"user_code": "WDJB-MJHT",
		"verification_uri": "https://kosli.example/settings/device",
		"verification_uri_complete": "https://kosli.example/settings/device?user_code=WDJB-MJHT",
		"expires_in": 600,
		"interval": 5
	}`)
	tokenAnswer = jsonAnswer(http.StatusOK, `{
		"access_token": "`+testAccess+`",
		"token_type": "Bearer",
		"expires_in": 900,
		"refresh_token": "`+testRefresh+`",
		"login_name": "jane@example.com"
	}`)
	pending = oauthError("authorization_pending")
)

// stubServer answers as an RFC 8628 authorization server would, from memory:
// it is an http.RoundTripper, so no socket is opened and a synctest bubble's
// clock decides when each poll happens.
type stubServer struct {
	mu sync.Mutex
	// device is the answer to the device authorization request.
	device answer
	// tokens are the answers to successive polls; the last one repeats.
	tokens []answer

	deviceForms []url.Values
	tokenForms  []url.Values
	pollTimes   []time.Time
}

func (s *stubServer) client() *http.Client {
	return &http.Client{Transport: s}
}

func (s *stubServer) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := req.ParseForm(); err != nil {
		return nil, err
	}
	var a answer
	switch req.URL.Path {
	case "/oauth/device_authorization":
		s.deviceForms = append(s.deviceForms, req.PostForm)
		a = s.device
	case "/oauth/token":
		s.tokenForms = append(s.tokenForms, req.PostForm)
		s.pollTimes = append(s.pollTimes, time.Now())
		if len(s.tokens) == 0 {
			return nil, errors.New("stub: no token answer configured")
		}
		a = s.tokens[min(len(s.tokenForms)-1, len(s.tokens)-1)]
	default:
		a = answer{status: http.StatusNotFound, contentType: "text/plain", body: "not found"}
	}
	if a.err != nil {
		return nil, a.err
	}
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Type", a.contentType)
	rec.WriteHeader(a.status)
	_, _ = rec.WriteString(a.body)
	resp := rec.Result()
	resp.Request = req
	return resp, nil
}

// pollGaps is the wait before each poll: from the start of polling to the
// first, then between each pair.
func (s *stubServer) pollGaps(start time.Time) []time.Duration {
	gaps := []time.Duration{}
	previous := start
	for _, t := range s.pollTimes {
		gaps = append(gaps, t.Sub(previous))
		previous = t
	}
	return gaps
}
