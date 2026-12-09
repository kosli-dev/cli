package logintest

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"time"
)

// Rotating is a token endpoint that refreshes as Kosli's does with no grace
// period: each refresh token works once, each refresh gives a new one, and a
// refresh token that has been used is refused with invalid_grant.
type Rotating struct {
	// BeforeRefresh, when set, is called as each refresh arrives, before it is
	// answered.
	BeforeRefresh func()
	// Delay is how long each refresh takes to answer, to widen the window in
	// which two refreshes can overlap.
	Delay time.Duration

	mu       sync.Mutex
	current  string
	issued   int
	accepted int
	refused  int
}

// NewRotating is a Rotating endpoint whose valid refresh token is refreshToken.
func NewRotating(refreshToken string) *Rotating {
	return &Rotating{current: refreshToken}
}

// Client is an HTTP client whose every request is answered by the endpoint.
func (r *Rotating) Client() *http.Client {
	return &http.Client{Transport: r}
}

// RoundTrip implements http.RoundTripper.
func (r *Rotating) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := req.ParseForm(); err != nil {
		return nil, err
	}
	if r.BeforeRefresh != nil {
		r.BeforeRefresh()
	}
	time.Sleep(r.Delay)

	answer := OAuthError("invalid_grant")
	if access, refresh, ok := r.refresh(req.PostForm.Get("refresh_token")); ok {
		answer = JSON(http.StatusOK, fmt.Sprintf(
			`{"access_token":%q,"token_type":"Bearer","expires_in":900,"refresh_token":%q}`, access, refresh))
	}
	recorder := httptest.NewRecorder()
	recorder.Header().Set("Content-Type", answer.ContentType)
	recorder.WriteHeader(answer.Status)
	_, _ = recorder.WriteString(answer.Body)
	response := recorder.Result()
	response.Request = req
	return response, nil
}

// Refresh refreshes as a client other than the one under test would, and
// returns the new pair.
func (r *Rotating) Refresh(refreshToken string) (accessToken, newRefreshToken string, ok bool) {
	return r.refresh(refreshToken)
}

func (r *Rotating) refresh(refreshToken string) (string, string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if refreshToken != r.current {
		r.refused++
		return "", "", false
	}
	r.issued++
	r.accepted++
	r.current = fmt.Sprintf("refresh-token-%d", r.issued)
	return fmt.Sprintf("access-token-%d", r.issued), r.current, true
}

// Accepted is how many refreshes the endpoint has granted.
func (r *Rotating) Accepted() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.accepted
}

// Refused is how many refreshes the endpoint has refused.
func (r *Rotating) Refused() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.refused
}
