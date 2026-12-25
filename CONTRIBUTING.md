# Contributing

How CoatCheck works, and the rules every change keeps, are in
[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md). User guides are in [docs/](docs/).

## Build, run, test

You need Go (the version in `go.mod`) and pnpm.

```sh
make build              # web UI into web/dist, then bin/coatcheck
bin/coatcheck serve     # the daemon on 127.0.0.1:7777
make dev                # Vite dev server for the UI; run bin/coatcheck serve alongside
make test               # go vet, then go test ./... with verification/auth and verification/concurrency run through their run.sh
```

Set `COATCHECK_CONFIG` to use a scratch config instead of
`~/.config/coatcheck/config.toml`; its state then lives in a `state` folder
beside it. Tests use `keyring.MockInit()` and never
touch the real Keychain, open a browser or reach the network.

Releases use GoReleaser (`.goreleaser.yaml`); see [Releasing](#releasing).

## Checks

Each check below runs the real code against an independent reference. Most
also have a doctor: deliberate breakages that the check must catch on the
property it tests, not on a setup error or a timeout. Each doctor prints how
many breakages it ran and caught. Run every command from the repository
root. Checks that bind fixed loopback ports must not run at the same time as
another check using the same ports.

| Check | Run | Doctor |
|---|---|---|
| Config validation | `go test -race ./internal/config -count=1` | |
| Passthrough fidelity | `go test ./verification/fidelity -count=1` | 4 breakages, in the run |
| Auth and refresh | `verification/auth/run.sh -v` | `python3 verification/auth/doctor.py`, mutations |
| Config changes and sign-ins | `verification/concurrency/run.sh -v` | `python3 verification/concurrency/doctor.py`, mutations |
| Performance | `bench/run.sh --scratch "$DIR" --port 17830` | `--mutant`, or `--fault` with one of 5 limits |
| Web UI | `verification/ui/run.sh 17990` | `verification/ui/run.sh --doctor 17991`, variants |
| Motion | `verification/motion/run.sh 18581` | `verification/motion/run.sh --doctor 18581`, variants |
| Skills | `verification/skills/run.sh` | 1 broken digest, in the run |
| Skill validation differential | `verification/skills/differential/run.sh` | 2 removed rules, in the run |
| Admin MCP | `go test ./verification/admin -count=1 -v` | |
| Export | `verification/export/run.sh` | `python3 verification/export/doctor.py`, mutations |
| Stdio servers | `go test -race ./internal/stdio -count=1` | `python3 verification/stdio/doctor.py`, mutations |
| Error form | `verification/errorform/run.sh` | `verification/errorform/run.sh --mutants`, mutations |

`make test` runs `go vet`, every Go package's tests, and the auth and
concurrency checks.

### Config validation

Proves the config refuses what it must and accepts what it should: listen
addresses (localhost or any IP, with a port) and the endpoint host each gives, plain HTTP only to loopback upstreams, upstream URLs with
a query, credentials (`user:pass@`) or a fragment, name and id rules (UUIDv7, unique 12-hex suffixes, re-rolled on a
clash), exactly one of `url`, `dir` or `command`, profiles that list existing servers once each,
profiles as tags (any number per server, none deleted with a profile, all
left when a server goes), endpoints that route by the server's suffix alone
and never change with profiles, profile icons (1 to 64 bytes, no control
characters or line breaks; complex emoji accepted), and the one-line refusal
of any other config shape. Every URL the config accepts must
also parse in the browser: a fixed 6,120-URL corpus (seed 42) goes through
Node's WHATWG `URL` parser. The accepted host subset is conservative on
purpose: IDN, underscores and digit-led final labels are refused.

```sh
go test -race ./internal/config -count=1
```

Needs Node.js.

### Passthrough fidelity

Proves that a client's transcript through CoatCheck equals its direct
transcript, with only the header exclusions listed below.
The official go-sdk client and server run once directly and once
through an in-process `server.Server`. The transcript keeps request methods,
raw queries, headers and exact bodies, response statuses, headers and exact
JSON/SSE bytes, and what the SDK reports: results, progress, sampling and
`list_changed` notifications. Seeds 1, 7, 42 and 20250326 shuffle the
operations and payloads. Progress events are acknowledged through channels, so
streaming is checked without sleeps.

Request headers are compared exactly, excluding only `Authorization`, `Cookie`
and `Origin`. Response headers are compared exactly, excluding only `Date`,
`Connection`, `Keep-Alive`, `Proxy-Authenticate`, `Proxy-Authorization`, `TE`,
`Trailer`, `Transfer-Encoding`, `Upgrade` and any header named in `Connection`.
`TestResponseHeaders` checks the response headers on their own.

```sh
go test ./verification/fidelity -count=1
```

Uses ports 18104 and 18105. The doctor (`TestDoctors`, part of the run) drops
a request header, drops a response header, rewrites a body and buffers a
progress stream. A longer run
with fresh seeds: add `-run '^TestFreshSeeds$' -fidelity-soak=10m -timeout=12m`.

### Auth and refresh

Proves sign-in, refresh, restart and logout against a strict local OAuth
server (RFC 9728 and RFC 8414 discovery, RFC 7591 registration, S256 PKCE,
one-use rotating refresh tokens, one-second access tokens). Four seeds run 48
operations each over 1 to 3 servers on one upstream, each in its own profile, with concurrent request
waves, token expiry, restarts, logins and logouts. After every step:

- P1: signed-in servers get successful responses with no extra browser approvals.
- P2: no refresh token is presented twice.
- P3: the stored refresh token is the newest one issued.
- P4: no access token appears in responses, headers, the status tool or logs,
  and the harness's own `Authorization` never reaches upstream.
- P5: each request carries its own server's token.

A reference client does the same OAuth steps without the product's auth code.
Further tests cover two accounts on the same upstream, a refresh that keeps the
access token but rotates the refresh token, logout racing a refresh or a
sign-in, a deleted profile whose server keeps its sign-in and its pasted
endpoint, and a server whose metadata is only at the root: its authorization
server takes a refresh only with the `resource` the sign-in named, and once it
refuses one, `status` must show the server signed out with the reason.

Each sign-in method has its own strict server too: one that takes only
CoatCheck's client ID metadata document, for the redirect URLs the repo's
`docs/client-metadata.json` lists, which a daemon configured for the
default listener must sign in and refresh with (it serves on a free port;
the browser shim reaches it with `--connect-to`, so a CoatCheck already on
7777 doesn't matter), while a daemon on another port must register, or say
it needs a client ID; one that registers no clients, where a sign-in must
say "server needs a client ID" without opening a browser, and then sign in
and refresh as a configured client with its stored secret, which never
shows in `status` or the config; an OpenID provider that issues a refresh
token only for `offline_access` with `prompt=consent`, and one whose
sign-in gets none, which `status` must show; a server that answers
`initialize` without a challenge but publishes RFC 9728 metadata, which
must show ready with a sign-in offered, need a sign-in once a call gets
401, and sign in from that metadata; servers with no
scopes in their protected resource metadata, where the sign-in must leave
`scope` out, whatever the authorization server lists, or only
`offline_access`, which it must ask for as given; and a server that
publishes no protected resource metadata, whose sign-in must fail with
"publishes no sign-in metadata" and the next step, though its origin serves authorization server metadata, and must sign in at the
config's `authorization_server` once it has one.

```sh
verification/auth/run.sh -v
```

Needs Python 3 and `/usr/bin/curl`; uses ports 18101 to 18103. go-keyring's
mock is not safe for concurrent use, so `run.sh` builds against a copy with a
mutex added to the mock only; running the package without it fails setup.
`TestOracleMutants` breaks each of P1 to P5 at the protocol boundary.
The Go doctors build each mutation with their own `GOCACHE` in a temp folder and delete it when they finish, so the shared build cache doesn't grow.

`python3 verification/auth/doctor.py` applies source mutations through Go
overlays, each of which must fail the test it names in `doctor.py`. They cover
the request guard (one mutation per rule of the `Host` check, and the
`Origin` check on every listener), the listen address (what it accepts,
`127.0.0.1` for an unspecified host, `set_settings`), the proxy (query
passthrough, origin binding, redirects, empty bodies, the harness's
trailers dropped, and an `api_key` server's header: its scheme, any case,
the harness's value dropped, every hop, no OAuth, the 401 as it is, the 503
without a key, the key kept out of logs), the `api_key` headers config
refuses, the API key deleted when `api_key` is removed, the
sign-in states (what ends a sign-in, renewal and its wait), persistence (what
deletes or rewrites a session file, and when), the config watcher and writes,
how the CLI finds its daemon, skills folders and the registration metadata,
and the sign-in methods: registration order, the method a sign-in saves
and status labels, scope selection,
`offline_access` and `prompt=consent`, servers without a challenge
(ready with a sign-in offered until a call gets 401, and never ready
once a sign-in to it failed or ended, or over a session or a locked store),
discovery without the origin or default-endpoint fallbacks (a challenged
metadata URL is the only one read, and only a 404 moves on or lets the
configured `authorization_server` stand in),
step-up on a 403 `insufficient_scope` with its challenge kept from the
harness, the configured
`authorization_server`, the metadata the SDK reads, where secrets live, the
origin, client and authorization server each is bound to (the last only
after a code exchange), when they go (a secret changed while a sign-in
waits on the browser is never sent in its code exchange), the config fields for them, and the
CLI's secret flags, which take no value, and next steps, which parse and
name the server as it is now.
Replay a seed with `COATCHECK_AUTH_SEED=123`, or run fresh seeds for a while
with `COATCHECK_AUTH_DURATION=10m verification/auth/run.sh -run '^TestFreshSeeds$' -timeout=11m -v`.

### Config changes and sign-ins

Proves that a sign-in is its file: a server is signed in exactly when
`sessions/<server id>` exists, that file belongs to that server and holds its
newest refresh token, and no file is deleted but by a sign-out or a removal. A seeded fuzzer drives one
in-process server through additions, removals, URL changes, profile changes
and links (which must keep the sign-in), duplicates, sign-outs, profile
removals, servers dropped from the file by hand, restarts that sign in again,
leave a file no server has or cannot read the Keychain, proxy requests that
refresh tokens, and upstream 401s: a revoked token, which must be renewed and
answered, and an upstream that rejects the renewed token too, which must
answer 401 and show the server signed in and "renewing" until a token works, never
ending the sign-in, then many calls at once of which the upstream rejects
some. The token server counts refreshes of tokens that had not expired:
two within 30 seconds of each other, since the daemon started, fail. Every
other token lives an hour, so a renewed token is
sometimes used before it expires. A change may run while a refresh of its server is held at the
token endpoint, while other requests and status reads run, and while the
config folder or the session files cannot be written. After every step the
config on disk and in memory, the files, the status tool and a strict token
server must agree; a refused change keeps every sign-in, a file a saved
change could not delete is never used, and a change that declares nothing
new never rewrites the config. Further tests point a server away and back
across restarts, keep a file undeletable, sign out during a refresh, and check that a held refresh never
delays another server or a change.

```sh
verification/concurrency/run.sh -v
```

`run.sh` builds against a copy of go-keyring whose mock can be scripted;
running the package without it fails setup. `python3
verification/concurrency/doctor.py` applies mutations. It keeps the file on sign-out, lets a refresh
write back after a sign-out or a removal, signs out on every change, keeps the
sign-in of a server moved to another origin, skips the sign-out after a
removal, deletes the file of a server dropped by hand, deletes servers with their
profile, lets an upstream 401 end a sign-in, never recovers from one,
renews on every 401, lets a call that works reset the wait or holds it only
after a rejected renewal, rewrites an unchanged config, drops the client
secret from a duplicate or copies its API key, keeps the secrets of a
removed server, says nothing
when a secret could not be saved or copied, writes a change's secrets
before its save, after it goes live or after its commit ends, or lets
arguments that are not a JSON object, a body that is not JSON-RPC, params
that are not an object or `tools/call` params that do not decode reach the
SDK's quoting, or refuses a valid batch, null params, a client's response,
or lets a body over the limit through; each must fail. The last thirteen run in-package tests; those about a change's window
force it with the `afterCommit` or `afterSwap` hook. Run fresh seeds for a while with
`verification/concurrency/run.sh -run '^TestFreshSeeds$' -concurrency-soak=10m -timeout=12m -v`.

### Performance

Proves the proxy adds little latency and holds no resources:

| Property | Limit |
| --- | --- |
| JSON added latency | p50 <= 0.5 ms, p99 <= 2 ms over 10,000 paired requests |
| SSE forwarding | each of 1,000 events <= 1 ms |
| Load | 0 errors and p99 added <= 5 ms at 50 requests/s over 30 routes |
| Resources | no goroutine or TCP growth after 10,000 requests |
| Idle RSS | <= 30 MB for the built daemon |
| `status` tool | each call <= 20 ms on the real daemon with 30 servers |

Direct and proxied requests alternate and latency is taken from paired
differences. The status case starts a real daemon on a config with no sign-ins; it never
touches the Keychain.

```sh
bench/run.sh --scratch "$DIR" --port 17830
```

Takes about 40 seconds plus builds. `--port` reserves three ports from the base.
All files go under `--scratch`. Add `--mutant`, or `--fault` with `sse`,
`load-errors`, `resources`, `rss` or `status`, to build with a source overlay
that breaks one limit; the run must then fail on that limit. Timings depend on
the machine. `go test ./bench -run '^$' -bench .` runs the microbenchmarks.

### Web UI

Proves the shared controls are usable on real layouts in headless Chromium:
hit areas of at least 40×40 px (44×44 on coarse pointers) with no overlaps,
no sideways scrolling at 390 px, no `transition: all`, no dialog scale or
movement under reduced motion. It also checks behaviour against an admin MCP mocked inside the page
(`mock-mcp.js`, whose status comes from a fixture): the sidebar (a sheet on a phone) and what each item lists, the
row menu and its Profiles ticks by keyboard with the count changing before
the daemon answers and staying through a status poll during a slow save, two
quick ticks that both land, each tag sent as one `link` call, focus back on the sheet's
trigger when it closes, a profile's menu from ⋯ and from a right-click, real
pointer drags from mid-row onto a profile that add it, from any list, with the lifted card under the pointer, a drag of two selected rows that
tags both, select all and Shift ranges, the action bar's Profiles, Sign out and
Delete with focus moving to Select all, the bar inside a 390 px screen with its
dividers as tall as its buttons, the bar and each of its controls on top of
the rows (sticky cells included) over a list of 48 at each page and table scroll, an
empty list's message inside the part of the table on screen, every grid control
focused forwards and back never under its row's sticky cells (at 1100, 390 and
320 px, and again once the grid has resized in place: 1100 to 1050 px, the sidebar
hidden at 800 px, a phone to 320 px), every status word whole at 320 px, color contrast with rows selected, Copy MCP
JSON from the header, a profile's menus and the bar, taken from the `export` tool, sidebar rows apart with a
hover that covers the ⋯ and stays lighter than the chosen row, a resized
sidebar that keeps its width in pixels after a reload in a wider window, the
sidebar hidden and shown, Duplicate, the profile picker in the dialog, the
single icon control, Settings and its Listen field (the daemon's reason on a
refusal, a restart note on a save, the address trimmed), a taken name's refusal with Edit beside it, the origin-change
warning, undoable deletes of servers and profiles with focus moving to a
neighbour, an undo window that holds while the pointer is on its toast and
runs out once Tab leaves it after ⌥T, a sign-in during a sign-out's undo window
that sends only the sign-in, Sign out turning off in the bar during its own
undo window without moving the other buttons, the sidebar toggle unfilled at
rest, field-specific save errors in
the daemon's words, a slow save in Add server, New profile and Settings that shows its spinner without moving or resizing a button, Edit starting at the address, Edit dialogs that close when
their server or profile changes elsewhere, the emoji picker's code loading
with the profile dialog, real keys pressed straight after the icon tile landing
in the emoji search on a fresh page, the first Status sort, a dimmed dragged row, axe on the page and on
Settings, skipped skills listed one per line in the status's reason, a status reason opened by Tab that stays open
through the grid's sideways scroll at 320 px and a new reason, and closes on Escape, a press outside, Tab away or the
reason going (Sign in's last failure too), a press on a dot closing the reason hover opened, a config file that does not load (its reason in a banner, every change to the
config off while Copy and sign-in stay, Sign in that would open Edit off as Edit is, yet still showing why), stdio servers (their command as the
subtitle, the checking, ready and trouble states, the daemon's refusals of the command,
a variable name and the folder under their fields, a repeated variable,
what Add and Edit send, Duplicate, axe on the open form, and at 1280x800, 390x844
and 390x500 a long variable name that shows, twelve variables that scroll under
Cancel and Add, and a repeated name or a refusal that focuses its field, shows
its reason and marks only the rows at fault), sign-in (each row's status word; a ready row whose server offers a
sign-in keeping its green dot with Sign in beside it, which signs in as on any server; Sign in on
`needs client ID`, `needs sign-in metadata` and `needs an API key` opening the server dialog focused on the
field that gives it (on touch the dialog keeps focus and the field is marked), with one line saying why, and sending nothing; focus,
by real keys, back on Sign in after a save there, or on the row's next control once the row has none, or on the next
row's once the save takes the row out of the list (No profile, the row given a profile; the status answering before
the dialog has gone or after), held by Waiting… and
back on Sign in after a failed try, never on the page; a failure's toast and reason without the CLI's `next:` step; the folded Sign-in section and its fields, what Add and
Edit send to `set_server`, a secret shown only as set and Clear, a typed secret never in the page, URL, storage
or console, a refused field unfolding with focus, real keys through the section, and axe and the fit at 1100,
390 and 320 px), and fuzzed profile icon labels that must stay inside their tile
(`UI_FUZZ_SEED` repeats a run). `check-api.mjs` checks the tool calls `web/src/api.ts` makes, through the
official client, against an admin MCP in memory. The daemon has no servers, so the run never touches the
Keychain.

```sh
verification/ui/run.sh 17990
```

Needs pnpm, Python 3, Node 22.6+, `agent-browser` 0.45.0 and Chrome
158.0.8127.108 (set `CHROMIUM` to its executable; download it from the
[Chrome for Testing archive](https://googlechromelabs.github.io/chrome-for-testing/)).

```sh
npm install --global agent-browser@0.45.0
agent-browser install
```

`verification/ui/run.sh --doctor 17991` rebuilds an old baseline and broken
variants from `git archive HEAD` and requires each to fail on its own property,
while the product passes. It runs five at a time on ports 17991–17995 (about twenty minutes).
`UI_DOCTOR_CASES="stdio-edit fixed"` runs only the cases named.

### Motion

Proves the list moves smoothly. Against an in-memory admin MCP with a profile of
over forty servers, Chrome drives every interaction from inside the page:
choosing sidebar items one by one and in quick succession, sort, selecting every row and clearing it, dialog open, growth and close, add row, delete and
Undo, a sign-in state change, taking a server out of the chosen profile,
and a page load. The load is measured on a reload after one warm-up load,
so it times the page, not Chrome compiling the bundle for the first time.
For each it collects layout-shift
and long-animation-frame entries, frame intervals and every style that changes
from frame to frame, while recording a 60 fps screencast. Then the system
switches to dark and back. It fails on any layout shift, any frame over 50 ms,
a 95th-percentile frame interval over 20 ms, motion on anything but transform,
opacity and colours, a row that glides from one sidebar item's list into the next,
a row rebuilt by a sort instead of moved, a server dialog whose top edge moves as it grows
(switching to stdio, adding a variable), any transition during the
theme switch, or a request leaving 127.0.0.1.

```sh
verification/motion/run.sh 18581 [--keep DIR]
```

Needs the Web UI check's agent-browser and Chrome, and ffmpeg. `--keep DIR`
saves the screencast, its frames and the measurements.
`verification/motion/run.sh --doctor 18581` builds janky variants (rows
that animate their height or blur in, rows that glide from one list into the next, a status that
grows the row when signing in, a slow highlight, a theme switch that fades, a
load that blocks the page for 120 ms, an action bar that grows open, a centred server dialog) and
requires each to fail on its own assertion while the
product passes. Cases run one at a time, since frame timing is what they measure
(about two minutes).

### Skills

Proves a folder server works for an MCP host. The fixture folder is served by a
real `server.Server`. The pinned official conformance suite
(`@modelcontextprotocol/conformance@0.2.0-alpha.12`) runs the three SEP-2640
Skills scenarios at revisions 2025-11-25 and 2026-07-28. A host probe then
follows the documented loading path: `server/discover`, `skills/list` (at most
100), `skills/get`, and reads every manifest file, checking size, SHA-256 and
frontmatter against the folder on disk. `run.sh` then breaks one digest in a
copy of the tree and requires the probe to fail.

```sh
verification/skills/run.sh
```

Needs Node.js and rsync; uses port 18108.

### Skill validation differential

Proves `skills.Load` accepts only skills that the reference validator
(`skills-ref` at a pinned commit, run through `uv`) and the SEP-2640 name rule
both accept, and that it accepts ordinary skills. Inputs are fixed edge cases
(hyphens, lengths, Unicode and NFKC names, BOM/CRLF, YAML anchors, merges,
duplicate keys, tabs), realistic skills, and 1,000 seeded random cases.
`run.sh` then removes the unknown-field guard and the SEP-2640 rule in copies of
the tree; each must be caught.

```sh
verification/skills/differential/run.sh
```

Needs uv, Node.js and rsync. This is a subset check, not equivalence: CoatCheck
counts description limits in UTF-8 bytes, requires visible ASCII in
descriptions and reads only `SKILL.md`, so some rare valid skills are skipped.

### Admin MCP

Proves `/v1/admin/mcp` against the pinned official conformance suite: tool and
resource listing, DNS-rebinding protection, the Skills scenarios, legacy
initialization and the stateless transport scenarios, at 2025-11-25 and
2026-07-28. Four probes need diagnostic tools the product does not have; the
check accepts exactly those four "Not testable" results and fails on any other
failure or warning. It also checks, through the official SDK client, that
`client_secret` and `api_key_value` go in write-only: no listed tool,
result or refusal carries one, and status says only whether each is set.
Product tests in `internal/server` cover the 11 tools,
their schemas with formats and patterns, descriptions and annotations, the
browser header, and that no other `/v1` route answers. Tests in `cmd/coatcheck` run each CLI command
against an in-process daemon and check that bad input is refused and changes
nothing. No test opens a browser: `ui` has a stub opener, and `open` on the
tests' PATH fails.

```sh
go test ./verification/admin -count=1 -v
```

Needs Node.js; uses port 18109.

### Export

Proves `export --path` edits only what it reports: it adds, updates, renames
and removes CoatCheck's entries, sets only `type` and `url` in them, keeps a
user's own name for an endpoint, refuses a same-name entry that isn't CoatCheck's and writes nothing, keeps
everything else as written, ends the file in one newline, lists names in
the daemon's natural order, treats every name as a literal key (dots,
wildcards, digits, a leading colon), writes through symlinks in one rename,
keeps the mode, and names the file, never its temporary copy, when a write
fails, and finds its own entries under any loopback name. It refuses a
daemon's answer whose order doesn't list each server once, and then prints
and writes nothing. A daemon that doesn't return the order at all, as an
older version's doesn't, is refused before the call, like every command
against a daemon whose tools don't return what the CLI reads or a released
daemon of another version. The tests are in `cmd/coatcheck`. The doctor
applies source mutations to the export command (`cmd/coatcheck/export.go`),
the daemon's `export` (`internal/server/operations.go`) and its order
(`internal/server/status.go`), the shared file
replace (`internal/files/files.go`) and the CLI's schema and version checks
(`cmd/coatcheck/main.go`). It runs each through the check as the table
names it (`verification/export/run.sh`), and each must fail its own test
there.

```sh
verification/export/run.sh
python3 verification/export/doctor.py
```

### Stdio servers

The test binary runs itself as a go-sdk stdio server. The tests prove that
every answer through CoatCheck (tools/list, tools/call, unknown fields,
`_meta`, an error's code and data, Unicode, a 6 MiB result) equals the same
child's answer over a `CommandTransport`, and a 17 MiB result passes; that two sessions get two
processes with their own state and equal request ids; that DELETE, the idle
timeout, a change of env, removal and shutdown each stop the process group,
grandchild included, and fail the calls in flight; that a child that exits
while a grandchild holds its stdout, or writes to it or to stderr from its own group, ends its session at once and stops that writer; that every answer a child wrote before it exited
reaches the harness, even when the harness reads late and a writer outside the group still writes; that a stop closes stdin, then sends SIGTERM, then SIGKILL,
each only if the child still runs, and sends what its group started in a session of its own SIGTERM too; that a child that exits or crashes takes those processes with it; that a check in progress stops with its server and at shutdown; that requests, and an open GET stream, keep a session past the idle timeout and it ends once they stop, and shutdown waits for one that idles out as it starts; that past the cap a new session ends the least recently used idle one, never one with a request open;
that a crash mid-call answers with an error and then 404, and a new `initialize` starts a new process; that three quick exits give
503 with the last stderr line and a doubling backoff, even when each child
answered `initialize`, and a child still alive after 10 s resets the count
and clears the trouble; that a command that can't start says so; that an `initialize` the harness gives up on or the transport refuses ends its session; that a request without
a session gets 400 and a go-sdk client falls back to `initialize`; that a
child's request with no stream open gets an error at once; that the child
gets the login environment, read from a shell that starts clean (from the user database when `SHELL` is unset), plus its own; and that the check runs at start and names a missing
command, a `~/` program, a `NAME=value` prefix, a missing or wrong `cwd`, or the exit status. `internal/server` and `cmd/coatcheck` test the
routing, `transport` in `status`, export as `http`, the CLI flags and the
check on add. The doctor applies mutations, each of which must fail the
test it names, one under `-race`. Needs no ports.

```sh
python3 verification/stdio/doctor.py
```

### Error form

Proves that every error CoatCheck answers itself, in a table of refused
commands, daemon and config refusals, admin MCP tool errors and `/v1`
answers, reads `coatcheck: [<server>: ]<problem>[; next: <command>]`: one
line, one `coatcheck: ` prefix, no Kong command path or `server <name>:`,
a lowercase start, no bare library error, and a `next:` (with at most one
`(or <command>)` after it) whose every command parses as a `coatcheck`
command with the CLI's own Kong model or is exactly `brew services start
coatcheck`, `brew services restart coatcheck` or `brew upgrade coatcheck`;
the one alternative that is not a command is `(or stop and rerun coatcheck
serve)`, and only after `brew services restart coatcheck`. It is `TestErrorForm` in `cmd/coatcheck`, so `make
test` runs it too; a case the code no longer refuses fails the run.
`--untag` also fails on known, tagged violations and `--list` prints every
message checked. `--mutants` runs the check against copies of the tree,
each with one message broken, and each must fail on the rule it breaks.
The rules, exceptions, scope and mutants are in
`verification/errorform/README.md`. Needs no ports.

```sh
verification/errorform/run.sh
```

## Releasing

On macOS, from a clean checkout of `main` with `make test` passing:

```sh
git tag -a v0.4.1 -m v0.4.1 && git push origin v0.4.1
GITHUB_TOKEN=$(gh auth token) goreleaser release --clean
```

GoReleaser builds both Mac architectures, publishes the GitHub release and
opens a pull request on
[campfireshuffle/homebrew-tap](https://github.com/campfireshuffle/homebrew-tap).
The tap's `main` takes squash merges only. Once it's merged, upgrade a Mac:

```sh
git -C "$(brew --repo campfireshuffle/tap)" pull
brew upgrade campfireshuffle/tap/coatcheck
brew services restart coatcheck
```

Restarting ends every stdio session; harnesses start new ones on their next
request. The repository doesn't use changesets, so ignore changeset-bot.

## Credits

The web UI bundles and serves these locally:

- [Allo](https://allo.joshpuckett.me) by Josh Puckett (https://joshpuckett.me),
  SIL Open Font License 1.1. Copyright 2026 Josh Puckett; Copyright (c) 2016
  The Inter Project Authors. The licence ships as `/fonts/OFL.txt`.
- [Frimousse](https://frimousse.liveblocks.io), the emoji picker, MIT License,
  Copyright (c) 2025 Liveblocks.
- [Emojibase](https://emojibase.dev) emoji data, MIT License, Copyright (c)
  2017-2019 Miles Johnson.
