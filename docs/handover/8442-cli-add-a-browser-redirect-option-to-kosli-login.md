# Issue #8442: CLI: add a browser-redirect option to `kosli login`

> **Last updated:** 2026-12-11
> **Issue:** https://github.com/kosli-dev/server/issues/8442
> **Collaborators:** Sami Alajrami (engineer), Claude (claude-fable-5-2)

---

## Problem Definition

`kosli auth login` (#8438) logs a person in with OAuth's device flow: a one-time code to copy, a page to
type it into, and polling. When the browser and the CLI are on the same computer, a redirect is one
step shorter: the CLI listens on a port of `127.0.0.1`, opens the browser at the server's authorize
page with a PKCE challenge and a `state`, and the server sends the browser back to that port with a
one-time code, which the CLI swaps, with its verifier, for the same pair of tokens the device flow
gives. Everything after the login (#8439, #8440, #8441) is shared.

The server side is the authorization code flow with PKCE, kosli-dev/server#8431 (in review, not
merged on 11 December 2026). The spike in kosli-dev/cli#1429 shows the behaviour against an earlier
hand-written server and is not what this is built from.

**Done when**, from the issue:

- The login completes on a machine with a browser, with nothing to type.
- A mismatched `state`, a refused login and a timeout each end with a clear message.
- The local listener accepts one redirect and then closes.

The issue asked for an option. On 11 December 2026 the user made the redirect the default instead:
see the first decision below.

---

## Plan

- [x] The redirect login against a stand-in server: discovery, listener, PKCE and `state`, swap,
      the same stored login as the device flow
- [x] A wrong `state` is refused and never swapped (since 11 December 2026 without ending the
      login); stray requests do not use up the one redirect; the port
      closes after it
- [x] A refused login says why (`access_denied`, other errors with the server's
      `error_description`, a refused swap)
- [x] A five-minute wait, and Ctrl+C
- [x] The device authorization endpoint is read from the server's metadata, not fixed
- [x] The redirect is the default; `--device-code`; the device flow is chosen automatically where
      a browser here would not do; `--web` removed
- [ ] Run it against the real server (kosli-dev/server#8431) in a real browser
- [ ] Run the whole suite (`make test_integration`)
- [ ] Decide the open questions below

---

## PRs & Branches

| Branch | PR | Status |
|--------|----|--------|
| `8442-login-web-redirect` | — | local commits only, not pushed |

---

## Decisions Made

- **The redirect is the default flow, as of 11 December 2026** (the user's decision). The login
  commands are all still hidden and may change, so there is no flag to keep compatible, and every
  server will offer both flows once kosli-dev/server#8431 merges. The first version of this work
  had the redirect behind `--web`; that flag is removed, with no alias.

  | Command | Flow |
  |---|---|
  | `kosli auth login` | redirect |
  | `kosli auth login --device-code` | device flow |
  | `kosli auth login --no-browser` | device flow, printing the code and address and opening nothing |

- **`--no-browser` selects the device flow.** Someone who cannot have a browser opened is usually
  not at that machine, and a printed redirect address only works on the same computer.
- **The device flow is chosen automatically where a browser on this computer would not do**, with
  one line saying why ("Logging in with a one-time code, as ..."):
  - stdin is not a terminal;
  - an SSH session: any of `SSH_CONNECTION`, `SSH_TTY`, `SSH_CLIENT` is set;
  - on Linux only, no display: `DISPLAY` and `WAYLAND_DISPLAY` are both unset.

  The last two are `remoteSession(goos, getenv)` in `cmd/kosli/login.go`, which errs towards the
  redirect: a person wrongly sent to the browser is told about `--device-code`. In such a session
  the device flow also does not offer to open the page on Enter, even with `--device-code`.
  Containers, WSL, Codespaces and other remote editors are not detected: see the open questions.
- **A host without the redirect gets the device flow, with no error (temporary).** When the
  metadata names no `authorization_endpoint`, lists no `S256`, or names a page that is not a web
  address, the CLI asks for a one-time code instead, and says so only with `--debug`: during the
  rollout this is every host, there is nothing for the person to do about it, and the code prompt
  explains itself. Remove the fallback once every server offers the redirect.
- **A local port that cannot be opened also gets the device flow**, with a line saying so. Nothing
  has been asked of the person at that point.
- **A redirect login that has started never falls back.** A timeout or a refusal ends the
  command; the timeout and the "could not open a browser" messages name
  `kosli auth login --device-code`, as does a hint printed with the address every time.
- **The redirect address is `http://127.0.0.1:<port>/callback`**, on a free port, bound to
  `127.0.0.1` only (not `localhost`, which may resolve elsewhere). The same string goes in the swap.
- **Endpoints are discovered** from `<host>/.well-known/oauth-authorization-server`, fetched once
  per command (`internal/login/metadata.go`):
  - Both `authorization_endpoint` and `device_authorization_endpoint` must be on the same origin
    as `--host` (scheme, name, port; case and a default port ignored), through one check
    (`Flow.ownEndpoint`). The person chose the host, and what a login is given is swapped at the
    host's own token endpoint, so no part of a login goes elsewhere. Until 11 December 2026 the
    authorize page only had to be https; review of kosli-dev/cli#1501 asked for one rule.
  - Metadata that names another origin for either is an error, "`<host>` does not offer 'kosli
    login' itself: its metadata sends a login to `<address>`, which is another address", and
    never a fall back to the device flow: it is a misconfiguration or worse, and a person quietly
    given a code would not learn of it. A server whose issuer differs from the address the person
    typed (`localhost` against `127.0.0.1`) therefore fails both logins, with that message.
  - A missing or unusable `authorization_endpoint`, or no `S256` in
    `code_challenge_methods_supported`, is the temporary fall back to the device flow above. A
    missing `device_authorization_endpoint` has no fallback to a fixed path: the host "does not
    offer 'kosli auth login'".
- **The token and revocation endpoints are still fixed** (`/oauth/token`, `/oauth/revoke`). Refresh
  runs inside ordinary commands, so discovering them needs a caching decision: open question below.
- **`golang.org/x/oauth2` does the client side** (`AuthCodeURL` with `S256ChallengeOption`,
  `Exchange` with `VerifierOption`, `GenerateVerifier`), with the HTTP client the device flow
  already hands it, so retries, the proxy and the user agent are shared. No hostname or device name
  is sent anywhere.
- **A redirect with the wrong `state` is refused and does not end the login** (11 December 2026,
  from review of kosli-dev/cli#1501; before that it ended the login, so any page in the browser
  that found the port could end a pending one). It is answered 400 "Bad Request" with no detail,
  never swapped, and does not take the one redirect: the CLI goes on waiting for the real one. All
  that is kept of it is one flag, and all it costs is one constant-time comparison, so a flood of
  them exhausts nothing. If the wait then times out, the message adds "and a redirect with a
  'state' that is not this login's was refused" (`login.ErrStateMismatch`, which is also an
  `ErrNoRedirect`). Ctrl+C is still just "the login was cancelled".
- **The listener answers one redirect**, the first with the right `state`. Another path or `Host`
  header is 404, another method 405, a request with neither `code` nor `error` 400, a second
  redirect 410; none of them ends the login. Headers over 16 KiB are refused.
- **The swap happens before the browser is answered**, so the page says "You are logged in" or
  "The login did not complete" truthfully. The page is fixed text; nothing from the request is put
  on it.
- **An `error` and `error_description` from the redirect are printed only when they look like what
  a server sends** (an error-code shape; printable text up to 256 characters).
- **The wait is five minutes**, for the redirect and the swap together, as the person may have to
  sign in first. It is a constant, not a flag.

### Open questions

- **Should the token and revocation endpoints come from the metadata too?** The device poll and
  the code swap could take `token_endpoint` from the fetch they already make. A refresh (at most
  once per access token's lifetime, about 15 minutes) would need either a fetch each time, which
  adds a way for an ordinary command to fail, or the two addresses kept in the stored login, which
  needs a rule for logins stored before the change and for an address that has moved. Revocation is
  one request per `kosli auth logout`. Both carry the refresh token, so the same-origin rule should
  apply.
- **What else is a remote session?** Not detected today: a container or dev container, WSL (where
  `DISPLAY` may be unset but a Windows browser can be opened), GitHub Codespaces and other remote
  editors (`CODESPACES`, `REMOTE_CONTAINERS`, `VSCODE_IPC_HOOK_CLI`), `mosh`, and `sudo` or `tmux`
  sessions that have lost the SSH variables. In each, the redirect is tried and the hint names
  `--device-code`.
- **Should the wait be a flag,** and is five minutes right?
- **Should the fallback for a host without the redirect say so** outside `--debug`?

---

## Next Steps

- [ ] Run `kosli auth login` against `make demo` of the server branch `8431-authorization-code-pkce`
      (the server handover's slice 7) in a real browser: authorize, Cancel, a reloaded tab, a
      sign-in on the way, and the real keychain
- [ ] Run `make test_integration`; only the login package and the login command tests have been
      run, with `-race`, and `make lint`
- [ ] Answer the open questions
- [ ] Remove the device-flow fallback for hosts without the redirect once every server has it
- [ ] Push and open a PR when the user says so
