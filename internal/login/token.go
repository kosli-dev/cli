package login

import (
	"context"
	"net/http"
)

// Token returns the access token of the login stored for host, or
// ErrNotLoggedIn when there is none. Any request it makes is made with client.
func Token(ctx context.Context, host string, client *http.Client) (string, error) {
	stored, err := Load(host)
	if err != nil {
		return "", err
	}
	return stored.AccessToken, nil
}
