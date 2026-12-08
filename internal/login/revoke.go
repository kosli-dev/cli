package login

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Revoke ends the login on the server by handing back its refresh token, as
// RFC 7009 says. Neither the refresh token nor any refresh token the login had
// works again afterwards. An access token already issued is not affected: it
// is accepted until it expires.
func (f *Flow) Revoke(ctx context.Context, stored *Login) error {
	form := url.Values{
		"token":           {stored.RefreshToken},
		"token_type_hint": {"refresh_token"},
		"client_id":       {ClientID},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.host+"/oauth/revoke", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := f.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s did not revoke the login: HTTP %d", f.host, resp.StatusCode)
	}
	return nil
}
