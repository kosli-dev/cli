# Issue #8441: CLI: tell the user when a login has expired

> **Last updated:** 2026-12-09
> **Issue:** https://github.com/kosli-dev/server/issues/8441
> **Collaborators:** Sami Alajrami (engineer), Claude (claude-opus-5-5)

---

## Problem Definition

A stored login lasts a working day at most, so it will end often. When it has, the first command
of the morning should fail with "Your Kosli login has expired. Run `kosli login`.", not with an
error that looks like a permissions problem.

An expired access token is not the end of a login: the CLI refreshes it unseen (#8439). A login
has ended when the refresh is refused with `invalid_grant`: it reached its end, was revoked, or
the person's session at their identity provider is no longer valid (#8434).

**Done when**

- A refused refresh produces that message, and the stored login is removed.
- A server that cannot be reached during a refresh is reported as that, and the stored login is
  kept.
- A 403 from an org that refuses personal credentials (#8483) passes the server's message on. It
  is not reported as an expired login, since `kosli login` would not help.
- A rejected `--api-token` or `KOSLI_API_TOKEN` keeps its current message, for the same reason.

**Already in place from #8439** (kosli-dev/cli#1467): a refused refresh stops the command with
the message, worded "your Kosli login has expired. Run `kosli login`" (lower case, no full stop,
for the linter), naming `--host` for a host other than the default. See
[8439's handover](8439-cli-use-the-stored-login-refreshing-it-when-no-api.md).

---

## Plan

- [x] Slice 1: a refused refresh removes the stored login (PR #1480)
- [x] Slice 2: a server that cannot be reached during a refresh is reported as that, and the login kept (PR #1480)
- [ ] Slice 3: the expired-login message is not followed by the command's usage line (PR #1481)
- [ ] Slice 4: a 403 from the org and a rejected `--api-token` keep the server's message

---

## PRs & Branches

| Branch | PR | Status |
|--------|----|--------|
| `8441-login-expired` | kosli-dev/cli#1480 | open |
| `8441-login-error-without-usage` | kosli-dev/cli#1481 | open (stacked on #1480) |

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

---

## Next Steps

- [ ] Slice 4: check what a 403 from #8483 and a 401 for a rejected `--api-token` print today

---

## Open Questions

- **A 401 on an API call made with the stored login's access token** is not covered by the issue's
  "Done when": access tokens are not stored or revocable, so it should be rare. Should it give the
  expired-login message?
