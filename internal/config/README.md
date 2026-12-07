# Config validation checks

Synchronized with product commit `a5b9c18`.

```sh
go test ./internal/config -count=1 -v
go test -race ./internal/config -count=1
```

Node.js is required for `TestAcceptedURLsParseInWHATWG`. The check sends a fixed
6,120-URL corpus to Node's WHATWG `URL` parser and compares each result with
`Config.SetServer`. Every URL accepted by config must parse in the browser.
The corpus covers schemes, ports, IP literals, trailing dots, numeric final
labels (including bare `0x`), IDN/punycode, malformed hosts and userinfo. Seed 42
fixes the order. It uses no network, browser or Keychain.

The boundary tables separately assert loopback listen addresses and port limits,
HTTP restricted to loopback upstreams, reserved server names and account names, and loud
Load failures that name the invalid entry and leave the file untouched.
`TestServerAccounts` checks omitted-account defaults, nonempty and unique account
lists, server/account resolution, and idempotent account addition. The server
model probe also checks the one-line refusal of profiles-shaped configs.

The accepted hostname subset is intentionally conservative. IDN/punycode,
underscores and digit-led final DNS labels are refused even when WHATWG can
parse them. This is a one-way safety check, not an implementation of WHATWG host
parsing or a requirement to accept every browser URL. It does not resolve DNS,
test real listener binding, or exercise upstream connections.
