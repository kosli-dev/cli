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

- [ ] Slice 1: a refused refresh removes the stored login
- [ ] Slice 2: a server that cannot be reached during a refresh is reported as that, and the login kept
- [ ] Slice 3: the expired-login message is not followed by the command's usage line
- [ ] Slice 4: a 403 from the org and a rejected `--api-token` keep the server's message

---

## PRs & Branches

| Branch | PR | Status |
|--------|----|--------|
| `8441-login-expired` | — | in progress |

---

## Decisions Made

_No decisions recorded yet._

---

## Next Steps

- [ ] Slice 1: remove the stored login when the refresh is refused
