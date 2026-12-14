# Issue #8440: CLI: add `kosli logout` and show who is logged in

> **Last updated:** 2026-12-09
> **Issue:** https://github.com/kosli-dev/server/issues/8440
> **Collaborators:** Sami Alajrami (engineer), Claude (claude-opus-5-5)

---

## Problem Definition

`kosli auth login` (#8438) stores a login per host, and #8439 uses and refreshes it. Nothing ends one.
`kosli auth logout` should revoke the stored refresh token on the server and delete the stored login;
if the server cannot be reached, it still deletes the local copy and says the login was not
revoked. A second part shows the current login: which user, which host, and when it ends.

The server's revocation endpoint is `POST /oauth/revoke` (kosli-dev/server#8667, stacked on
#8666), as RFC 7009 has it: the refresh token is sent as `token`, not as `refresh_token` as the
contract in #8437 first said.

An access token cannot be cancelled: one issued just before the logout is accepted until it
expires. The help text says so, as the issue asks, and does not claim the logout is instant.

**Done when**

- After `kosli auth logout`, nothing is stored for the host, and the refresh token no longer works.
- The status output shows when the login ends, which is not the expiry of the access token.
- The status output never prints a token.

---

## Plan

Branch `8440-kosli-logout`, stacked on `8439-use-stored-login` (kosli-dev/cli#1467), whose lock
and stand-in server it uses.

- [x] Slice 1: `kosli auth logout` revokes the stored refresh token and deletes the stored login
- [x] Slice 2: a host that cannot be reached, or refuses: the local copy is deleted anyway, and
      the command says the login was not revoked
- [x] Slice 3: the host's lock is held while logging out, so a refresh running at the same time
      cannot store the login again
- [x] Slice 4: store when the login ends, from the server's `refresh_token_expires_in`
      (kosli-dev/server#8682), as `ends_at`. Branch `8440-kosli-whoami`
- [x] Slice 5: a hidden `kosli auth whoami` shows the user, the host and when the login ends.
      Branch `8440-kosli-whoami`
- [ ] Try it against `make demo` once kosli-dev/server#8666 and #8667 are merged

---

## PRs & Branches

| Branch | PR | Status |
|--------|----|--------|
| `8440-kosli-logout`, on `8439-use-stored-login` | kosli-dev/cli#1468 | draft; slices 1–3 |
| `8440-kosli-whoami`, on `8440-kosli-logout` | kosli-dev/cli#1473 | open; slices 4–5 |
| server: `8440-login-ends` | kosli-dev/server#8682 | merged; adds `refresh_token_expires_in` |

---

## Decisions Made

Claude's, while building slices 1–3. Not yet confirmed.

- **`kosli auth logout` was hidden while `kosli auth login` was** (both are shown from #1512 on), and like it logs out of one host at a time.
  It is not excluded from per-host runs: unlike `auth login`, it waits for nobody.
- **With nothing stored it says "Not logged in to <host>." and succeeds**, asking the host
  nothing, so logging out twice is harmless.
- **A logout that could not revoke exits with an error**, after deleting the local copy, so a
  script can tell that a copy elsewhere may still work. This covers a host that refuses, not only
  one that cannot be reached.
- **An interrupted logout removes nothing**: the person stopped it.
- **A stored entry that cannot be read is removed without asking the host**: there is no refresh
  token in it to revoke. `Load` reports it as `UnreadableError` (same message as before).
- **The logic is `login.Logout`, under the host's lock**, and the command only words the outcome.
  Without the lock, a logout during a refresh removed the old login, revoked it (ending the new
  one on the server), and the refresh then stored the dead new one.
- **The revocation request is made by hand**: `golang.org/x/oauth2` has no revocation. It sends
  `token`, `token_type_hint=refresh_token` and `client_id`, and takes any 200 as revoked.
- **The server says when a login ends** (kosli-dev/server#8682): both token responses carry
  `refresh_token_expires_in`, the name GitHub uses, in whole seconds rounded down. The CLI
  stores it as `ends_at`; a refresh whose answer lacks it keeps the stored end, and an unknown
  end is left out of the stored entry (`omitzero`), so older entries read the same.
- **The status command is `kosli auth whoami`** (Sami, 2026-12-09, "for now"). It reads the store
  only and asks the host nothing. It fails when not logged in or the login has ended (the
  ended case reuses #8441's wording); it shows the end in local time and the time left
  rounded down; it says when an API token is set, as commands then use it instead.
- **`auth logout` is in the empty-flag audit's coverage file** (it has no flags of its own); the audit
  runs only the commands its hand-edited `spec.json` names, so it never logs anyone out.

---

## Open Questions

- **`kosli auth whoami` is the name for now**; it may become `kosli auth login status` before unhiding.
- **No `--output json` for `auth whoami` yet**; a later slice if scripts need it.

---

## Next Steps

- [ ] Review the commits on `8440-kosli-logout`
- [ ] Review kosli-dev/cli#1473 after #1468 merges
- [ ] Once #8682 is deployed, check `kosli auth whoami` shows the end after a login and after a refresh
- [ ] After #8666 and #8667 merge, try logging in, refreshing and logging out against `make demo`
