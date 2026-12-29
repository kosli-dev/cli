package login

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/kosli-dev/cli/internal/requests"
	"github.com/kosli-dev/cli/internal/security"
	keyring "github.com/zalando/go-keyring"
)

// entryPrefix starts the name of every login in the credentials store. The
// rest of the name is the host's key, so each host has an entry of its own.
const entryPrefix = "kosli-login "

// ErrNotLoggedIn reports that the credentials store holds no login for a host.
var ErrNotLoggedIn = errors.New("not logged in")

// StoreUnavailableError reports that the system credentials store could not
// be used: there is none (a Linux session with no Secret Service, for
// example), it is locked, or it refused the entry.
type StoreUnavailableError struct {
	Err error
}

func (e *StoreUnavailableError) Error() string {
	return fmt.Sprintf("the system credentials store cannot be used: %v", e.Err)
}

func (e *StoreUnavailableError) Unwrap() error { return e.Err }

// UnreadableError reports that the entry stored for a host is not a login.
type UnreadableError struct {
	Host string
}

func (e *UnreadableError) Error() string {
	return fmt.Sprintf("the login stored for %s cannot be read; run 'kosli auth login' again", e.Host)
}

// HostKey is the form of host that logins are stored under: the scheme and
// host in lower case, the port as written, and no trailing slash, so that
// https://App.Kosli.com/ and https://app.kosli.com are one login.
func HostKey(host string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(host), "/")
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return requests.LowerHost(trimmed)
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = requests.LowerHost(parsed.Host)
	return parsed.String()
}

// secretStore is where logins are kept.
type secretStore interface {
	get(name string) (string, error)
	set(name, value string) error
	delete(name string) error
}

// systemStore is the system credentials store.
type systemStore struct{}

func (systemStore) get(name string) (string, error) {
	return security.GetSecretFromCredentialsStore(name)
}

func (systemStore) set(name, value string) error {
	return security.SetSecretInCredentialsStore(name, value)
}

func (systemStore) delete(name string) error {
	return security.DeleteSecretFromCredentialsStore(name)
}

// credentials is a variable so that tests can make it safe for concurrent
// use, which go-keyring's mock is not.
var credentials secretStore = systemStore{}

func entryName(host string) string {
	return entryPrefix + HostKey(host)
}

// Save keeps login as the login for host, replacing any earlier one.
func Save(host string, login *Login) error {
	entry, err := json.Marshal(login)
	if err != nil {
		return err
	}
	if err := credentials.set(entryName(host), string(entry)); err != nil {
		return &StoreUnavailableError{Err: err}
	}
	return nil
}

// Delete removes the login stored for host. Having none stored is not an error.
func Delete(host string) error {
	err := credentials.delete(entryName(host))
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return &StoreUnavailableError{Err: err}
	}
	return nil
}

// Load returns the login stored for host, or ErrNotLoggedIn when there is none.
func Load(host string) (*Login, error) {
	entry, err := credentials.get(entryName(host))
	if errors.Is(err, keyring.ErrNotFound) {
		return nil, ErrNotLoggedIn
	}
	if err != nil {
		return nil, &StoreUnavailableError{Err: err}
	}
	login := new(Login)
	if err := json.Unmarshal([]byte(entry), login); err != nil {
		// json's error can quote the text it failed on, and the text is tokens.
		return nil, &UnreadableError{Host: HostKey(host)}
	}
	login.LoginName = printableName(login.LoginName)
	return login, nil
}

// CheckStore reports whether a login for host could be stored, without
// storing anything, so that a person is not sent to a browser to confirm a
// login that would then be lost.
func CheckStore(host string) error {
	_, err := credentials.get(entryName(host))
	if err == nil || errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return &StoreUnavailableError{Err: err}
}

// Replace keeps login as the login for host, as Save does, but first waits for
// any refresh of the host's login to finish, so that the refresh does not then
// write the login it replaced back over it.
// Where no lock can be taken, it saves without one.
func Replace(host string, login *Login) error {
	if unlock, err := lockHost(host); err == nil {
		defer unlock()
	}
	return Save(host, login)
}
