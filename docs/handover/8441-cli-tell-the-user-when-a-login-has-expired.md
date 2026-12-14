# Issue #8441: CLI: tell the user when a login has expired

> **Last updated:** 2026-12-10
> **Issue:** https://github.com/kosli-dev/server/issues/8441
> **Collaborators:** Sami Alajrami (engineer), Claude (claude-opus-5-5)

---

## Problem Definition

A stored login lasts a working day at most, so it will end often. When it has, the first command
of the morning should fail with "Your Kosli login has expired. Run `kosli auth login`.", not with an
error that looks like a permissions problem.

An expired access token is not the end of a login: the CLI refreshes it unseen (#8439). A login
has ended when the refresh is refused with `invalid_grant`: it reached its end, was revoked, or
the person's session at their identity provider is no longer valid (#8434).

**Done when**

- A refused refresh produces that message, and the stored login is removed.
- A server that cannot be reached during a refresh is reported as that, and the stored login is
  kept.
- A 403 from an org that refuses personal credentials (#8483) passes the server's message on. It
  is not reported as an expired login, since `kosli auth login` would not help.
- A rejected `--api-token` or `KOSLI_API_TOKEN` keeps its current message, for the same reason.

**Already in place from #8439** (kosli-dev/cli#1467): a refused refresh stops the command with
the message, worded "your Kosli login has expired. Run `kosli auth login`" (lower case, no full stop,
for the linter), naming `--host` for a host other than the default. See
[8439's handover](8439-cli-use-the-stored-login-refreshing-it-when-no-api.md).

---

## Plan

- [x] Slice 1: a refused refresh removes the stored login (merged in #1480)
- [x] Slice 2: a server that cannot be reached during a refresh is reported as that, and the login kept (merged in #1480)
- [x] Slice 3: the expired-login message is not followed by the command's usage line (merged in #1481)
- [x] Slice 4: a 401 to the stored login says it has expired; a 403 from the org and a rejected `--api-token` keep the server's message (merged in #1486)
- [ ] Slice 5: a 401 to the stored login refreshes it and sends the request once more before saying it has expired (PR #1491, on top of #1490)

---

## PRs & Branches

| Branch | PR | Status |
|--------|----|--------|
| `8441-login-expired` | kosli-dev/cli#1480 | merged |
| `8441-login-error-without-usage` | kosli-dev/cli#1481 | merged |
| `8441-api-401-login-expired` | kosli-dev/cli#1486 | merged |
| `fix/login-token-per-request` | kosli-dev/cli#1490 | open |
| `8441-retry-401-and-docs` | kosli-dev/cli#1491 | open (stacked on #1490) |

---

## Decisions Made

- **Only the login that was refused is removed.** If another process stored a newer login while
  the refresh was under way, it is left alone, even when it too needs refreshing: it is not known
  to have ended.
- **A login that cannot be removed has still ended.** The command reports the expired login
  either way; the next command finds the login ended in the same way and tries again.
- **A refresh that reached no server says the login was kept**, so the person knows to retry rather
  than log in again. So does a refresh refused with anything but `invalid_grant`, which is the only
  answer that ends a login.
- **An ended login is removed only by a command holding the host's lock.** Without it, a login
  stored by another process just before the removal would be lost; the ended one is left for the
  next command, which reports it as expired again.
- **Any failure to read the store after a refused refresh is still reported as an expired login.**
  The refused login has ended either way; only a newer login that cannot be read could be lost,
  and saying "your keychain is locked" would not tell the person to log in again.
- **Any error from using the stored login is shown without the command's usage line**, since no flag
  of the command would fix it; the token check's other errors, such as "--api-token is not set",
  keep it.
- **A 401 to a command that sent the stored login gives the expired-login message, but keeps the
  login stored.** Only a refused refresh shows that a login has ended; a 401 to a fresh access
  token could have other causes, such as the server changing its signing key, after which a refresh
  would still work. `kosli auth login` replaces the stored login either way (superseded by: the
  refresh-and-retry decision below, for the 401 that follows a renewal).
- **The 401 is recognised where every command's error is reported, not in each command**, so no
  command can forget it. An error a command turns into text before returning it is not recognised.
- **A 401 to the stored login's access token refreshes the login and sends the request once more.**
  A token rejected before its expiry may be put right by a refresh, and the person should not be
  sent to `kosli auth login` for something the CLI can fix. Only when the refresh is refused, or the new
  token is rejected too, does the command say the login has expired; the login is removed only in
  the first case, since only a refused refresh shows it has ended.
- **A rejected token is renewed only when it is the stored login's.** Kosli's HTTP client also sends
  bearer tokens to other services; renewing on their 401 would send the Kosli login to them.
- **Renewal is part of the per-request token source (#1490), not a separate path.** The token a
  request carries is the source's at send time, so only the source knows which token Kosli
  rejected, and a renewal has to replace the login the source keeps, or every later request would
  send the rejected token again.

---

## Next Steps

- [ ] Run `make test_integration` with the local server up (the multi-host suite needs it)
- [ ] Try the "Done when" list by hand against `make demo`

---

## Open Questions

_None open._ (The question of refreshing and retrying on a 401 is answered by slice 5.)
