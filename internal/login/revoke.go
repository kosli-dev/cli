package login

import (
	"context"
	"encoding/json"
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
		if ctx.Err() != nil {
			return ErrCancelled
		}
		if transport := f.transportError(err); transport != nil {
			return transport
		}
		return &UnreachableError{Host: f.host, Err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return f.revocationRefused(resp)
}

// revocationRefused reads the error RFC 6749 section 5.2 has a refusal carry,
// when the body is one.
func (f *Flow) revocationRefused(resp *http.Response) *RefusedError {
	refused := &RefusedError{Host: f.host, Status: resp.StatusCode}
	var body struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	// Read no further than an OAuth error could need: the body may be a page.
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body) == nil {
		refused.Code, refused.Description = body.Error, body.ErrorDescription
	}
	return refused
}
