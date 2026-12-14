# Issue #8438: CLI: add `kosli login`, using the device flow

> **Last updated:** 2026-12-11
> **Issue:** https://github.com/kosli-dev/server/issues/8438
> **Collaborators:** Graham Savage (engineer), Sami Alajrami (engineer), Claude (claude-fable-5-2, claude-opus-5-5)

---

> **Changed on 11 December 2026:** the device flow described here is no longer what a bare
> `kosli auth login` does. The default is now the redirect to a local port
> ([8442](8442-cli-add-a-browser-redirect-option-to-kosli-login.md)); the device flow is
> `kosli auth login --device-code`, and is also what `--no-browser`, a run with no terminal, an SSH
> session, Linux with no display, and a host without the redirect get. Read "`kosli auth login`" below
> as "`kosli auth login --device-code`".

## Problem Definition

Kosli is adding short-lived tokens. A person gets one from the CLI by logging in with the OAuth 2.0
device authorization grant (RFC 8628): the CLI shows a one-time code, the person confirms it on a
page of the Kosli host in a browser on any device, and the CLI polls until the server hands over an
access token and a refresh token.

This issue is the login itself. The CLI starts the flow against the configured host, shows the code
and the page, waits, and keeps the result in the system credentials store for that host.

**Acceptance criteria**, from the issue:

- `kosli auth login` against a local server ends with both tokens stored.
- It works when the browser is on a different machine.
- A cancelled login, an expired code and an unreachable server each end with a clear message.
- The CLI never polls faster than it was asked to, and slows down when it is told to.
- It works against a local server over plain HTTP, and against the hosted instances.
- Neither token is ever printed or logged.

**Out of scope**, each with an issue of its own in kosli-dev/server: sending the stored token on
requests and refreshing it (#8439), `kosli auth logout` and a login status (#8440), and the message for
a login that has ended (#8441). No command reads a stored login yet.

**The contract with the server** (kosli-dev/server#8437):

| | |
|---|---|
| Client | `kosli-cli`, public, no secret, no scope |
| Device authorization | `POST` to the `device_authorization_endpoint` in `<host>/.well-known/oauth-authorization-server` (today `<host>/oauth/device_authorization`). It must be on `<host>` itself; there is no fallback to a fixed path (kosli-dev/server#8442) |
| Token | `POST <host>/oauth/token` |
| Page | `<host>/settings/device`, and `verification_uri_complete` with the code filled in |
| Requests | form-encoded |
| Answers | JSON; a confirmed login also carries `login_name` |

---

## The stored login

This is what #8439 and #8440 read. A test in `internal/login/store_test.go` pins it
(`TestTheStoredEntryHasTheDocumentedNameAndMembers`), because a later version of the CLI has to
read what an earlier one wrote.

- **Where:** the system credentials store, through `internal/security` (go-keyring): Keychain on
  macOS, Credential Manager on Windows, the Secret Service on Linux.
- **Service:** `KosliCLIService`, the one the config file's encryption key is already kept under.
- **Entry name:** `kosli-login <host key>`, one entry per host. The host key is `login.HostKey`:
  the scheme and host in lower case, the port as written, no trailing slash. For example
  `kosli-login https://app.kosli.com` and `kosli-login http://localhost:8001`.
- **Value:** one JSON object.

```json
{
  "access_token": "<opaque to the CLI>",
  "expires_at": "2026-12-03T12:15:00.123456Z",
  "refresh_token": "<opaque>",
  "login_name": "jane@example.com"
}
```

| Member | Meaning |
|---|---|
| `access_token` | The bearer token for API requests. The CLI does not look inside it. |
| `expires_at` | When the access token stops working: RFC 3339, UTC, with or without fractional seconds. It is worked out from the server's `expires_in` when the token arrives. `0001-01-01T00:00:00Z` means the server gave no lifetime. |
| `refresh_token` | Buys a new access token until the login itself ends. Empty if the server gave none. |
| `login_name` | Who logged in, as the server names them. For display only. Empty if the server gave none. |

In Go: `login.Load(host)` returns a `*login.Login` or `login.ErrNotLoggedIn`, and
`login.Save(host, login)` replaces the entry, which is what a refresh will do. There is no delete
yet; #8440 needs one, and `internal/security` has no function for it.

---

## Plan

- [x] The device flow, over `golang.org/x/oauth2` (`internal/login/device.go`)
- [x] The per-host store (`internal/login/store.go`)
- [x] The hidden `kosli auth login` command (`cmd/kosli/login.go`)
- [x] Try it against a server that has the real endpoints: on 2026-12-07, against `make demo`
      built from kosli-dev/server#8642, a login completed and both tokens were stored, and a
      cancelled login stored nothing
- [x] The command is no longer hidden, as of 14 December 2026 (#1512); its docs page is generated from its help
- [ ] Use the stored login, and refresh it (kosli-dev/server#8439) (out of scope)
- [ ] `kosli auth logout` and a login status (kosli-dev/server#8440) (out of scope)
- [ ] The message for a login that has ended (kosli-dev/server#8441) (out of scope)

---

## PRs & Branches

| Branch | PR | Status |
|--------|----|--------|
| `8438-kosli-login` | see the pull request for this branch | rebased on `main` 2026-12-07 |

---

## What the server has (checked 2026-12-07)

The CLI cannot complete a login against any Kosli server yet. On kosli-dev/server `master`:

| Piece the login needs | State |
|---|---|
| Signing access tokens, and the API accepting them beside API keys | Done: #8535, #8556, #8571 merged. `src/auth/access_token.py` signs a token with `client_id` `kosli-cli` and source `cli_login`. |
| `/oauth/jwks` and `/.well-known/oauth-authorization-server` | Done, in `src/auth/oauth_server.py`. The metadata lists no grant types yet. |
| `/oauth` reserved as an org name | Done: #8500. |
| Tables for logins, refresh tokens and device codes | Done: #8534, merged 2026-12-07. |
| `POST /oauth/device_authorization` and `POST /oauth/token` with the device grant | Built in kosli-dev/server#8642, open. |
| The refresh grant on `/oauth/token` | Not started: the next slice of #8437. The reuse rule is in the store already. |
| `POST /oauth/revoke` | Not started (#8437, used by #8440). |
| The page `/settings/device` where a person confirms the code | Built in kosli-dev/server#8642. |
| Removing expired logins and device codes | Not started: #8480. Not needed for a login to work. |
| A page to see and revoke CLI logins | Not started: #8435. Not needed for a login to work. |

Until #8437 lands, `kosli auth login` against a real server ends with "does not offer 'kosli auth login'"
(the server redirects the POST to its sign-in page). The prototype in #8492 is the only server it
completes against.

---

## Decisions Made

- **The protocol is the library's.** `golang.org/x/oauth2` does the device authorization request,
  the polling interval, the five seconds added on `slow_down` and the stop at the code's expiry.
  `internal/login` adds the Kosli end of it and turns the library's errors into outcomes a person
  can act on.
- **"Does not offer the flow" is any answer that is not a device authorization**, not only a 404.
  A Kosli server without the endpoint answers the POST with a 302 to its sign-in page, so the CLI
  receives a web page with status 200. Checked against `https://app.kosli.com` on 2026-12-03.
- **No error carries a response body.** The library's error text quotes the body, and a token
  endpoint may echo what it was sent. Errors are rebuilt from the OAuth error code and description.
  The device code sits in an unexported field of `login.Code` so nothing outside the flow can print
  it.
- **The page must be an http or https address.** It is handed to the operating system to open, and
  what answered at `--host` may not be a Kosli server. It is not required to be on the same host as
  `--host`, so a proxy or a local demo that names another address still works.
- **One keyring entry per host, holding JSON.** One entry rather than four keeps the tokens and
  their expiry from being half-written. Keyed by host so that logins to the EU and US instances
  coexist.
- **The credentials store is the only place a login is kept.** The issue asks for that. A machine
  with no usable store (a Linux server with no Secret Service, which is common over SSH) cannot log
  in, and the command says so before it asks for a code. Falling back to a file is an open question
  below.
- **Polling does not wait for Enter.** The page may be opened on another device, and then Enter is
  never pressed. At a terminal, Enter opens the page here; without a terminal, or with
  `--no-browser`, the command only prints the address and never reads stdin. This differs from the
  issue's sketch only in that "Waiting for you to confirm..." is printed straight away.
  (Since 11 December 2026, #8442: `--no-browser` and a run with no terminal also select the
  device flow, which is no longer the default, and Enter is not offered in an SSH session or on
  Linux with no display.)
- **A browser that cannot be opened is not an error.** The address has already been printed.
- **Ctrl+C cancels the wait** through `signal.NotifyContext`, so the command ends with a message
  and a non-zero exit. Nothing is written until the server has confirmed the login, so every other
  ending stores nothing and leaves an earlier login for the host as it was.
- **Requests go through `kosliClient.HttpClient`**, so `--http-proxy`, the refusal of plain http to
  anything but this machine, usage headers and `--max-api-retries` apply. With `--debug` that
  client logs each request's method and URL and never a body.
- **No longer hidden, as of 14 December 2026** (the user's decision, #1512). `kosli auth login`,
  `kosli auth logout` and `kosli auth whoami` are listed under `kosli auth`, and each gets a
  generated docs page. Until then they had `Hidden: true` and no `docgen.DocHiddenAnnotation`.
- **One host at a time.** A list in `--host` is refused. `kosli auth login` is also excluded from the
  run-once-per-host path in `main` (`MultiOpts.runsPerHost`), because that path holds back a
  command's output until it has finished.
- **A dry run does nothing.** With `KOSLI_API_TOKEN=DRY_RUN` the command says so and stops.
- **Exempt from the empty-flag audit's coverage check.** The audit runs every command against a
  local server and cannot confirm a code in a browser.
- **The tests wait for nothing.** `internal/login/logintest` is an `http.RoundTripper` that answers
  as RFC 8628 says, and the tests run inside a `testing/synctest` bubble, so the polling interval
  passes on a fake clock and a test can assert the exact gap between polls.

---

## Open Questions

- ~~**When does the command stop being hidden?**~~ Answered on 14 December 2026: it is shown
  from #1512 on.
- **Is there to be a fallback where there is no credentials store?** For example a file readable
  only by its owner, as `gh` and `docker` do. Without one, `kosli auth login` does not work on most
  headless Linux machines.
- **How large can the access token grow?** go-keyring refuses about 3000 bytes on macOS and 2560 on
  Windows for the whole entry. The prototype server's token was 663 characters, so there is room,
  but a token with many claims would not fit and `Save` would fail after the person had confirmed.
- **Should the page be required to be on the same host as `--host`?** See the decision above.
- **Is `github.com/pkg/browser` wanted as a direct dependency?** It was already in the module graph
  indirectly. The alternative is about fifteen lines calling `open`, `xdg-open` and `rundll32`.

---

## Next Steps

- [ ] Review the commits on `8438-kosli-login`
- [ ] Answer the open questions above
- [ ] Try `kosli auth login` against a server with kosli-dev/server#8534 and #8437 merged
- [ ] When #8437 lands, check the server's answers against the contract: `login_name` in the
      token answer, `verification_uri_complete`, and the paths and `client_id` above

### Trying it by hand

Against the prototype server (kosli-dev/server#8492), from its checkout:

```bash
GIT_COMMIT_SHA=spike PYTHONPATH=src .venv_fast_test/bin/python spike/standalone.py 5064
```

Then, from this repository:

```bash
go build -o /tmp/kosli ./cmd/kosli
/tmp/kosli auth login --host http://127.0.0.1:5064 --no-browser
# in another terminal, play the part of the person confirming in the browser:
curl -X POST http://127.0.0.1:5064/spike/approve -d user_code=<the code shown>
```

On macOS the stored entry can be read and removed with:

```bash
security find-generic-password -s KosliCLIService -a "kosli-login http://127.0.0.1:5064" -w
security delete-generic-password -s KosliCLIService -a "kosli-login http://127.0.0.1:5064"
```
