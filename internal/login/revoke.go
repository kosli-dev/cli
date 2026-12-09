package login

import (
	"context"
	"encoding/json"
	"errors"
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

// NotRevokedError reports that Logout removed the stored login but the host
// did not revoke it, so a copy of it made elsewhere still works until it ends.
type NotRevokedError struct {
	Err error
}

func (e *NotRevokedError) Error() string { return e.Err.Error() }

func (e *NotRevokedError) Unwrap() error { return e.Err }

// Logout revokes the login stored for host and removes it. It returns
// ErrNotLoggedIn when none is stored; *UnreadableError when the entry is not a
// login, having removed it unrevoked; ErrCancelled, having removed nothing,
// when ctx is done first; and *NotRevokedError when the host could not revoke
// the login, having removed it all the same.
func Logout(ctx context.Context, host string, client *http.Client) error {
	// A command refreshing the login stores its new one under this lock. A
	// logout that did not wait for it would remove the old one, and the new
	// one, which the host then ends, would be stored after it.
	if unlock, err := lockHost(host); err == nil {
		defer unlock()
	}
	stored, err := Load(host)
	var unreadable *UnreadableError
	if errors.As(err, &unreadable) {
		// There is no refresh token in it to revoke, and it is no use kept.
		if err := Delete(host); err != nil {
			return err
		}
		return unreadable
	}
	if err != nil {
		return err
	}

	revokeErr := NewFlow(host, client).Revoke(ctx, stored)
	if errors.Is(revokeErr, ErrCancelled) {
		return ErrCancelled
	}
	// Removed even when the host could not revoke it: the person asked to log
	// out, and this machine's copy is the one they can be sure of.
	if err := Delete(host); err != nil {
		if revokeErr == nil {
			return fmt.Errorf("the login was revoked, but it could not be removed from this machine: %w", err)
		}
		return fmt.Errorf("the login was neither revoked (%v) nor removed from this machine: %w", revokeErr, err)
	}
	if revokeErr != nil {
		return &NotRevokedError{Err: revokeErr}
	}
	return nil
}
