# Auth and refresh verification

Run from the repository root:

```sh
verification/auth/run.sh -v
```

The fixed-seed suite takes a few seconds and passes on synchronized product
revision `80464bc`. No production files are changed. It binds only
loopback ports 17820–17822 and never opens a browser or the real Keychain.
Requirements: Go, Python 3, and `/usr/bin/curl`.

```text
Harness HTTP requests -> real server.Server -> real auth.Manager
                                              |
                                     mock Keychain session
                                              |
                          strict OAuth server + protected MCP endpoint
```

The fixtures provide RFC 9728 protected-resource metadata, RFC 8414 issuer
metadata, RFC 7591 registration, auto-approved authorization codes with checked
S256 PKCE, and one-use rotating refresh tokens. An `open` shim follows the local
authorization redirect with curl. Access tokens have a one-second TTL, inside
Go oauth2's ten-second early-refresh window. Refresh therefore needs no sleeps.
Expiry actions also explicitly invalidate previously issued resource tokens.

## Checks

- `TestSeededInterleavings`: four reproducible seeds, 48 operations each, 1–3
  accounts on one server, and waves of 1–8 concurrent harness requests. Operations include
  requests, explicit resource-token expiry, restart, login, and logout. Each
  completed step checks P1–P5. The reference performs its own registration,
  PKCE exchange, refresh, and direct protected-resource request without using
  the product's auth code. Its refreshes are deliberately serialized.
- `TestManagerLoginRefreshRestart`: calls `auth.Manager` directly, cancels the
  login context, refreshes, and recreates the manager using the same mock store.
- `TestSameUpstreamProfileIsolation`: two different browser identities use the
  *same* MCP URL and OAuth issuer, including concurrent calls and restarts.
  Each run checks that logout for a mistyped target returns 404 and that both
  configured sessions still serve requests.
- `TestRefreshRotationWithUnchangedAccessToken`: an issuer reissues an unchanged
  access-token string but rotates its refresh token. Both the direct reference
  and daemon must persist the latest refresh token and survive restart.
- `TestLogoutDuringRefresh`: a channel gate holds a refresh response until logout
  has deleted the saved session. The in-flight request may finish, but must not
  restore the session, including after restart.
- `TestLogoutDuringLogin`: a channel gate holds the authorization-code exchange
  until logout completes. The cancelled login must fail without storing a session.
- `TestOracleMutants`: test-only boundary mutations must be detected on the
  invariant, not a setup failure or timeout.

P1 checks successful requests for signed-in accounts and no unexpected browser
approvals. P2 counts every presented refresh token. P3 compares the stored token
with the authority's latest issued token after every operation. P4 scans response
bodies, response headers, activity API records, and captured structured logs for
all issued access tokens; the authority separately rejects leaked harness
Authorization. P5 checks the token's account against the requested account.

## Mutation doctor

These mutate observed protocol/state boundaries, not production source files:

| Mutant | Required detector |
| --- | --- |
| Delete a live session, recreate daemon, request | P1 sign-in-needed |
| Present the same refresh token twice | P2 reuse count |
| Restore a stale saved session after refresh | P3 newest-token persistence |
| Put an upstream access token in a harness response | P4 token leak |
| Send the harness Authorization directly to upstream | P4 inbound credential leak |
| Send personal's token to work's resource | P5 cross-account token |

### Credential-source mutation doctor

```sh
python3 verification/auth/doctor.py
```

This first requires the product tests and auth suite to pass, then runs 21
single-source mutations through temporary Go overlays. It never edits product
files, opens a real browser, or uses the real Keychain. Each mutation must fail
its named test, not compilation. Logs and overlay files remain in the printed
temporary directory, under `COATCHECK_AUTH_SCRATCH` when set.

The mutations cover raw query passthrough, query-independent token-origin binding,
and configured-query refusal; full-field persistence and
save retry; refresh/login logout fences; cached status and unavailable-store
reporting/retry; request, persisted-session and reconfigured origin checks;
invalid origins and malformed sessions; transient versus rejected refreshes;
startup warming; CLI sign-out; and pending-write state surviving reload.
All 21 were detected on the synchronized revision. The existing boundary-mutant
oracle above remains unchanged.

## Extended campaign

```sh
COATCHECK_AUTH_DURATION=10m verification/auth/run.sh -run '^TestFreshSeeds$' -timeout=11m -v
```

Each fresh seed is printed and can be replayed:

```sh
COATCHECK_AUTH_SEED=123 verification/auth/run.sh -run '^TestSeededInterleavings$' -v
```

Set `COATCHECK_AUTH_SCRATCH` to an existing or creatable scratch directory to keep
all temporary shim and build files there. Servers and generated files are cleaned
up when the test finishes. The extended campaign retains listeners across seeds
rather than rapidly closing and rebinding fixed ports.

## Fixture safety and limits

`keyring.MockInit()` is mandatory. go-keyring v0.2.8's mock itself uses an
unsynchronized map. Unmodified, cross-account refreshes can crash that mock with
`concurrent map writes`. The runner copies the pinned dependency into a temporary
build directory and adds a mutex to **only its mock provider**. A temporary Go
modfile points at that copy. Neither the module cache, the production Keychain
provider, nor the repository's module files change. Running this package without
the runner fails setup rather than silently exercising an unsafe mock.

This check covers the auth manager, vault persistence, authenticated proxy and
server login/logout wiring, synchronized at `80464bc`. Its direct-manager call
supplies the resource URL, and reference sessions store the same resource-origin
binding as real sign-ins. Removing the logout target check makes
`TestSameUpstreamProfileIsolation` fail on an unexpected 204. Removing either
account-identity fence makes the corresponding gated logout test fail.

Companion product tests in `internal/auth`, `internal/vault`, `internal/proxy`,
`internal/server`, and `cmd/coatcheck` cover full-field persistence, failed-save
retry, origin changes through API/reload/restart/CLI, byte-identical raw queries,
configured-query refusal, and 3,265 direct-versus-routed raw query cases including
literal hash plus malformed escapes (`x=#%` and `x=#%GG`). The `query-origin`
mutant restores passing the full outgoing URL to token lookup and must fail this
differential on a false 503. The remaining tests cover
credential-store errors, and transient-versus-rejected refresh failures. Sessions
without an origin binding require sign-in again. Status uses startup-loaded,
last-known state; it does not probe external Keychain changes on every request.

The fixture increases the test process's HTTP idle-connection pool so long runs
do not exhaust loopback ephemeral ports. It does not serialize product requests
or change token-source locking. Fixed-seed API steps are sequential; request
waves overlap each other, while the dedicated logout probe controls an in-flight
refresh explicitly. Restart recreates Manager/Server after a completed step; it
does not model a process crash between remote token issuance and local storage.
The protected MCP endpoint serves JSON-RPC tools/list replies, not a complete MCP
session implementation. This check does not cover real provider quirks, token
revocation policy, disk/Keychain failures, hostile upstream token reflection,
network partitions, multiple daemon processes, or real Keychain access controls.
