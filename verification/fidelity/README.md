# Passthrough fidelity check

Invariant: a client's transcript through coatcheck equals its direct transcript,
except the request Authorization, Cookie and Origin headers.

```
official go-sdk client ── direct ──────────────┐
                                            ├─ official go-sdk HTTP server
official go-sdk client ── server.Server ──────┘
       │                                           │
       └─ response bytes + SDK callbacks            └─ incoming requests
                          compare transcripts
```

## Run

From the repository root:

```sh
go test ./verification/fidelity -count=1 -v
```

This is a measurement check, synchronized with product revision `0faf94f`.
**TestQueryFidelity** passes. The full suite still exits nonzero for
**TestLiteralResponseHeaders**, an unresolved anchor-scope question rather than
an application defect. A typical full run takes less than one second after
compilation. Fixed seeds are 1, 7, 42 and 20250326.

Run the passing end-to-end checks, the direct reference and the mutant doctors:

```sh
go test ./verification/fidelity -run 'TestFidelity|TestReference|TestDoctors' -count=1 -v
```

Run a fresh-seed campaign:

```sh
go test ./verification/fidelity -run '^TestFreshSeeds$' -fidelity-soak=10m -timeout=12m -v
```

The log prints the initial seed, every subsequent seed and the final count.
The campaign starts at most ten seeds per second to avoid exhausting host
TCP ephemeral ports. The pacing ticker does not participate in any assertion.
Reproduce a campaign seed by adding it to the fixed seed list in TestFidelity.
The campaign measures the query-free end-to-end invariant. The two separate
literal-anchor probes remain reproducible regardless of campaign seed.

This check uses the root Go module (synced with `0faf94f`), the pinned official
Go SDK v1.9.0, and the existing keyring dependency.

## What is compared

Each run creates a fresh official Streamable HTTP server, SDK client, connection
pool and session. The routed run builds `internal/server.Server` in-process with
one unauthenticated server/account. `keyring.MockInit` prevents real Keychain
access. All listeners use `httptest` loopback listeners and close before return.
Ports 17810 and 17811 are reserved for this check. Run its commands serially.
Using fixed, non-ephemeral listener ports avoids occasional loopback dial
collisions seen when repeatedly creating random-port fixtures.
No browser or external MCP service is involved.

Each seed shuffles list/read/get operations and supplies deterministic text with
Unicode, quotes, a backslash and a newline. A resource also contains a NUL byte.
The sequence covers:

- MCP initialize and initialized; fixed, seed-specific session IDs.
- Tools list; echo, progress, sampling, list-change and added-tool calls.
- A missing-tool JSON-RPC error.
- Resource list/read and prompt list/get.
- Progress notifications with a progress token and custom request metadata.
- A sampling request from server to client and the client's reply.
- A tools/list_changed notification on the standalone GET SSE stream.
- Exactly one DELETE on client close, including the same session header.

The transcript retains upstream request methods, raw queries, application
headers and exact bodies; downstream statuses, headers, exact JSON/SSE bytes;
and SDK-visible results, notifications and sampling messages. Independent HTTP
exchanges are sorted because stream completion order is not an application
ordering guarantee. Bytes and notification order within each SSE response stay
unchanged. Progress callback completion and list_changed delivery use explicit
channel barriers before the next application operation.

### HTTP transport qualification

Only Authorization/Cookie/Origin are allowed application-level differences.
The route's destination Host/path are not compared: replacing those identifies
the configured upstream. Dates are generated independently by net/http and are
excluded. These are measurement normalizations, not permission to rewrite
application values.

The SDK sends `Connection: keep-alive` on SSE responses. Go's ReverseProxy removes
it. RFC 9110 section 7.6.1 requires intermediaries to remove hop-by-hop Connection
headers. **TestLiteralResponseHeaders** deliberately retains that difference and
fails, keeping the literal shared anchor visible. **TestFidelity** compares
end-to-end application headers without Connection. The anchor owner should
explicitly decide whether HTTP-required hop-by-hop changes are in scope.

## Event-driven streaming doctor

The progress tool sends event 1 and cannot finish until the client's progress
handler acknowledges receiving it through a channel. The handler records whether
the server had already marked the tool complete. Event 2 has another callback
barrier. No sleep or latency threshold decides success.

Three test-only mutants must be rejected on the measured property, not an error
or timeout:

| Mutant | Required rejection |
| --- | --- |
| Delete X-Fidelity-Request before routing | Upstream request transcript differs |
| Rewrite `value-` to `MUTANT` in bodies | Exact body/result transcript differs |
| Buffer the progress response until handler return | First progress arrives after tool completion |

The buffering mutant releases the server's gate when its fake Flush is called,
without forwarding bytes. This test-only escape makes the buffered stream finite:
the verdict is an observed completion-order violation, not a deadlock timeout.
The unmutated stream still requires the real client's acknowledgment.

## Finding and question

**Resolved finding: client URL query parameters reach upstream.**

Shortest reproduction:

```sh
go test ./verification/fidelity -run '^TestQueryFidelity$' -count=1 -v
```

Direct and routed requests both retain
`cursor=client%2Fvalue&extension=1` on initialize, subsequent requests and DELETE.
Configured upstream URLs with non-empty queries are refused.
`TestRawQueryPassthrough` in `internal/proxy` checks byte-identical harness queries,
including semicolons, malformed escapes, invalid UTF-8, empty names and empty
pairs. `TestRawQueryDifferential` checks 3,265 queries through direct and routed
HTTP listeners, including `x=#%` and `x=#%GG`. Token-origin binding uses only the
configured upstream scheme and authority, never the harness query. `TestUpstreamQueryRejected` in `internal/config` checks query refusal.
Restoring query overwrite or removing query refusal fails the mutation doctor.

**Question: does the literal fidelity anchor include hop-by-hop headers?**

`TestLiteralResponseHeaders` shows `Connection: keep-alive` present direct and
absent through coatcheck. This is standard ReverseProxy behavior, not a claim of
an MCP interoperability bug. Do not silently expand the three application-header
exceptions to cover it; settle the scope explicitly.

## Optional official conformance run

The published `@modelcontextprotocol/conformance@0.1.16` server suite was also
run against the official go-sdk v1.9.0 `conformance/everything-server` fixture,
first directly and then through an in-process coatcheck server with a mocked
keyring. Both runs passed all 30 scenarios and 40 checks, including progress,
sampling, elicitation, multiple SSE streams, resource subscriptions and DNS
rebinding protection. No product changes or JavaScript dependencies are needed
for the committed differential check.

This is a result for that pinned published release, not a claim about the current
conformance repository HEAD or every protocol revision. Its passing result does
not test configured-query refusal or malformed harness queries.

## Limits

This checks a stateful, uncompressed HTTP/1.1 fixture with protocol 2025-11-25.
It does not cover auth/refresh, resumable SSE/EventStore, network failures,
reconnection, concurrent clients, oversized or chunked uploads, HTTP/2, gzip,
trailers, latency budgets or arbitrary extension methods. The seeded generator
varies order and payloads, not every protocol shape. A passing query-free
campaign does not replace the separate raw-query tests or settle the hop-by-hop
question.
