# Issue #8439: CLI: use the stored login, refreshing it, when no API token is given

> **Last updated:** 2026-12-08
> **Issue:** https://github.com/kosli-dev/server/issues/8439
> **Collaborators:** Graham Savage (engineer), Sami Alajrami (engineer), Claude (claude-opus-5-5)

---

## Problem Definition

`kosli login` (#8438, merged in kosli-dev/cli#1461) stores a login per host in the system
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

- After `kosli login`, `kosli list environments --org <org>` works with no token configured, for
  each org the person belongs to.
- It still works after the access token has expired, without the person doing anything.
- With `KOSLI_API_TOKEN` set, the stored login is ignored.
- Ten commands started at once, with an expired access token, all succeed, and the login still
  works afterwards.
- When the refresh is refused, the command stops with the message #8441 defines ("Your Kosli login
  has expired. Run `kosli login`.").

---

## Plan

- [ ] Slice 1: a command that needs a token and has none uses the stored login's access token for
      `--host`
- [ ] Slice 2: refresh an expired or nearly expired access token, store the new pair; a refused
      refresh gives the #8441 message
- [ ] Slice 3: a per-host lock around read-refresh-store, and a second read of the store on
      `invalid_grant`
- [ ] Removing the stored login when the refresh is refused (kosli-dev/server#8441) (out of scope)

---

## PRs & Branches

| Branch | PR | Status |
|--------|----|--------|
| `8439-use-stored-login` | — | in progress |

---

## Decisions Made

_No decisions recorded yet._

---

## Next Steps

- [ ] Slice 1
