# Performance anchors

This check measures the Performance anchor without changing product code. It
prints each gated measurement and its limit, runs every subtest even if another
fails, and exits **1** if any limit is missed. A setup failure also exits 1; inspect
the failing assertion before calling it a product finding.

## Run

Set `COATCHECK_BENCH_DIR` to your allocated scratch directory, then run:

```sh
bench/run.sh --scratch "$COATCHECK_BENCH_DIR" --port 17830
```

The baseline takes about 40 seconds, plus build time. Synchronized product
revision `5b944ad` passes every anchor, including real-daemon `/api/status` with
30 servers. Mock-Keychain microbenchmarks were rerun at `a3e1da8`; the full runner
was not rerun because it reads the real Keychain. A measured run had status maximum 0.71 ms (previously 456.67 ms).
The limit remains 20 ms, including the first request; no limit was relaxed.

Requirements: the Go version in `go.mod`, macOS `ps` and Keychain access, and the
existing embedded `web/dist` assets needed by the normal binary build. Python 3 is
needed only for mutants. `--port` reserves three consecutive loopback ports:
real daemon at the base port, mock upstream at base+1, in-process router at base+2.
Do not run this suite concurrently on the same ports. All files, including the
built binary, isolated config, daemon log and overlays, go in the scratch directory.
The runner stops and waits for only the daemon it started.

Ordinary tests skip the measurement run. Go microbenchmarks remain available:

```sh
go test ./bench
go test ./bench -run '^$' -bench 'BenchmarkJSON|BenchmarkStatus' -benchtime=1000x
go test ./bench -run '^$' -bench BenchmarkSSE -benchtime=1x
```

The status microbenchmark uses a mock Keychain. It is **not** a substitute for the
real-Keychain latency gate. SSE benchmark iterations each contain 1,000 events;
`ns/event` includes the receipt acknowledgement and stream setup, whereas the
runner's per-event latency only measures send-to-receive.

## Invariants and method

```text
JSON / SSE / load:
  harness client ──direct─────────────► JSON/SSE mock
                 └─► server.Server ──► same mock

Startup:
  built coatcheck serve ──► read-only Keychain lookup × 30 ──► cached state

RSS / status:
  runner ──ps / GET /api/status──► built coatcheck serve ──► cached state
```

| Property | Gate | Measurement |
| --- | --- | --- |
| JSON added p50 | <= 0.5 ms | 10,000 paired direct/proxy requests after 200 warm pairs |
| JSON added p99 | <= 2 ms | Nearest-rank percentile of individual proxy-minus-direct durations |
| SSE event forwarding | Each event <= 1 ms | Maximum send-to-receive time over 1,000 proxied events |
| Load correctness | 0 errors | 6 client workers, each rotating through all 30 configured routes |
| Load added p99 | <= 5 ms | 1,500 paired requests, 50 proxied arrivals/s over 30 seconds |
| Idle RSS | <= 30 MB | Maximum of five `ps -o rss` samples of the actual built daemon |
| Resource growth | Goroutine and TCP deltas <= 0 | Warmed in-process counts before/after 10,000 proxied requests |
| Status | Each call <= 20 ms | Maximum of 10 calls to the real daemon with 30 configured servers |

- JSON uses a minimal no-auth MCP-shaped `tools/list` request and validates the
  entire fixed JSON response, not just HTTP success. Direct and proxy request
  order alternates. A third direct request provides a direct/direct control.
  Percentiles are calculated from paired differences, not differences of
  independently calculated percentiles. Negative differences are not clamped.
- All 30 configured route entries use one localhost mock upstream. Six persistent
  worker goroutines own six independent HTTP clients/transports. A ticker schedules
  50 **proxied** requests/s; paired direct controls add another 50 upstream
  requests/s. Clients complete their queued work before the run ends. Elapsed
  duration is printed so scheduling delays are visible. The `perf-load=1` query
  marker identifies load traffic for the error-injection doctor; the normal
  router forwards it unchanged. Configured upstream queries are refused.
- SSE events contain monotonic elapsed timestamps from the shared test-process
  clock. Timing starts immediately before the upstream writes each event and ends
  when the client scans its data line. Each client receipt releases the next
  event through a channel. There are no sleeps to guess when an event arrived.
  Direct p50/p99/max and proxy p50/p99/max are printed. The gate conservatively
  uses absolute proxied delay, not just the difference from direct delay. The
  direct maximum is also checked against 1 ms as a harness reference. This tests
  SSE transport forwarding, not MCP session semantics or first-byte setup delay.
- The in-process `server.Server` uses `keyring.MockInit()` and no auth sessions.
  Its text logger still formats calls but writes to `io.Discard`, excluding OS
  log-output cost. Its real upstream transport and localhost networking remain
  on the measured path. The separately built daemon uses its normal logger.
- Resource counts include the mock, router, and client connections in the same
  process. `ConnState` counts accepted TCP connections on both listeners. The
  warmed direct/client/upstream keep-alive connections stay open during both
  snapshots. GC runs before each goroutine snapshot; the check allows up to two
  seconds of scheduler yields for request-finalization goroutines to return to
  baseline. It neither closes connections to conceal growth nor tolerates a
  positive delta. Absolute counts depend on the runtime; zero growth is the
  machine-independent invariant.
- RSS is sampled after TCP-listener readiness and before any API calls. `ps`
  reports KiB, converted to bytes; the 30 MB limit is decimal (30,000,000 bytes).
  This measures initial idle RSS, not long-running or peak RSS.
- **Real-daemon startup performs read-only macOS Keychain lookups for 30
  non-existent items in the `coatcheck` service.** Status calls read that cached
  state, including the first request. Fixture account names use a process-specific
  profile. The real child process cannot inherit the mock Keychain from the
  runner's memory. The check validates 30 returned servers and refuses signed-in
  fixture items. It never calls login, logout, add, remove, or any Keychain write
  operation. With 10 samples, nearest-rank p99 equals max. Startup lookup latency
  is outside the status budget. Credential-store failures observed during startup
  or writes surface as unavailable; unobserved external store changes do not
  trigger a per-status Keychain read.
- Error counts and resource-growth deltas are structural results. All latency,
  throughput, allocation, and RSS measurements depend on the machine, OS,
  runtime, scheduling, and Keychain. A failing direct reference makes a timing
  finding inconclusive until repeated under stable conditions.

## Doctor: prove each gate can detect a regression

Each command rebuilds both the daemon and in-process check with a temporary Go
source overlay. The worktree's product files are never edited. Run these serially:

```sh
bench/run.sh --scratch "$COATCHECK_BENCH_DIR" --port 17830 --mutant
bench/run.sh --scratch "$COATCHECK_BENCH_DIR" --port 17830 --fault sse
bench/run.sh --scratch "$COATCHECK_BENCH_DIR" --port 17830 --fault load-errors
bench/run.sh --scratch "$COATCHECK_BENCH_DIR" --port 17830 --fault resources
bench/run.sh --scratch "$COATCHECK_BENCH_DIR" --port 17830 --fault rss
bench/run.sh --scratch "$COATCHECK_BENCH_DIR" --port 17830 --fault status
```

| Mutant | Deliberate change | Assertion that must fail |
| --- | --- | --- |
| `--mutant` | Sleep 5 ms at proxy entry | JSON added p50/p99; load added p99 |
| `sse` | Sleep 5 ms on each proxied SSE write | SSE maximum forwarding delay |
| `load-errors` | Return HTTP 503 for marked load requests | Load error count |
| `resources` | Retain one TCP connection and one sleeping goroutine per 100 proxy requests | Resource-growth deltas |
| `rss` | Retain and touch 40 MiB in the daemon | Idle RSS |
| `status` | Sleep 25 ms at status entry | Mock-Keychain status reference maximum |

Exit 1 alone is not proof: check the specific assertion in the table. The status
mutant deliberately breaks the **mock reference** as well as the real-daemon
status measurement, so both must detect the injected delay. The resource mutant intentionally retains
state until its disposable measurement process exits. Run without mutant options
to rebuild a clean daemon afterward.

## Limits

This is a synthetic localhost measurement, not an OAuth, refresh, fidelity, WAN,
TLS, HTTP/2, slow-client, large-body, or burst-load test. It does not establish a
worst-case bound on every SSE event beyond the sampled stream. Six clients are
alive concurrently, but fast localhost requests need not overlap in flight at
50 requests/s. It does not model 30 distinct remote hosts or six external harness
implementations. A pass does not prove resource stability beyond 10,000 requests,
real-daemon goroutine stability, or idle RSS after sustained traffic.
