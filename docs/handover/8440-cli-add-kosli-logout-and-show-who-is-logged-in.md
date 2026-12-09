# Issue #8440: CLI: add `kosli logout` and show who is logged in

> **Last updated:** 2026-12-08
> **Issue:** https://github.com/kosli-dev/server/issues/8440
> **Collaborators:** Sami Alajrami (engineer), Claude (claude-opus-5-5)

---

## Problem Definition

`kosli login` (#8438) stores a login per host, and #8439 uses and refreshes it. Nothing ends one.
`kosli logout` should revoke the stored refresh token on the server and delete the stored login;
if the server cannot be reached, it still deletes the local copy and says the login was not
revoked. A second part shows the current login: which user, which host, and when it ends.

The server's revocation endpoint is `POST /oauth/revoke` (kosli-dev/server#8667, stacked on
#8666), as RFC 7009 has it: the refresh token is sent as `token`, not as `refresh_token` as the
contract in #8437 first said.

An access token cannot be cancelled: one issued just before the logout is accepted until it
expires. The help text says so, as the issue asks, and does not claim the logout is instant.

**Done when**

- After `kosli logout`, nothing is stored for the host, and the refresh token no longer works.
- The status output shows when the login ends, which is not the expiry of the access token.
- The status output never prints a token.

---

## Plan

Branch `8440-kosli-logout`, stacked on `8439-use-stored-login` (kosli-dev/cli#1467), whose lock
and stand-in server it uses.

- [x] Slice 1: `kosli logout` revokes the stored refresh token and deletes the stored login
- [x] Slice 2: a host that cannot be reached, or refuses: the local copy is deleted anyway, and
      the command says the login was not revoked
- [x] Slice 3: the host's lock is held while logging out, so a refresh running at the same time
      cannot store the login again
- [ ] Slice 4: show who is logged in (user, host, when the login ends). Later, in its own pull
      request; blocked until the server says when a login ends (see Open Questions)
- [ ] Try it against `make demo` once kosli-dev/server#8666 and #8667 are merged

---

## PRs & Branches

| Branch | PR | Status |
|--------|----|--------|
| `8440-kosli-logout`, on `8439-use-stored-login` | kosli-dev/cli#1468 | draft; slices 1–3 |

---

## Decisions Made

Claude's, while building slices 1–3. Not yet confirmed.

- **`kosli logout` is hidden while `kosli login` is**, and like it logs out of one host at a time.
  It is not excluded from per-host runs: unlike `login`, it waits for nobody.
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
- **`logout` is in the empty-flag audit's coverage file** (it has no flags of its own); the audit
  runs only the commands its hand-edited `spec.json` names, so it never logs anyone out.

---

## Open Questions

- **The CLI cannot show when a login ends.** The server's token responses carry `expires_in` for
  the access token only, and the 24 hours of a login are counted on the server from when it
  began. The status output needs the server to say it: for example a `refresh_token_expires_in`
  (the name GitHub uses) on the device grant's and the refresh grant's responses, which the CLI
  would store. The other way, the CLI assuming 24 hours from its own login time, would put the
  server's rule in the client. Needs a decision, and a change to kosli-dev/server#8437's contract.
- **What the status command is called**: `kosli login status`, `kosli whoami`, or something else.

---

## Next Steps

- [ ] Review the commits on `8440-kosli-logout`
- [ ] Decide how the CLI learns when a login ends, then build slice 4
- [ ] After #8666 and #8667 merge, try logging in, refreshing and logging out against `make demo`
