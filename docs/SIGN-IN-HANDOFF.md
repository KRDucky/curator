# No sign-in for local addresses, and the reverse proxy setting

Owner: Claude. Branch `local-sign-in`, on `main`. No migration: it's the row `access` in `settings`. The rules are in DESIGN.md "Security baseline".

## For the UI

- `GET /api/v1/session` has a new field `local`: true if the visitor is in without a password. "Sign out" does nothing then, so hide it.
- `GET /api/v1/sign-in` → `{noPassword, proxies: [], proxiesFrom: "settings"|"environment", hosts: [], you: {address, proxied, local, reason}}`. `you` tells what the setting does for this visitor, also while it's off: show the address, and the reason if there is one.
- `POST /api/v1/sign-in {noPassword, proxies, hosts, password}` → 200 with the same answer. The password is always needed, also from a visitor that is in without one. 401: wrong password. 429: too many tries. 422: a proxy or name that can't be used, or a change that would shut the user out at once.
- With `proxiesFrom: "environment"` the proxies are read-only; send them back unchanged. `proxyCount` in `/preferences` still counts only the environment's.

## Tested

- `internal/auth/local_test.go`, `internal/server/sign_in_test.go`; each of 17 rules was removed once to see a test fail.
- The built image behind nginx, with visitors on a private and on a public (TEST-NET) Docker network: with and without the proxy in the list, a forged `X-Forwarded-For`, and the published port.

## Limits

- On Docker Desktop, rootless Docker, or behind a published port that hides addresses, everybody looks like the gateway, so everybody needs the password.
- LAN devices that use a public IPv6 address need the password.
- An unlisted proxy that sends no headers, uses HTTP/1.1 and also hides the name it was asked for can't be told from a local visitor. nginx since 1.29.7 does all three with nothing but a `proxy_pass` line. So the page must say beside the setting: "If a reverse proxy leads to Curator, list it here first. Otherwise visitors from the internet may get in without a password."
- A listed name counts only through a listed proxy. Whoever opens that name directly needs the password.
- Tailscale visitors need the password, over IPv4 and IPv6.
- Only the IPv4 default gateway is read; others are known by their address ending in 1.
- The page isn't built. Service keys (#82) are not affected.
