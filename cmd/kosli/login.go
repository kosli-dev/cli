package main

// SPIKE (kosli-dev/cloud-capture#242): a prototype of `kosli login` for a
// demo, not the implementation kosli-dev/server#8438 describes. It has no
// tests, no logout and no device flow.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/kosli-dev/cli/internal/security"
	"github.com/spf13/cobra"
)

const loginShortDesc = `Log in to Kosli through your browser.  `

const loginLongDesc = loginShortDesc + `

Opens your browser at Kosli, where you sign in as you do for the web app and confirm
that the CLI on this computer may act as you. The CLI then holds a token that lasts
a working day, so no API key needs to be created or copied.

The token is kept in your system's credentials store, for the host you logged in to,
and is used by later commands sent to that host. A token given with --api-token or
KOSLI_API_TOKEN takes precedence over it.
`

const loginExample = `
# log in to app.kosli.com
kosli login

# log in to a Kosli server running on your own machine
kosli login --host http://localhost

# print the address to open, without opening a browser
kosli login --no-browser
`

const loginTimeout = 5 * time.Minute

type loginOptions struct {
	noBrowser bool
}

type loginAnswer struct {
	code string
	err  error
}

type loginToken struct {
	AccessToken string `json:"access_token"`
	ExpiresAt   int64  `json:"expires_at"`
	User        string `json:"user"`
}

func newLoginCmd(out io.Writer) *cobra.Command {
	o := new(loginOptions)
	cmd := &cobra.Command{
		Use:     "login",
		Short:   loginShortDesc,
		Long:    loginLongDesc,
		Example: loginExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return o.run(out)
		},
	}
	cmd.Flags().BoolVar(&o.noBrowser, "no-browser", false, "[optional] Print the address to open instead of opening a browser.")
	return cmd
}

func (o *loginOptions) run(out io.Writer) error {
	host := strings.TrimRight(strings.TrimSpace(strings.Split(global.Host, ",")[0]), "/")

	// The verifier never leaves this process until the code is swapped. Kosli
	// sees only its hash, so a code seen in the browser is useless without it.
	verifier, err := randomURLSafe(32)
	if err != nil {
		return err
	}
	state, err := randomURLSafe(16)
	if err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(digest[:])

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("failed to listen for the login to complete: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port

	answers := make(chan loginAnswer, 1)
	server := &http.Server{Handler: loginCallbackHandler(state, answers), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = server.Serve(listener) }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}()

	request, err := json.Marshal(map[string]any{"port": port, "state": state, "challenge": challenge})
	if err != nil {
		return err
	}
	address := fmt.Sprintf("%s/cli-login/authorize?request=%s", host, base64.RawURLEncoding.EncodeToString(request))

	if o.noBrowser || openBrowser(address) != nil {
		_, _ = fmt.Fprintf(out, "Open this address in your browser to log in:\n\n  %s\n\n", address)
	} else {
		_, _ = fmt.Fprintf(out, "Opening your browser to log in to %s\nIf it does not open, go to:\n\n  %s\n\n", host, address)
	}
	_, _ = fmt.Fprintln(out, "Waiting for you to sign in and authorize the CLI...")

	var answer loginAnswer
	select {
	case answer = <-answers:
	case <-time.After(loginTimeout):
		return fmt.Errorf("gave up waiting for the login after %s. Run 'kosli login' to try again", loginTimeout)
	}
	if answer.err != nil {
		return answer.err
	}

	token, err := swapLoginCode(host, answer.code, verifier)
	if err != nil {
		return err
	}

	if err := storeLogin(host, token); err != nil {
		return fmt.Errorf("logged in, but failed to store the token: %v", err)
	}

	expires := time.Unix(token.ExpiresAt, 0).Local().Format("15:04 on Mon 2 Jan")
	_, _ = fmt.Fprintf(out, "\nLogged in to %s as %s. This login lasts until %s.\n", host, token.User, expires)
	if os.Getenv("KOSLI_API_TOKEN") != "" {
		logger.Warn("KOSLI_API_TOKEN is set and takes precedence over this login. Unset it to use the login.")
	}
	return nil
}

// A login is kept in the system credentials store under the host it is for,
// so it is never sent to another host and never touches the config file.
func loginSecretName(host string) string {
	return "kosli-login " + host
}

func storeLogin(host string, token *loginToken) error {
	stored, err := json.Marshal(token)
	if err != nil {
		return err
	}
	return security.SetSecretInCredentialsStore(loginSecretName(host), string(stored))
}

// useStoredLogin fills in the API token from a login for the host being
// called. A token from --api-token or KOSLI_API_TOKEN is left alone. A token
// from the config file gives way, because it is not tied to a host and the
// login is.
func useStoredLogin(cmd *cobra.Command) {
	if cmd.Name() == "login" {
		return
	}
	fromConfigFile := viperAppliedFlags["api-token"] && os.Getenv("KOSLI_API_TOKEN") == ""
	if global.ApiToken != "" && !fromConfigFile {
		return
	}
	host := strings.TrimRight(strings.TrimSpace(strings.Split(global.Host, ",")[0]), "/")
	stored, err := security.GetSecretFromCredentialsStore(loginSecretName(host))
	if err != nil {
		return
	}
	token := new(loginToken)
	if err := json.Unmarshal([]byte(stored), token); err != nil || token.AccessToken == "" {
		return
	}
	if time.Now().Unix() >= token.ExpiresAt {
		logger.Warn("your Kosli login to %s has expired. Run 'kosli login' to log in again.", host)
		return
	}
	logger.Debug("using the login to %s as %s.", host, token.User)
	global.ApiToken = token.AccessToken
}

func randomURLSafe(byteCount int) (string, error) {
	raw := make([]byte, byteCount)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("failed to generate a random value: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// loginCallbackHandler answers the one redirect Kosli sends the browser back
// with. A request whose state is not the one this login sent did not come
// from this login, and is refused without ending the wait.
func loginCallbackHandler(state string, answers chan<- loginAnswer) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("state") != state {
			http.Error(w, "This login did not start from the Kosli CLI running on this computer.", http.StatusBadRequest)
			return
		}
		var answer loginAnswer
		message := "You are logged in to the Kosli CLI. You can close this tab and return to your terminal."
		switch {
		case query.Get("error") != "":
			answer.err = errors.New("the login was cancelled in the browser")
			message = "The login was cancelled. You can close this tab."
		case query.Get("code") == "":
			answer.err = errors.New("the browser came back from Kosli without a login code")
			message = "Something went wrong. Run 'kosli login' again."
		default:
			answer.code = query.Get("code")
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<!doctype html><title>Kosli CLI</title><body style=\"font-family:system-ui;margin:4rem auto;max-width:32rem;text-align:center\"><h1>Kosli CLI</h1><p>%s</p></body>", message)
		select {
		case answers <- answer:
		default:
		}
	})
	return mux
}

func swapLoginCode(host, code, verifier string) (*loginToken, error) {
	body, err := json.Marshal(map[string]string{"code": code, "code_verifier": verifier})
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 30 * time.Second}
	response, err := client.Post(host+"/api/v2/cli-login/token", "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("failed to reach %s to complete the login: %v", host, err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s refused to complete the login (HTTP %d). Run 'kosli login' to try again", host, response.StatusCode)
	}
	token := new(loginToken)
	if err := json.NewDecoder(response.Body).Decode(token); err != nil || token.AccessToken == "" {
		return nil, fmt.Errorf("%s answered the login with something that is not a token", host)
	}
	return token, nil
}

func openBrowser(address string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", address).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", address).Start()
	default:
		return exec.Command("xdg-open", address).Start()
	}
}
