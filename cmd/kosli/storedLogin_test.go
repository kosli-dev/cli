package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/kosli-dev/cli/internal/login"
	"github.com/stretchr/testify/require"
	keyring "github.com/zalando/go-keyring"
)

// kosliStandIn is a Kosli server that answers every request with an empty
// list and records the Authorization header of each.
type kosliStandIn struct {
	*httptest.Server
	mu         sync.Mutex
	authorized []string
}

func newKosliStandIn(t *testing.T) *kosliStandIn {
	t.Helper()
	s := &kosliStandIn{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.authorized = append(s.authorized, r.Header.Get("Authorization"))
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *kosliStandIn) Authorizations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.authorized...)
}

// listEnvironments runs kosli list environments against host with extra
// arguments, reading no config file.
func listEnvironments(t *testing.T, host, extra string) (string, error) {
	t.Helper()
	noConfig := filepath.Join(t.TempDir(), "none.yml")
	_, output, _, _, err := executeCommandC(fmt.Sprintf(
		"list environments --org acme --host %s --config-file %s %s", host, noConfig, extra))
	return output, err
}

func storedLoginFor(host, accessToken string) *login.Login {
	return &login.Login{
		AccessToken:  accessToken,
		ExpiresAt:    time.Now().Add(time.Hour).UTC(),
		RefreshToken: "refresh-token-never-shown",
		LoginName:    "jane@example.com",
	}
}

func TestACommandWithNoTokenSendsTheStoredLogin(t *testing.T) {
	keyring.MockInit()
	server := newKosliStandIn(t)
	require.NoError(t, login.Save(server.URL, storedLoginFor(server.URL, "stored-access-token")))

	_, err := listEnvironments(t, server.URL, "")
	require.NoError(t, err)
	require.Equal(t, []string{"Bearer stored-access-token"}, server.Authorizations())
}
