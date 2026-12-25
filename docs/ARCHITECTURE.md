# Architecture

CoatCheck is one Go binary. `coatcheck serve` runs a single HTTP listener at
the config's `listen` address (default `127.0.0.1:7777`). It serves the MCP endpoints, the admin
MCP and the embedded web UI. The admin MCP is the only way to change
anything: the CLI, the UI and agents all call its tools.

```mermaid
flowchart LR
  CLI[coatcheck CLI] -->|"tools/call (go-sdk client)"| A[/v1/admin/mcp/]
  UI[Web UI] -->|"tools/call (TypeScript client) + X-Coatcheck"| A
  Agent[Agent] -->|tools/call| A
  A --> O[Operations]
  O --> C[(config.toml)]
  O --> S[(sessions/)]
  E[Editor or git] --> C
  C -->|poll| W[Watcher]
  W --> O
```

## Invariants

Every change keeps these rules. Each one has a check in [CONTRIBUTING.md](../CONTRIBUTING.md).

1. **A sign-in has one state, in one place.** Its state is `Source` in
   `internal/auth/source.go`, and only its methods change it. Only a refusal from the
   token endpoint (an OAuth error such as `invalid_grant`) ends a sign-in. An
   upstream 401 is transient: renew, then back off.
2. **The saved file is the truth.** A change reads `config.toml`, applies
   itself, saves, and only then runs its side effects (sign-outs, checks,
   reloads), worked out from the file as read and as saved. The running
   config is never the source. A change's secrets (a typed client secret or
   API key, a copy's client secret) are written in the same commit, after
   the save and before the change goes live (so its first call already has
   them) or the next change can start.
3. **Nothing is dropped silently.** Every skip or refusal carries its reason
   in the data, and `status`, the UI and the CLI show it: skipped skills,
   a config that doesn't load, a refused change, an ended sign-in.
4. **Ownership is compared, not guessed.** An entry is CoatCheck's when its
   URL is `http`, its host is the daemon's (any loopback name for a loopback
   daemon), and its port and
   `/v1/mcp/` path are the daemon's, or, for a server being exported, its
   endpoint suffix on any port (written before `listen` changed). An edit
   to an entry CoatCheck owns sets only `type` and `url`.
5. **The UI changes through mutations.** Every change is a TanStack Query
   mutation: it cancels status reads in flight and shows its result at once.
   The poll holds while any change is pending, and the last change to settle
   reads the status again, which replaces a failed change's guess. There is
   no hand-written reconciliation.

## Model

The config file (`$XDG_CONFIG_HOME/coatcheck/config.toml`, by default
`~/.config/coatcheck/config.toml`; `COATCHECK_CONFIG` overrides it) holds what
you declare: `listen` and two lists. It can live in a dotfiles repo.

- A **server** has an `id`, a `name`, an `icon` and exactly one of `url` (an
  upstream MCP server), `dir` (a folder of skills) or `command` (a stdio MCP
  server, with optional `env` and `cwd`). Its `transport` in `status` is
  `http`, `skills` or `stdio`. A `dir` may start with
  `~/`; the file keeps it and loading expands it. `set_server` writes a
  folder absolute and clean, and under `~/` inside the home folder, however
  it was typed (the CLI first makes a relative one absolute), so the file
  names no account. Saving the folder a server has keeps how the file writes
  it.
- Server and profile icons are at most 64 bytes of text without control
  characters, checked on input and when the file is read. A server's icon
  shows in its row; `auto`, the default, shows its site's icon if it has
  one (see [Site icons](#site-icons)), else its type.
- A **profile** is a tag. It has an `id`, a `name`, an `icon` (a short text
  label, usually one emoji) and `servers`, the ids of the servers in it. A
  server can be in any number of profiles, or none. Deleting a profile never
  touches a server; deleting a server takes it out of every profile.

Ids are UUIDv7, assigned by CoatCheck. Names are lowercase letters, digits and
dashes, unique across all servers. A server in two profiles is one server with
one sign-in. Two accounts on one upstream are two servers with the same `url`.

```toml
[[servers]]
  id = "01938a6e-4c2d-7e5f-a011-9a8b7c6d5e4f"
  name = "linear"
  url = "https://mcp.linear.app/mcp"

[[servers]]
  id = "01938a6e-5d3e-7f60-b122-0b9c8d7e6f50"
  name = "github"
  command = "npx -y @modelcontextprotocol/server-github"
  cwd = "~/code"
  [servers.env]
    LOG_LEVEL = "debug"

[[profiles]]
  id = "01938a6e-2b1c-7d4e-9f00-3f2a9c1d8e7b"
  name = "work"
  icon = "💼"
  servers = ["01938a6e-4c2d-7e5f-a011-9a8b7c6d5e4f"]
```

Only a change you make rewrites the file: adding, editing or removing a
server, changing its profiles, or changing a profile. Signing in,
refreshing and signing out never do; starting writes the file only when
nothing is there yet. Writes are atomic, go through a symlink to its target
and never replace the link (a symlink to nothing refuses the write), keep
the file's mode, and give the same declarations the same bytes, so a dotfiles
repo sees only what changed. A write encodes the whole file: comments and
hand layout are not kept, and values equal to their defaults (`listen =
"127.0.0.1:7777"`, server icon `auto`, profile icon `•`, empty lists) are
left out. A failed write names the config file.

The **state** is what CoatCheck records for itself and never syncs. It lives
in `$XDG_STATE_HOME/coatcheck` (by default `~/.local/state/coatcheck`;
`COATCHECK_STATE` overrides it). A config other than the default one keeps its
state in a `state` folder beside it, so a throwaway `COATCHECK_CONFIG` never
touches the real sign-ins. The state is `sessions/`: one encrypted file per
signed-in server, named by its id. A server with a file is signed in; one
without is signed out. Beside it is `daemon`, which the running daemon locks
and where it writes the address it listens on; `icons/`, the site icons
the daemon fetched: one `<host>.<format>` file per host, or an empty
`<host>.none` for a host with none; and `needs.json`, the failed
sign-ins that only a config change fixes (`needs client ID`, `needs sign-in
metadata`), kept for as long as status would show them.

```
~/.local/state/coatcheck/sessions/01938a6e-4c2d-7e5f-a011-9a8b7c6d5e4f
~/.local/state/coatcheck/daemon
~/.local/state/coatcheck/icons/example.com.png
```

`serve` locks `daemon` before it reads or binds anything, so a second `serve`
on the same state refuses and names the running daemon's address. Once it
listens, it writes that address into the file, with `127.0.0.1` for an
unspecified host (`0.0.0.0`, `[::]`), and empties it when it stops.
On SIGINT or SIGTERM it stops accepting requests and answers each call in
flight, then closes the connections: a proxied call gets 503 and an admin
call a tool error, both "shutting down; try again once it restarts", and a
stdio call a JSON-RPC error once its child stops. It waits up to 5 seconds
for those answers. Within 15 seconds in all it waits for stdio servers to
stop and for refreshes in flight to save their tokens, since the
authorization server may already have retired the old refresh token, and
then exits.
The lock, not the file, says a daemon is running: the CLI uses the address
only while the file is locked, so an address left by a daemon that stopped
never leads to whatever listens there now. The listener never moves: a
`listen` changed in the file, by hand or with `set_settings`, applies at the
next start, and until then `status` shows it as `restart` and the log says so.

`listen` is `localhost` or an IP address, with a port. Endpoints, exports and
the OAuth redirect use that host, or `127.0.0.1` when it is unspecified.
Authorization servers accept a plain-http redirect only to a loopback host,
so sign-in needs a loopback or unspecified `listen`.

The daemon polls the config file every 250 ms and applies an edit made outside
CoatCheck (by hand, an editor or a `git pull`) once it has held for 100 ms.
Each poll follows any symlinks and compares the file's identity (device, inode
and change time) with the one last applied. So an editor or git that renames a
new file over the old one is seen, and so is a link (or any link in a chain)
pointed at another file; edits of the old file are not. A file put back right
after a CoatCheck change applies too, though it holds what it did before. A
file that is missing (or a symlink to one), unreadable or invalid keeps the
running config: the reason is logged once and shown as `configError` in
`status` until a good edit applies. Only startup treats a missing file as an empty config.
Every change reads the file first, so it keeps hand edits, and is refused
while the file is missing (`config.toml is missing; restore it first`) or does
not load (the parse error).

```mermaid
flowchart LR
  F[config.toml changed] --> Q{quiet 100 ms}
  Q --> R{still differs?}
  R -->|no| N[nothing to do]
  R -->|yes| L{loads?}
  L -->|yes| A[apply: swap config, stop using dropped servers' sign-ins]
  L -->|no| E[keep running config, show configError]
```

Whether a server needs a sign-in is never stored. It is the answer of the
server's URL, kept once per URL in memory, so every server on a URL shows
the same. At startup, and when a server is added, copied or moved to a URL,
or stops sending an API key, coatcheck sends the URL an `initialize` without
credentials, even when another server already uses it: an MCP answer means Ready, with a sign-in offered when the
server also publishes protected resource metadata (RFC 9728) at its
well-known URL; an OAuth challenge means it needs a sign-in, and anything
else marks it unavailable with the reason. A server that offered a sign-in
needs one once its URL answers a call proxied without a token with 401,
through any server on it, until the URL is checked again; a sign-in to it that failed or was ended shows as on
any server, never as Ready. Reading the
status checks unavailable servers again. A `set_server` that adds a server or
sets its URL, and a `duplicate_server` of a URL server, wait up to 3 seconds
for the check, then answer with the URL's last result, or `checking` set when
it has none; the change is saved either way. Other changes don't wait. An
API-key server is never checked, and never shows `checking`.

Each server has one endpoint:

```
/v1/mcp/<server>-<sid12>
```

`sid12` is the last 12 hex digits of the server's id, and it alone routes;
the name is there for people. Renaming a server, renaming a profile or
changing a server's profiles never changes what a pasted endpoint reaches.
Suffixes are unique; a clash when creating an id rolls a new one. A
`/v1/mcp/<server>` whose suffix routes to no server is not found: `coatcheck:
no such server; next: coatcheck status`. Other paths under `/v1/mcp/`, such
as `/v1/mcp/` itself or `/v1/mcp/a/b`, get `/v1`'s `coatcheck: no such
endpoint; next: coatcheck status`.

A config in any other shape is refused with one line that names this one. A
config with an `admin` key is refused with one line that says to remove it:
the admin MCP is always on.

## Request path

CoatCheck is a passthrough. It does not merge servers, rename tools or parse
requests or responses, except to tell a stdio server's initialize from
other requests.

```mermaid
flowchart LR
  H[Harness] -->|"POST /v1/mcp/linear-…"| G[Host/Origin guard]
  G --> R[Route by id suffix]
  R -->|dir server| S[Skills snapshot]
  R -->|command server| C[Stdio host: one process per session]
  R -->|url server| P[Reverse proxy]
  P -->|"token or API key for the server's id"| K[(sessions/, secrets/ + Keychain key)]
  P -->|"Authorization: Bearer …, or the api_key header"| U[Upstream MCP server]
```

For a URL server the proxy:

1. Strips the harness's `Authorization`, `Cookie` and `Origin` headers, and
   any request trailers: the body goes up whole, with its length.
2. Rewrites scheme, host and path to the upstream URL. The harness's query
   string passes through byte for byte. Upstream URLs with a query are refused.
3. Adds the server's access token, refreshing it first if needed. If the
   upstream answers 401 anyway, as after a revoked token, it refreshes once
   and resends the same body. Requests rejected with the same token share
   that refresh. Then no 401 renews until a wait is over, whatever other
   calls answer: 30 seconds, doubled at each renewal up to 30 minutes, and
   reset only when the upstream takes a renewed token. Meanwhile the harness
   gets the 401, and `status` shows
   "renewing: server rejected a renewed token" until a token works. A 401
   never ends the sign-in (see the states below). A 403 with a Bearer
   `insufficient_scope` challenge is a step-up (below): the harness gets the
   403, and the next sign-in asks for the challenge's scope. An `api_key`
   server gets its API key instead (below).
4. Follows redirects on the upstream's origin, with the token on each hop.
   The harness never gets an upstream `Location`: one it followed would reach
   the upstream without the token. A redirect to another origin, or a 301,
   302 or 303 on any origin (it would turn the POST into a GET without its
   body), returns 502 "server moved to <path>; update its URL".
5. Streams the response back unbuffered, SSE included. It never asks for
   compression the harness did not, so encoding and `Content-Length` pass through.
   A request with no body goes up with `Content-Length: 0`.
6. Adds `Content-Security-Policy: sandbox` and `X-Content-Type-Options: nosniff`,
   so upstream content never runs as a page on the UI's origin.
7. Drops the upstream's `WWW-Authenticate` from every answer: the harness
   signs in only through CoatCheck, and a challenge's `resource_metadata`
   would lead it to the upstream's authorization server instead.

A server with `api_key = "<header>"` takes its stored API key in place of
step 3, on every request and redirect hop:

- The header carries only the key: `Authorization` gets `Bearer <key>`, any
  other header the key as it is. The harness's own value for that header is
  dropped, as its `Authorization` always is, trailers included.
- No token, sign-in or renewal applies, even if an old sign-in is stored.
- An upstream 401 is the answer to that key. It reaches the harness as it
  is, once, without its `WWW-Authenticate` challenge (step 7).
- With no key stored, nothing goes upstream. The harness gets 503
  "coatcheck: <name>: needs an API key; next: coatcheck server edit --server
  <name> --api-key", not 401, as for a missing sign-in.
- The key never appears in logs, errors or `status`.

A missing or ended sign-in returns 503, such as "coatcheck: linear: not signed
in; next: coatcheck sign-in --server linear", not 401, which would make the
harness start its own OAuth flow against CoatCheck. Errors CoatCheck answers itself, in the
CLI and as plain-text HTTP answers under `/v1/`, read
`coatcheck: [<server>: ]<problem>[; next: <command>]`: lowercase, with one
prefix. A `next:` may add one `(or <command>)`; the one alternative that is
not a command is the version refusal's `brew services restart coatcheck (or
stop and rerun coatcheck serve)`, for a daemon run in a terminal. An admin MCP tool error is the same line without `coatcheck: `,
which the CLI adds when it prints it. The `/oauth/callback` page is for a
person and is outside this form. Two kinds of answer don't fit it. The MCP
SDK's own plain-text HTTP answers on the MCP endpoints (`/v1/admin/mcp`, and
skills and stdio servers under `/v1/mcp/`), such as for a wrong method,
content type or `Accept`, or a malformed body, come from the SDK unchanged:
no prefix, and often a capital. And some of CoatCheck's own lines end in
advice rather than `next: <command>`, such as a stdio endpoint's session
errors (`session not found; start a new one with initialize`) and
`coatcheck: shutting down; try again once it restarts`.
Only these end a sign-in until the next one:

| What happened | `signInError` |
|---|---|
| The authorization server refused a refresh: a 400 or 401 with an OAuth `error` code other than `temporarily_unavailable` | "sign-in expired", the error code |
| The token expired and there is no refresh token | "sign-in expired", "no refresh token" |
| The session file does not decrypt or parse | "stored sign-in is damaged", "sign in again" |

`status` shows the server signed out with that reason, and the 503 says it too.
Neither the token endpoint nor the upstream is asked again. The file stays,
marked with the reason, so a restart keeps it. Any other failed refresh, such
as a proxy's 403 page, a 5xx or no answer, is retried; meanwhile `status`
shows the server signed in and "renewing: <reason>".

A refreshed token that cannot be saved is used anyway. The failure is logged
once, the save is tried again on each call, and `status` shows "could not save
the sign-in" until one works.

Each sign-in is in one of four states, which `Source` in
`internal/auth/source.go` keeps as its fields: ended when its session says
why it was refused, backingOff when it has trouble, unproven, or else
working. `Renew` starts the wait between refreshes after a 401, and only
`Accept` of a renewed token resets it:

```mermaid
stateDiagram-v2
  working --> unproven: renewed after a 401
  unproven --> working: upstream takes it
  working --> backingOff: upstream rejects it, or token endpoint down
  unproven --> backingOff: upstream rejects it, or token endpoint down
  backingOff --> unproven: renewed after the wait
  backingOff --> working: upstream takes a token
  working --> ended: refresh refused
  unproven --> ended: refresh refused
  backingOff --> ended: refresh refused
```

A token refreshed on expiry puts any state but ended back to working.
`status` shows every state but ended as signed in, and backingOff as
"renewing" with its reason. Only ended is saved, and
only a sign-in leaves it.

## Sign-in and the Keychain

Sign-in follows the MCP 2025-11-25 authorization spec through the official
MCP Go SDK's OAuth support (PKCE, the code exchange, RFC 8707 `resource`).
Nothing in it names a provider: every choice comes from the server's config
and the metadata it publishes, and nothing stands in for metadata the spec
requires, except what the spec itself allows.

```
probe (initialize, no token) ─► 401/403 challenge, or 200 + RFC 9728 metadata
  └► discover: protected resource metadata
        challenge names resource_metadata ─► that URL only
        otherwise ─► path-aware well-known URL, then the root
     ► each URL read
           ├─ found ──────────► its first authorization server
           ├─ path-aware fails, any way ─► the root
           ├─ last URL: 404 ──► not found
           └─ last URL: any other failure ─► refuse with that cause
     ► not found (the challenged URL, or the root, answered 404)
           ├─ authorization_server in config ─► that one
           └─ none ─► refuse: "publishes no sign-in metadata"
     ► that server's metadata (RFC 8414 / OpenID Connect, path-inserted
       or appended), else refuse
  └► SDK flow, reading only those documents (pinned, for this sign-in)
  └► code back from the browser ─► secret changed since the start? end
       ─► bind the client secret to that issuer ─► code exchange (sends it)
       ─► secret changed meanwhile? end ─► save, with the issuer, no secret
```

- **Discovery**: CoatCheck reads the metadata once, before the SDK, and
  the SDK's own reads of it get the documents it chose (pinned for the
  sign-in only), so what CoatCheck chose is what the SDK signs in to. Once
  discovery is done the sign-in is sealed: a metadata read of any other URL is
  refused, and every request after it, so the sign-in fails with "sign-in
  fallback refused" rather than reach a document CoatCheck did not choose.
  A challenge's `resource_metadata` URL is the only one read (the spec:
  that URL "when present; otherwise" the well-known URLs). Without one, the
  path-aware well-known URL is read, then the root, in the spec's order:
  the path-aware URL moves on to the root however it fails. A server whose
  challenged URL, or root well-known URL, answers 404 publishes none, and
  uses the config's `authorization_server` (the spec's "Abort or use
  pre-configured values"); any other failure to read that URL (a 5xx, the
  network, a challenged URL that does not parse, a document that is not this
  server's metadata) ends the sign-in
  with that cause, and nothing is sent or bound. Without an
  `authorization_server`, a server that publishes none fails before a browser opens with "publishes no sign-in
  metadata" and the next step, `coatcheck server edit --server <name>
  --authorization-server URL`. An authorization server without metadata is
  refused too. The 2025-03-26 fallbacks, the server's origin as its
  authorization server and default `/authorize`, `/token` and `/register`
  endpoints, are never used.
- **Client registration**, in the spec's order: a `client_id` in the
  config signs in as that pre-registered client, with its client secret from
  the state, or as a public client without one. With no `client_id`, an
  authorization server with `client_id_metadata_document_supported` gets
  CoatCheck's client ID metadata document
  (`https://campfireshuffle.github.io/coatcheck/client-metadata.json`,
  published from `docs/client-metadata.json`) if the daemon's redirect URL
  is one of the document's `redirect_uris`, the default listener's at
  `127.0.0.1` or `localhost`. Otherwise, and when the server takes no
  document, one with a `registration_endpoint` gets a dynamic registration
  naming CoatCheck (`client_uri`, `logo_uri`, `software_id` and
  `software_version`). With neither, the sign-in fails before a browser
  opens: "server needs a client ID". The SDK would try the metadata
  document before a configured client, so it is offered only when there is
  no `client_id`.
- **Scopes** (the spec's "Scope Selection Strategy"): the config's `scopes`,
  as they are, never replaced by discovered ones; else the challenge's
  `scope`; else the protected resource's `scopes_supported`; else none, and
  the request has no `scope` (the authorization server's `scopes_supported`
  is not used). Configured and discovered scopes are asked for as they
  are, `offline_access` alone too (the challenge's are authoritative).
  `offline_access` is added to a request that asks for something when the
  authorization server lists it, or publishes OpenID Connect discovery
  metadata; a request that asks for nothing stays without `scope`.
- **Step-up** (the spec's "Step-Up Authorization Flow"): a 403 with a
  Bearer `insufficient_scope` challenge, to a call with the current
  sign-in's token, records the challenge's `scope`. The sign-in keeps
  working, and `status` shows it signed in with "needs more access: sign in
  again for scope <scopes>". The next sign-in, which the user starts as any
  other, asks for the config's `scopes`, or else the scopes the current
  sign-in asked for, plus every recorded one. Lifetime: kept in memory
  only; set by each such 403, cleared by the next sign-in that succeeds, and
  dropped when the server is removed or moves to another origin. A
  restart forgets it, and the next 403 records it again. An `initialize`
  without a token that gets the 403 steps up the same way.
  An OpenID provider gets `prompt=consent` with it (OpenID Connect Core
  §11). A sign-in that ends with no refresh token shows `noRefreshToken`
  in `status`: it needs a new sign-in once the access token expires.
- **No challenge**: a server that answers `initialize` without asking for
  a token but publishes protected resource metadata at its well-known URL
  (path-aware first, then the root) is ready, and offered a sign-in, which
  runs from that metadata. A call it answers with 401 makes it need one,
  as for a challenge. One that publishes none needs no sign-in.
- An `iss` in the authorization response that the server doesn't advertise
  is accepted if it matches exactly (`AcceptUnadvertisedIss`, local policy
  that RFC 9207 §2.4 allows).
- `api_key = "<header>"` is a server that takes an API key instead of a
  sign-in: `Authorization` gets `Bearer <key>`, any other header the key as
  it is. It excludes `client_id`, `scopes` and `authorization_server`, and
  can't name a header HTTP sets itself or drops at the next hop (`Host`,
  `Content-Length`, `Transfer-Encoding`, `Trailer`, `Connection`, `TE`,
  `Upgrade`, `Keep-Alive`, `Proxy-Connection`, `Proxy-Authorization`,
  `Proxy-Authenticate`): every proxied request carries that header.

The browser redirect comes back to `/oauth/callback`. It sits outside `/v1`
because OAuth defines its contract, so it never needs a version. That page waits, up
to 45 seconds, for the code exchange and the saved session, then says
"Signed in" or why not.

- A failed sign-in is a tool error whose structured content is `{cause,
  detail}`: one plain line and the step that failed, never a body, query, token
  or the credential store's own error. A discovery request that failed before
  a later one succeeded is not that step. When every request succeeded but
  the SDK refused an answer, as metadata with a `javascript:` endpoint, the
  step is the last request, with "answer refused". The server's `signInError` in `status`
  keeps it until the next sign-in, a sign-out, or a change to the server's URL.
- The session is saved only once the whole flow succeeds, with the
  `resource` that the authorization request and the code exchange named (the
  protected-resource metadata's, which may be the origin). Every refresh
  names the same one. Metadata may publish its scheme and host in uppercase;
  the sign-in names it with both in lowercase, the spec's canonical form.

- A sign-in is the file `sessions/<server id>`. Sign-in writes a temporary
  file and renames it over that path; the rename is the commit. Renames and
  profile changes never touch it. Duplicate makes a new id, so a new server
  starts signed out.
- The files (`0700` folder, `0600` files) are encrypted with AES-256-GCM under
  one random key. That key is the only Keychain item, under the service
  `coatcheck`. Each file is bound to its id, so a file renamed to another id
  does not decrypt. Files have no size limit, which the Keychain's `security`
  command has (about 4 KB).
- Sign-out removes the file, whatever the server's kind: a server
  hand-edited to a skills folder loses its file on `sign_out` or
  `remove_server`. `remove_server`, and `set_server` moving a
  server to an origin its file is not for (or to a skills folder), save the
  config first and then sign it out, since a token is bound to the origin
  that issued it. Moving a server back to its file's origin, after a hand
  edit moved it away, keeps the sign-in. What a change signs out follows
  only from the config file as read and as saved, never from the running
  config.
  If the config cannot be saved, the change is refused and nothing changes.
  If the file then cannot be removed, the change stands and its result's
  `warning` says "the old sign-in could not be removed"; the CLI prints it.
  That file is never read or sent: its server is gone or on another origin.
- CoatCheck never deletes a sign-in on its own: only `sign_out`,
  `remove_server`, that `set_server`, and a config edit, by hand or not,
  that adds `api_key` do. A server with an `api_key` sends its key instead
  of OAuth, so its sign-in ends, and removing `api_key` again does not
  bring it back. A file whose server the config no longer has, or has at
  another origin, is never read or sent. It stays, so a server that comes
  back with the same id and origin (say, after a `git revert`) is signed in
  again.
- A server's client secret and API key are secrets, never config: they are
  the file `secrets/<server id>`, beside `sessions/`, encrypted with the
  same key and bound to `secrets/<id>`, and to the origin and `client_id`
  they were set for. Nothing returns a secret; status can say only whether
  one is set. A secret is used only for that origin and client. It lasts
  until it is cleared, the server is removed through CoatCheck, or a
  config edit, through CoatCheck or by hand, makes it a folder or command
  server, moves it to another origin, changes or removes its `client_id`,
  or adds `api_key` (the client secret) or removes it (the API key, so
  adding `api_key` back needs a new one); a sign-out keeps it, since a
  client secret is the app's, not the account's. A `duplicate_server` copy gets the client
  secret, bound as the original's is, since it is the app's, but not the
  API key, which is an account's. A change writes, copies and deletes its
  secrets in its own commit, once `config.toml` is saved and before any
  other change starts, so no change can leave a secret for a server that is
  gone or under an owner it no longer has; a secret that could not be
  written is the change's `warning`. As with sign-ins, a server removed by hand from
  `config.toml` keeps its file, never read, until it comes back.
- A client secret is bound to the authorization server it is sent to,
  just before it is first sent: by a code exchange, once the browser hands
  back the code, whatever the exchange's answer, or by a refresh. A
  sign-in that failed before its code exchange, or that the user refused,
  binds nothing. A bound secret goes to that server only (an issuer
  differing only by a trailing slash is the same): a server whose metadata
  later names another fails its sign-in, before a browser opens, with
  "authorization server changed", until the secret is set again.
- A client secret the user sets lives in `secrets/<id>` only. A session
  keeps the client_id and issuer it signed in with, never that secret: each
  refresh reads the secret the store holds now for that client and origin,
  and sends it only if it is not bound to another authorization server. A
  secret that was cleared, changed, or deleted by a config change is never
  sent again, after a restart too; a refresh without it that the
  authorization server refuses ends the sign-in. A sign-in reads the
  secret again when the code comes back: if it was cleared, changed, or
  deleted (with its client_id or its server) since the sign-in began, the
  sign-in ends without a code exchange, and one changed during the
  exchange is not saved. A client secret that
  dynamic registration issued (RFC 7591) is the sign-in's, not the
  store's: the session file keeps it, encrypted, with the client_id it came
  with, each refresh sends it, and it goes with the file. A session saved
  by an earlier build loses the client secret it stored on its first
  refresh, and needs one new sign-in. The file also says whether the
  sign-in used the configured client_id, which status labels
  `pre-registered`; otherwise its client_id says which: the client ID
  metadata document's URL, or one registration issued. Every save keeps it.
- Each server has one lock, held while its file is written or removed, and a
  generation that each sign-in and sign-out bumps, which ends a sign-in in
  progress; a refresh saves only while its `Source` is still the server's. Refreshed tokens are saved
  straight away, so a restart keeps the newest refresh token, but a refresh
  that started before a sign-out never writes the file back. A sign-out also
  cancels a sign-in in progress, and a sign-in saves its file only if no
  other sign-in or sign-out came since it started, so adding `api_key`
  ends one waiting on the browser too.
- A session is bound to the upstream origin (scheme and host) it was issued
  for. A token is never sent to a different origin, even after a hand edit.
  A URL that moves to another path at the same origin keeps the sign-in,
  whose refreshes still name the `resource` it was issued for.
- The daemon reads every sign-in file once at startup. If the Keychain was
  unavailable, it logs that once and reads the file again on the server's
  next call or `status`, so an unlocked Keychain needs no restart. Otherwise
  `status` answers sign-ins from what it read. Whether a client secret or
  API key is set is read from the server's secrets file on each `status`,
  with the Keychain key read once.
- A URL server whose sign-in, client secret or API key can't be read is
  unavailable, `credential store unavailable`, whatever its method: that
  comes before any sign-in state, and no set flag comes from a failed read.
  The proxy answers a call with the same words only when it can't read the
  sign-in or API key that the call needs. It reads a client secret only to
  refresh a token, so an unreadable one alone fails open: a server with a
  `client_id` whose upstream needs no sign-in shows unavailable, and the
  proxy still forwards its calls. A refresh that needs the unreadable
  secret fails the call with `refresh upstream token failed`. `sign_in`
  refuses with `credential store unavailable` when it can't read an API-key
  server's key or, on any other URL server, the Keychain key or a client
  secret the sign-in needs.

## Skills folders

A server with `dir` serves a folder of [Agent Skills](https://agentskills.io/specification)
over the MCP Skills extension (`io.modelcontextprotocol/skills`). CoatCheck
answers these requests itself, through the SDK's stateless Streamable HTTP
handler, as for the admin MCP; nothing is proxied.

- The folder is read at startup, and when `set_server` is given its `dir`,
  into an immutable snapshot, so the bytes served are the bytes hashed in the
  manifest. A new folder must load; the one a server already has may stay
  unavailable, with the reason.
- A skill is a subfolder with a valid `SKILL.md`. The frontmatter must pass both
  the `skills-ref` rules and the SEP-2640 name rule. Validation is deliberately
  conservative: rare valid shapes may be skipped. Each skipped skill is
  logged and listed with its reason in the server's `skipped` in `status`; a
  folder with none left gives the first two reasons. A repeated key is
  refused with yaml.v3's reason, which gives both line numbers.
- Hidden files and folders are skipped without a reason. Symlinked skill
  folders, skills holding a symlink, and skills over 512 files or 16 MiB are
  skipped with one.
- Folder servers expose no tools and need no sign-in.
- Every result with cache hints, such as `resources/read` and `skills/list`,
  says `ttlMs: 60000` and `cacheScope: private`: the snapshot changes only on
  a reload.

## Stdio servers

A server with `command` runs a stdio MCP server (`internal/stdio`). Each
Streamable HTTP session gets its own child process. The go-sdk transports
speak both sides, and a pump passes each message from one to the other
unchanged.

```mermaid
flowchart LR
  H[Harness] -->|"POST initialize, no session"| N[start child]
  N --> T["StreamableServerTransport (session id from crypto/rand.Text)"]
  H -->|"Mcp-Session-Id"| T
  T <-->|pump| C[IOTransport]
  C <-->|"stdin / stdout"| P[child process group]
  P -->|stderr lines| L["daemon log as [name] …, last 20 in status"]
```

- **Why one process per session.** A stdio server expects one client: its
  request ids, subscriptions and state belong to it, and it sends requests
  with no way to say which client should answer. Sharing a process would
  mean rewriting ids and routing those requests. The SDK's
  `StreamableHTTPHandler` serves only an `mcp.Server`, so a small handler of
  ours maps `Mcp-Session-Id` to a session.
- **Start.** An `initialize` without a session starts the child. Any other
  request without a session, including a 2026-07-28 sessionless one, gets
  400; a dual-era client then falls back to `initialize`. An unknown session
  gets 404.
- **Command.** `command` is split with go-shellwords, with no expansion, and
  run without a shell. An unquoted shell operator (`|`, `;`, `&`, `<`, `>`)
  fails validation and points to `sh -c '…'`. The program is looked up on the child's own `PATH`.
  The child runs in `cwd`, by default the home folder, in a process group of
  its own.
- **Environment.** The daemon reads the login shell's environment once
  (`$SHELL -l -c '/usr/bin/env -0'`, 10 seconds). Without `SHELL`, as under
  launchd, the shell is the user's `UserShell` from `dscl`. The shell starts from the
  basics, as in a new terminal: the PATH
  `/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin`
  and those of the daemon's `HOME`, `USER`, `LOGNAME`, `SHELL`, `TMPDIR` and `LANG`
  that are set (the login shell and the temp folder when the daemon has none), so nothing else of the daemon's environment reaches a child. If there is no
  shell or it fails, the child gets those basics. The server's `env` goes on top. Values are plain text; there is no secrets store.
- **Stop.** DELETE, 15 minutes with no request open (an open GET stream
  keeps the session), a new session past 16 for the server (it ends the
  least recently used one with no request open, never a busy one), any change to `command`, `env`
  or `cwd` (a rename is none), removing the server, shutdown, and an
  `initialize` that ends before any of a 2xx answer is written each end
  the session. Its calls in flight get a JSON-RPC error, except at shutdown,
  where they are dropped when the HTTP server closes. The host first lists
  the child's descendants by parent PID (one snapshot of the process table:
  `kern.proc`, read with `unix.SysctlKinfoProcSlice`; `/proc` on Linux),
  which finds those that left the group too,
  such as a browser started with `setsid`. It closes the child's stdin and
  gives it 1 second to exit, then sends the group and each listed
  descendant SIGTERM and gives them another second, then SIGKILL, so what
  `npx` or `sh` started stops too. A process that left the group and whose
  parent had already exited belongs to launchd and can't be traced to the
  child, so it keeps running.
- **Exit.** When a child exits, the host first takes the bytes left in the
  stdout and stderr pipes, then at once kills its process group and every
  descendant it can still trace. A child can't exit while it writes, so those
  bytes end what it wrote; anything the group writes later is dropped. The harness gets
  all of stdout's, as slowly as it reads, and the log all of stderr's. Then
  both pipes close, even if something outside the group still holds them
  and writes. Messages have no size cap, as over HTTP. A child that exits
  ends its session: each call it left gets a JSON-RPC error with the exit
  status and last stderr line, and then the session is gone, so the next
  request gets 404 and the harness starts a new one. A child is never
  restarted inside a session.
- **Backoff.** A child that exits within 10 seconds of starting is a
  failure, even if it answered `initialize`. A child still alive 10 seconds
  after it started resets the count at that moment, answered or not, and
  `status` stops showing "keeps exiting". After
  3 in a row (a child that can't start counts too, and reads "can't start"),
  new sessions get 503 "coatcheck: <name>: keeps exiting: <reason>" for 1
  second, doubling to 5 minutes, and `status` shows the reason.
- **Check.** Starting the daemon, adding a server or changing what it runs
  starts it once and
  initializes it with a go-sdk client, within 10 seconds. `set_server` waits
  for it as for a URL check; a failure shows in `status` until a child
  answers `initialize`. Removing or changing the server, or stopping the daemon, stops a
  check in progress the same way.
- **Known gap.** The pump can't tie the child's notifications or requests to
  the HTTP request in flight; the SDK keeps that link in an unexported
  context key. They go to the session's GET stream. With no GET open,
  notifications are dropped, and requests get a JSON-RPC error at once so
  the child never waits.

## The admin MCP

Under `/v1` there are three routes: `/v1/mcp/<server>`, `/v1/admin/mcp` and
`GET /v1/icons/<host>` (see [Site icons](#site-icons)). Anything else under
`/v1` is not found: `coatcheck: no such endpoint; next: coatcheck status`.
The sign-in callback is `/oauth/callback`. Every request passes one guard:

```mermaid
flowchart LR
  R[Request] --> L{listen on loopback?}
  L -->|yes| H{Host names this machine?}
  L -->|no| O
  H -->|no| F[403]
  H -->|yes| O{Origin, if any, is the listener's own?}
  O -->|no| F
  O -->|yes| N[Route]
  N -->|"GET /v1/icons/…"| S{Sec-Fetch-Site absent, same-origin or none?}
  S -->|no| F
  S -->|yes| I[Icon]
```

On a loopback listener the `Host` must be a loopback, private, unspecified
or own IP, `localhost`, the machine's hostname, or a name under `.localhost`,
`.local` or `.internal`, on any port. That blocks DNS rebinding. The guard
runs on every route, so the admin MCP and skills servers turn off the SDK's own
Host check. On any other
listener the owner chose the network, so every `Host` passes. In both cases
an `Origin`, when present, must be `http://` and the listen address,
`127.0.0.1` or `localhost` on its port, which blocks requests from other web
pages. A tool call that carries an
`Origin` also needs `X-Coatcheck: 1` (the body is read with case-sensitive
keys, as the SDK reads it, so `"METHOD"` never hides a `"method"`), which a page on another origin cannot
add without a CORS preflight that CoatCheck never grants. Clients without an
`Origin`, such as the CLI and agents, need no header. The icon route adds a
check of its own after the guard, since an `<img>` sends no `Origin`: see
[Site icons](#site-icons).

The endpoint is the official Go SDK's stateless Streamable HTTP handler. Each
tool takes one Go input struct in `internal/server/tools.go`. Its tags are
the tool's input schema (`json`; `help` as each description, or
`description` where the tool says more than the command; `format`,
`pattern` and `maxLength`, such as `uri` on a url) and the CLI's options (Kong).
Its `validate` runs in the daemon alone, before the SDK checks the schema; the
CLI and the UI show what it answers. A refusal about one field, from
`validate` or from the config (a `url` that is CoatCheck itself, a missing
server or profile, a `name` already used), names it as structured content:
`{"field": "url"}`. An empty `name`, `url`, `dir` or `command` is refused under
its own field, and a new server with none of the last three under `url`. The SDK's schema errors quote the value they refuse
([#44](https://github.com/campfireshuffle/coatcheck/issues/44)), and so do
its refusals of a body that is not JSON-RPC and of params it cannot decode.
So arguments that are not a JSON object, a `client_secret` or
`api_key_value` that is not a string or null, a body the SDK cannot decode,
params that are not an object, and a `tools/call` whose params do not decode
are refused first, with a message that quotes nothing. A missing target is `server`, `profile` or `profiles`; one removed since the
daemon started is named by the name it had, also when the call has its id.
Every changing tool's result has a `message`, what it did in the words the CLI
prints, and may carry a `warning`: what a saved change left undone.

| Tool | Does | CLI |
| --- | --- | --- |
| `status` | Servers (with `transport`), profiles, endpoints, sign-in state (`label`, the state in words; `notes`; `signInNeeds`, the `set_server` field to fill in before a sign-in can start; `signInStarts`, whether `sign_in` would sign in), config and state paths, `listen`, the `admin` URL and a `listen` waiting for a `restart` | `status [--json]`, `settings` |
| `set_server` | Adds a server (`name`, and `url`, `dir` or `command` with `env` and `cwd`), or changes the one `server` names; fields left out stay, and an `api_key_value` alone goes in `Authorization`. Returns the server with `changed` and `signedOut` | `server add`, `server edit` |
| `duplicate_server` | Copies a server, signed out, into the same profiles, as `name` or the next free name | `server duplicate` |
| `remove_server` | Removes a server and its sign-in. Returns its `id` and `name` | `server remove` |
| `link` | Puts a server in a profile, or with `unlink` takes it out | `server link`, `server unlink` |
| `sign_in` | Signs in; may open the browser | `sign-in` |
| `sign_out` | Forgets a sign-in | `sign-out` |
| `set_profile` | Adds a profile, or renames it or changes its icon. Returns the profile with `changed` | `profile add`, `profile edit` |
| `remove_profile` | Removes a profile; its servers stay. Returns its `id` and `name` | `profile remove` |
| `export` | The `mcpServers` entries, for all servers or some profiles, and their order | `export`; the CLI writes `--path` itself |
| `set_settings` | Writes `listen` to the config, to apply after a restart; empty is the default | `settings --listen ADDR` |

Servers and profiles are named by name or id. `status` lists them by name,
numbers by value (`svc-2` before `svc-10`), the order the CLI prints and the
UI starts in. Tools that change or remove what exists (`set_server`,
`set_profile`, `remove_server`, `remove_profile`, `sign_out`,
`set_settings`) are marked
destructive. The endpoint also serves one bundled skill, `coatcheck`, that
explains the tools. No result carries a stored token.

Every command but `serve` and `ui` calls a tool and prints
the result: a command that changes something prints the tool's `message`. The
CLI adds only what its side of the call has: the folder a relative path is in,
secrets typed or piped in, and a harness's file. `coatcheck`, or a group such as `coatcheck server`,
with no command prints its help. The CLI finds the daemon at the address in
the state's locked `daemon` file, never in the config, and checks that the
daemon's `status` names the same state before the first call, so it never
changes another state's config or sign-ins. While the config is missing or
does not load, reads, export, sign-in and sign-out still work, and changes
get the daemon's refusal (`config.toml is missing; restore it first`, or the
parse error). With no `daemon` file, an unlocked one, or nothing but another
program answering there, it says how to start the daemon.
A released CLI refuses a released daemon of another version before any call,
and any CLI refuses a tool whose output schema lacks a field it reads; the
refusal names both versions and the side to update (`brew services restart
coatcheck (or stop and rerun coatcheck serve)` for an older daemon, as after
`brew upgrade`, or `brew upgrade coatcheck` for an older CLI).
`status` prints the config's problem (`configError`, in the error form) and
the `restart` note to stderr and the table to stdout. `export --path` counts an entry as CoatCheck's when its URL is an
endpoint on the daemon's port at its host, or at any loopback host for a
loopback daemon, or, for a server being exported, an endpoint at that host
with its suffix on any port (written before `listen` changed), so
`listen = "localhost:PORT"` and the `127.0.0.1:PORT` it binds are one daemon.
An update sets only `type` and `url` in such an entry; its other keys stay.
Such an entry under another key stands for the server its endpoint's suffix
routes to. If the key is the name in that endpoint, CoatCheck wrote it, so it
moves to the server's current name in place; otherwise it is the user's alias
and keeps its key. A key that isn't CoatCheck's but has a CoatCheck server's
name stops the export before anything is written. So does an `export`
result whose `order` doesn't list each server once, such as an older
daemon's, which has no `order`: the CLI prints and writes nothing, since the
file's CoatCheck entries left out of the order would be removed.
Servers are written in natural order, as `status` lists them, and the file
always ends in one newline.
A call gives up after 10 seconds, a sign-in after 6 minutes. Options are
named; there are no positional arguments.

## Web UI

The UI is a React app in `web/`, built by Vite and embedded with `go:embed`.
It calls the admin tools through the official MCP TypeScript client, loaded
apart from the page so it never delays the first paint. A request that gets no
answer reads as "CoatCheck isn't running"; an HTTP or JSON-RPC refusal, or a
tool error, shows the daemon's message in the toast.

```
┌───────────────┬──────────────────────────────────────┐
│ All servers   │ work                      ⧉ + Server │
│ No profile    │ ┌──────────────────────────────────┐ │
│ Profiles   +  │ │ ☑ linear   ● ready       ⧉  ⋯   │ │
│ 💼 work    2  │ │ ☐ sentry   [Sign in]     ⧉  ⋯   │ │
│ 🏡 home    ⋯  │ └──────────────────────────────────┘ │
│               │ [1 selected│Profiles Copy Delete│×]  │
│ Settings      │                                      │
└───────────────┴──────────────────────────────────────┘
   ↔ drag to resize (width kept in px); the trigger hides the sidebar
```

The sidebar chooses what the list shows: every server, those in no profile,
or one profile's. A profile's menu (right-click, or the ⋯ that takes the
count's place on hover) edits its name and icon, copies its MCP JSON or deletes
it. The emoji picker's code loads when the profile dialog opens; until it
arrives, a plain search field takes the keys typed into it. On a desktop the sidebar and the list are two `react-resizable-panels`
panels; the sidebar's width in pixels is saved in `localStorage` after a drag,
so a wider window shows it as wide. The trigger, or a drag to the edge,
collapses it for the visit. On a phone the sidebar is a sheet. The list is one TanStack Table sorted by name or status,
with a checkbox column for selection (select all, Shift for a range). A
row's subtitle is its host, command or folder. Its icon is the one the user
picked; when that is `auto`, its site's icon if the daemon has one; else, or
if the image fails to load, its type's glyph. The server dialog edits its icon. Its Type switch reads HTTP · stdio · Skills; stdio takes a command,
`NAME = value` rows for the env, each name once, and an optional working
folder. A long form scrolls between its title and its buttons. A stdio server
in trouble shows the same amber state as any other, with the exit status and
last stderr line as its reason. A row's
menu edits the server, ticks its profiles, duplicates it, signs it out or
deletes it. While rows are selected a bar below the list does the same to all
of them: Profiles, Copy MCP JSON, Sign out, Delete; on a phone it shows only
icons. Sign out turns off rather than leaving, so the bar keeps its width. Dropping a row (`@dnd-kit/react`) on a
profile adds it there, and a selected row carries the whole selection, itself first.
Drags start from a mouse
or pen only; on touch, selection and the bar do the same. Profile changes are
one `link` call per server and profile, sent one after another, never a whole
list of profiles. Every change is a TanStack
Query mutation: it cancels status reads in flight and shows its result at once,
the status poll holds while any change is pending, and the last one to finish
reads the status again. Deleting a server, signing out and deleting a profile are
undoable until their toast closes. Sonner's timer is the undo window: it pauses
while the toast is hovered or focused and while the tab is hidden. Sonner
resumes it only when a pointer leaves, so focus leaving the toast after ⌥T
resumes it the same way. Then the
calls for all their targets go at once, and the list is read again whether or
not they all succeed. Starting a sign-in takes the server out of a sign-out
still waiting, as Undo does. A Delete from a menu moves focus to the next item. An
Edit dialog whose server or profile is deleted or renamed elsewhere closes and
says so. The page has no rules of its own: the server dialog sends what changed and shows a refusal in the daemon's words under its
field, or under the address when it names none, with Edit beside a taken name. Only a variable set twice stops in the
form, since `set_server` takes variables by name. Sign in opens the dialog at the field `signInNeeds` names. A rejected save focuses the first wrong field and
scrolls its reason into view; only the variable rows at fault turn red. Copy MCP JSON (the header's copy button, a profile's menu, the bar) copies the admin `export` tool's
entries for the servers in view, in the profile, or selected. Settings show the address, the config and state paths and
the admin MCP endpoint (`127.0.0.1` for an unspecified host), and a Listen
field. It starts from the address waiting for a restart, if any, saves through
`set_settings` and reads `status` again to say when a restart is needed. While `status` has a `configError`, a banner above the list
shows it and every control that would change the config is off; copying,
signing in and signing out still work, since they never write it.

## Site icons

A server whose `url` is `https://` on a domain name (not an IP, `localhost`,
a `.localhost` name or a single label) and whose icon is `auto` shows its
site's icon. The daemon fetches it itself with besticon, so no host name goes
to a third-party favicon service. Reading `status` starts a fetch in the
background for each such host with no icon kept or an expired one, unless
a check of it went unanswered in the last hour; a later
`status` gives the server a `favicon`, a URL on the daemon whose `?v=`
changes when the icon does.

- **What it fetches.** `https://<host>` first. If that fails or has no icon,
  its parent domain, one label dropped: `mcp.example.com` becomes
  `example.com`; a two-label host has no parent. Each HTTP request besticon
  makes gives up after 5 seconds; nothing bounds the whole fetch, which may
  make several requests.
- **What it keeps.** The best icon between 16 and 256 pixels, as PNG, ICO, GIF
  or JPEG, in the state's `icons/`. SVG, which can carry script, and anything
  over 256 KB are never kept.
- **How long.** A found icon is fetched again after a month. A site that
  answers every request with no usable icon is kept as `<host>.none` and
  tried again after a day. A check that finds no icon while any request (the
  page, a redirect, an icon) got no answer (offline, DNS, a refused or
  timed-out connection, a 5xx, a body cut off, even a 404's) changes nothing
  kept: an old icon is still served, and the daemon asks again after an hour.
  besticon reports what it couldn't reach as no icon, so the fetch watches its
  requests to tell. It can't see a request besticon drops before asking:
  besticon looks up an icon URL's host first and silently skips the URL if
  the name doesn't resolve or is private, so an icon on a host that fails
  DNS counts as no icon, and a check that finds no other writes
  `<host>.none`.
- **Who gets it.** `GET /v1/icons/<host>` answers only for a host of a
  configured server, else 404 `coatcheck: no site icon`. It answers only the
  daemon's own UI. A request with a foreign `Origin` is refused first by the
  guard, with 403 `coatcheck: forbidden origin`. Past the guard, the route
  sets `Cross-Origin-Resource-Policy: same-origin` on every answer, and a
  request whose `Sec-Fetch-Site` is present and not `same-origin` or `none`
  gets 403 `coatcheck: forbidden cross-origin request`. So a page elsewhere
  can't tell configured hosts from others by whether an image loads. The image goes out with `X-Content-Type-Options: nosniff` and
  `Content-Security-Policy: default-src 'none'; sandbox`.
- **Tests.** Only `serve` turns icons on (`ShowIcons`), and `ShowIcons` does
  nothing in a test binary (`testing.Testing()`), so a Go test that runs
  `serve` fetches no icon. `icons.New`, the one real fetch, is called only
  from `ShowIcons`; the icon tests give the cache a fake fetch. No test
  reaches the network.

## Libraries

Protocols come from libraries: the MCP Go SDK (admin MCP, folder servers,
stdio servers, sign-in), `golang.org/x/oauth2` (tokens and refresh),
`httputil.ReverseProxy` (proxying), Kong (flags), `gopkg.in/yaml.v3`
(frontmatter), go-keyring (the Keychain), go-shellwords (stdio command lines), httpsnoop (whether a
stdio session's `initialize` was answered), gjson/sjson
(`export --path`, and the resource that sign-in metadata names), renameio (atomic file writes) and besticon (site icons). What stays ours, and why:

- **RFC 8707 on refresh** (`withResource` in `internal/auth/source.go`). The SDK refreshes
  through `oauth2.Config.TokenSource`, which sends no `resource`; a transport
  adds the one the sign-in used. Refreshes follow redirects only within the
  token endpoint's origin, as the SDK's code exchange does.
- **The proxy's policy** (`internal/proxy`). `ReverseProxy` moves the bytes
  and an `http.Client` follows same-origin redirects; ours picks the target,
  adds the server's token, refreshes it once on a 401 and turns a missing
  sign-in into a 503. `oauth2.Transport` has no per-request token source,
  forced refresh or error mapping.
- **The sign-in probe** (`probe` in `internal/auth`). It reads the first answer
  to a bare `initialize`, including a 401 challenge that the SDK client would
  hide by starting its own flow.
- **The encrypted files** (`internal/vault`). The standard library's
  AES-GCM seals them and go-keyring holds their key. `99designs/keyring`
  has its own file store, but its writes aren't atomic, it doesn't bind a
  file to its name, and its Keychain backend needs cgo, which releases are
  built without.
- **The stdio pump and session table** (`internal/stdio`). The SDK has both
  transports but no handler that serves a transport per session without an
  `mcp.Server`, and no process groups.
- **Skill rules** (`internal/skills`). The `skills-ref` and SEP-2640 rules have
  no Go library; YAML parsing is yaml.v3's.
- **Locks.** `Server.commit` orders config changes and reloads; `Server.mu`
  guards the running config and its maps; `signInsMu` the running sign-ins.
  In `auth`, `Manager.mu` guards the accounts, each account's lock orders its
  file writes against a sign-out, and `Source.mu` runs one refresh and
  one state change at a time, so a forced refresh happens once for a
  rejected token. `Manager.refreshing` is read-locked by each refresh, and
  locked for good by `Close`. The vault's
  lock reads the Keychain key once but retries after a failure, which
  `sync.Once` cannot. `stdio.Host.mu` guards the stdio servers, their
  sessions and failure counts.

## Security

CoatCheck doesn't authenticate clients. Anything that can reach its address
can use your signed-in servers. That is tracked in
[issue #2](https://github.com/campfireshuffle/coatcheck/issues/2).

### On your Mac (the default)

By default it listens on `127.0.0.1:7777`, so only processes on your Mac can
reach it. There it answers only requests addressed to this machine or a local
network name, which stops DNS rebinding. The admin MCP refuses browser
requests from other sites in every mode, so the UI works only on your Mac, at
`127.0.0.1` or `localhost`.

### From other devices

To use it from other devices, such as over a tailnet, listen on every
network and restart:

```sh
coatcheck settings --listen 0.0.0.0:7777
brew services restart coatcheck
```

Then any device that can reach your Mac on port 7777 can use your sign-ins,
with no check of who it is. Only do this on a network you trust, and block
the port elsewhere with a firewall or tailnet ACLs.

- Sign in from a browser on the Mac itself.
- Exports and printed endpoints still use `127.0.0.1`; other devices use your
  Mac's address instead.
- Use `0.0.0.0`, not one address such as `192.168.1.5`. Sign-in sends the
  browser back to the listen address over plain http, and sign-in servers
  accept that only for a loopback address.

## Not done on purpose

- **No merging.** Each endpoint is one upstream server. Combining servers or
  renaming tools would change what the harness sees.
- **No client configuration.** The daemon never edits a harness's file. You
  paste the endpoint, or run `coatcheck export --path`, which writes the one
  file you name and only when you ask.
