# Auth and refresh verification

Run from the repository root:

```sh
verification/auth/run.sh -v
```

The fixed-seed suite takes a few seconds. It intentionally exits nonzero on
existing product defects. No production files are changed. It binds only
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
  profiles, and waves of 1–8 concurrent harness requests. Operations include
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
  access-token string but rotates its refresh token. The direct reference passes.
  The daemon fails P3, then reuses the stale refresh token after restart (P2) and
  returns sign-in-needed to an already signed-in harness (P1).
- `TestLogoutDuringRefresh`: a channel gate holds a refresh response until logout
  has deleted the saved session. The completed refresh saves the session again;
  restart then restores that session. This is labeled QUESTION because the
  round's anchors do not explicitly define logout versus an in-flight refresh.
- `TestOracleMutants`: test-only boundary mutations must be detected on the
  invariant, not a setup failure or timeout.

P1 checks successful requests for signed-in profiles and no unexpected browser
approvals. P2 counts every presented refresh token. P3 compares the stored token
with the authority's latest issued token after every operation. P4 scans response
bodies, response headers, activity API records, and captured structured logs for
all issued access tokens; the authority separately rejects leaked harness
Authorization. P5 checks the token's account against the requested profile.

## Mutation doctor

These mutate observed protocol/state boundaries, not production source files:

| Mutant | Required detector |
| --- | --- |
| Delete a live session, recreate daemon, request | P1 sign-in-needed |
| Present the same refresh token twice | P2 reuse count |
| Restore a stale saved session after refresh | P3 newest-token persistence |
| Put an upstream access token in a harness response | P4 token leak |
| Send the harness Authorization directly to upstream | P4 inbound credential leak |
| Send personal's token to work's resource | P5 cross-profile token |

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
unsynchronized map. Unmodified, cross-profile refreshes can crash that mock with
`concurrent map writes`. The runner copies the pinned dependency into a temporary
build directory and adds a mutex to **only its mock provider**. A temporary Go
modfile points at that copy. Neither the module cache, the production Keychain
provider, nor the repository's module files change. Running this package without
the runner fails setup rather than silently exercising an unsafe mock.

The logout target check covers `internal/server/server.go` (`Server.logout`),
last synchronized at `75e3ba9`. Removing the target check makes
`TestSameUpstreamProfileIsolation` fail on an unexpected 204.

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
