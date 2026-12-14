# Issue #8439: CLI: use the stored login, refreshing it, when no API token is given

> **Last updated:** 2026-12-09
> **Issue:** https://github.com/kosli-dev/server/issues/8439
> **Collaborators:** Graham Savage (engineer), Sami Alajrami (engineer), Claude (claude-opus-5-5)

---

## Problem Definition

`kosli auth login` (#8438, merged in kosli-dev/cli#1461) stores a login per host in the system
credentials store, but nothing uses it yet. When a command needs to authenticate and no API token
has been supplied, it should use the stored login for the host being called. See
[8438's handover](8438-cli-add-kosli-login-using-the-device-flow.md) for the stored entry's shape.

- `--api-token` and `KOSLI_API_TOKEN` take precedence: CI behaves exactly as before.
- A stored login for one host is never sent to another.
- An access token that has expired, or is about to, is refreshed first: the CLI swaps the refresh
  token for a new pair, stores both, and carries on unseen.

**The part that is easy to get wrong.** A refresh token works once. Two commands can refresh at
the same moment (a script, two terminals, `xargs`). Decided on 2026-12-03 (comment on the issue):
the CLI does **both** of

- a lock for the host around "read the store, refresh, store", so a second command waits and then
  finds the tokens the first stored, without calling the server;
- on `invalid_grant`, read the store again before giving up, and use a newer login if another
  process stored one.

The server will accept a used refresh token for 30 seconds (#8437), but the CLI must not depend on
that. A command that refreshed stores what it was given before anything else; a command that lost
the race uses the newer stored login and never writes its own stale copy over it.

**Done when**

- After `kosli auth login`, `kosli list environments --org <org>` works with no token configured, for
  each org the person belongs to.
- It still works after the access token has expired, without the person doing anything.
- With `KOSLI_API_TOKEN` set, the stored login is ignored.
- Ten commands started at once, with an expired access token, all succeed, and the login still
  works afterwards.
- When the refresh is refused, the command stops with the message #8441 defines ("Your Kosli login
  has expired. Run `kosli auth login`.").

---

## Plan

- [x] Slice 1: a command that needs a token and has none uses the stored login's access token for
      `--host`
- [x] Slice 2: refresh an expired or nearly expired access token, store the new pair; a refused
      refresh gives the #8441 message
- [x] Slice 3: a per-host lock around read-refresh-store, and a second read of the store on
      `invalid_grant`
- [ ] Try it against a server with the refresh grant (the next slice of #8437; not built yet)
- [ ] Removing the stored login when the refresh is refused (kosli-dev/server#8441) (out of scope)

---

## PRs & Branches

| Branch | PR | Status |
|--------|----|--------|
| `8439-use-stored-login` | kosli-dev/cli#1467 | open |

---

## Decisions Made

- **The stored login is looked up only where a command already requires a token**, the one check
  every authenticated command makes before running. Commands that do not authenticate (`status`,
  `fingerprint`, `version`) never touch the credentials store, and a command never refreshes a
  login it will not use.
- **No credentials store is the same as no login.** Most CI runners have none, and there the
  command fails with "--api-token is not set", exactly as before.
- **A dry run never reads the store.** Dry run is switched on by `KOSLI_API_TOKEN=DRY_RUN`, which
  is a token, so the stored login is never consulted and nothing is refreshed. (superseded by: the
  dry-run decision below; `--dry-run` and `KOSLI_DRY_RUN` switch it on with no token, as review
  of kosli-dev/cli#1467 found)
- **A dry run, however it is switched on, never uses the stored login.** Refreshing would send the
  refresh token to Kosli and rewrite the stored login, and a dry run promises to send nothing.
- **A refreshed login that cannot be stored is an error of its own**, not "no credentials store".
  The old refresh token is spent by then, so the login has ended, and the person has to be told
  why rather than see "--api-token is not set".
- **`kosli auth login` saves under the same host lock as a refresh**, so a refresh under way cannot
  write the previous account's login back over a new one. Where no lock can be taken, that race
  remains, but only within the duration of one refresh.
- **Refresh with a minute to spare**, so that a token does not run out while a command is using
  it. A login stored with no lifetime is never refreshed.
- **When to refresh is decided by the CLI, not `golang.org/x/oauth2`.** The library is handed only
  the refresh token, so it always refreshes when asked; its own 10-second margin plays no part.
- **The lock is a file per host in the user's cache directory, held with the operating system's
  lock** (`rogpeppe/go-internal/lockedfile`, the Go toolchain's own, already in the module graph).
  A process that dies lets go of it, and nobody else can take it first, as they could in a shared
  temp directory. If it cannot be taken, the command goes on without it and relies on the second
  read and the server's grace period.
- **A command that lost the race never writes to the store.** On `invalid_grant` it reads the store
  again and uses a newer login if one is there and still good; otherwise the login has ended.
- **The ended-login message is #8441's, in lower case and with no full stop**, to satisfy the
  linter's rules for error strings: "your Kosli login has expired. Run `kosli auth login`". A host other
  than the default is named with `--host`, because a bare `kosli auth login` would log in to the
  default one.
- **Removing the stored login when the refresh is refused is left to #8441**, which asks for it;
  `internal/security` still has no delete.

---

## Open Questions

- **A retried refresh can end a login.** `--max-api-retries` retries a refresh whose answer was
  lost; if the server had already used the token, the retry is refused. The server's 30-second
  grace period covers this. Should a refresh be sent once only?
- **The expired-login error is followed by the command's usage line**, because the 116 call sites
  of the token check turn the error into a string and append usage. Worth changing in #8441,
  which owns the message.
- **`--api-token`'s help says nothing about `kosli auth login`.** Left alone while `kosli auth login` was
  hidden; it is shown from #1512 on, so this is now worth doing.

---

## Next Steps

- [ ] Review the commits on `8439-use-stored-login`
- [ ] Run `make test_integration` where `KOSLI_API_TOKEN_PROD` and `OAUTH_SIGNING_KEY` are set
      (not run in the session that wrote this; the login and stored-login tests, `-race` on
      `internal/login`, `make lint` and cross-compiling for linux, windows and darwin all pass)
- [ ] When #8437's refresh grant lands, try the "Done when" list by hand against `make demo`
