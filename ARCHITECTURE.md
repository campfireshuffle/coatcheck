# Architecture

CoatCheck is one Go binary. `coatcheck serve` runs a single HTTP listener on
loopback (default `127.0.0.1:7777`). It serves the MCP endpoints, the `/v1`
management API and the embedded web UI. The CLI talks to that daemon over the
same API.

## Model

The config file (`$XDG_CONFIG_HOME/coatcheck/config.toml`, by default
`~/.config/coatcheck/config.toml`; `COATCHECK_CONFIG` overrides it) holds what
you declare: `listen`, `admin` and two lists. It can live in a dotfiles repo.

- A **profile** has an `id`, a `name` and an `icon` (a short text label,
  usually one emoji). The profile named `default` always exists, cannot be
  removed or renamed, and reads as "No profile". Deleting another profile
  never deletes a server: its servers move to `default` with their sign-ins.
- A **server** has an `id`, a `name`, an `icon`, exactly one of `url` (an
  upstream MCP server) or `dir` (a folder of skills) and one `profile`. A
  server without a profile is in `default`. A `dir` may start with `~/`; the
  file keeps it and loading expands it.

Ids are UUIDv7, assigned by CoatCheck. Names are lowercase letters, digits and
dashes, unique across all servers. Two accounts on one upstream are two
servers with the same `url`.

```toml
[[profiles]]
id = "01938a6e-2b1c-7d4e-9f00-3f2a9c1d8e7b"
name = "work"
icon = "💼"

[[servers]]
id = "01938a6e-4c2d-7e5f-a011-9a8b7c6d5e4f"
name = "linear"
url = "https://mcp.linear.app/mcp"
icon = "auto"
profile = "01938a6e-2b1c-7d4e-9f00-3f2a9c1d8e7b"
```

Only a change you make rewrites the file: adding, editing, moving or removing
a server, or changing a profile. Signing in, refreshing, signing out and
starting never do. Writes are atomic, go through a symlink to its target, keep
the file's mode, and give the same declarations the same bytes, so a dotfiles
repo sees only what changed.

The **state** is what CoatCheck records for itself and never syncs. It lives
in `$XDG_STATE_HOME/coatcheck` (by default `~/.local/state/coatcheck`;
`COATCHECK_STATE` overrides it). A config other than the default one keeps its
state in a `state` folder beside it, so a throwaway `COATCHECK_CONFIG` never
touches the real sign-ins. `state.json` maps each server id to its sign-in;
without one, the server is signed out. Moving a server keeps it. `sessions/`
holds the encrypted sessions.

```json
{
  "credentials": {
    "01938a6e-4c2d-7e5f-a011-9a8b7c6d5e4f": "5f0c7e2a9b8d4c6e1f3a5b7c9d0e2f41"
  }
}
```

A server that disappears from the config, by a hand edit or a pull, keeps
its entry until the next save of the state, which drops it and deletes its
session. A config that still names a `credential` is refused with one line.

Whether a server needs a sign-in is never stored. At startup, and when a
server is added or moved, coatcheck sends it an `initialize` without
credentials: an MCP answer means Ready, an OAuth challenge means it needs a
sign-in, and anything else marks it unavailable with the reason. Reading the
status checks unavailable servers again.

Each server has one endpoint:

```
/v1/mcp/<profile>-<pid12>/<server>-<sid12>
```

`pid12` and `sid12` are the last 12 hex digits of the ids. Both suffixes
route; the names are there for people, so a rename keeps pasted URLs working.
A move records the old pair in the server's `aliases`, so its old URL keeps
reaching it. Each pair reaches at most one server, and an alias never changes
hands: a move onto another server's alias gives the moving server a fresh id,
keeping its sign-in. Any other pair is not found. Suffixes are
unique; a clash when creating an id rolls a new one.

A config from before one profile per server lists a server's profiles as
`profiles = [{ id }]`. Reading it splits each such server into one server per
profile. The first keeps the id and name; the others are named
`<server>-<profile>` and get an id derived from both ids, so every read agrees
until your next change writes the new shape. The others keep their old pair
as an alias, so a split-off profile's old endpoint still reaches its own copy,
even after that profile is deleted.

Configs in older shapes (`[servers.<name>]` tables, profiles-first files,
profiles with `color` or `description`, servers listing bare profile ids) are refused with one line that names
the current shape.

## Request path

CoatCheck is a passthrough. It does not merge servers, rename tools or parse
responses beyond reading the JSON-RPC method for the activity log.

```mermaid
flowchart LR
  H[Harness] -->|"POST /v1/mcp/work-…/linear-…"| G[Host/Origin guard]
  G --> R[Route by id suffixes]
  R -->|dir server| S[Skills snapshot]
  R -->|url server| P[Reverse proxy]
  P -->|"token for the server's credential"| K[(Keychain)]
  P -->|"Authorization: Bearer …"| U[Upstream MCP server]
```

For a URL server the proxy:

1. Strips the harness's `Authorization`, `Cookie` and `Origin` headers.
2. Rewrites scheme, host and path to the upstream URL. The harness's query
   string passes through byte for byte. Upstream URLs with a query are refused.
3. Adds the server's access token, refreshing it first if needed.
4. Streams the response back unbuffered, SSE included. It never asks for
   compression the harness did not, so encoding and `Content-Length` pass through.
5. Makes `Location` absolute and relays it only if it stays on the upstream's
   origin. Otherwise it returns 502, so a redirect never lands on CoatCheck's API.
6. Adds `Content-Security-Policy: sandbox` and `X-Content-Type-Options: nosniff`,
   so upstream content never runs as a page on the UI's origin.

A missing or rejected sign-in returns 503 with `coatcheck login <server>`.
It never returns 401, which would make the harness start its own OAuth flow.

Each call is recorded in a bounded in-memory activity log. On `initialize`
it also records `clientInfo.name`, which `status` shows as recent clients.

## Sign-in and the Keychain

Sign-in uses the official MCP Go SDK's OAuth support: protected-resource and
issuer discovery, dynamic client registration and PKCE. Registration names
CoatCheck (`client_uri`, `logo_uri`, `software_id` and `software_version`).
The browser redirect comes back to `/v1/oauth/callback`. That page waits, up
to 45 seconds, for the code exchange and the saved session, then says
"Signed in" or why not.

- A failed sign-in returns 502 with `{cause, detail}`: one plain line and the
  failed request, never a body, query, token or the credential store's own
  error. The server's `signInError` in `/v1/status` keeps it until the next
  sign-in, a sign-out, or a change to the server's URL.

- Each session is saved under a new random id. Saving the state with that id
  for the server is what signs it in. Renames and moves never touch the
  session.
- The daemon keeps sessions as files in the state's `sessions/` (`0700`,
  each file `0600`), encrypted with AES-256-GCM under one random key. That key
  is the only Keychain item, under the service `coatcheck`. Each file is bound
  to its id, so a file renamed to another id does not decrypt. Files have no
  size limit, which the Keychain's `security` command has (about 4 KB). A
  session from an older version, still a Keychain item, moves to a file the
  first time it is read.
- Sign-out, removal and a change of origin drop the reference from the state,
  which signs out. Once the state is saved, coatcheck deletes exactly the
  sessions that change dropped. A delete the Keychain refuses is logged; it
  never fails the change, and the session stays unreachable because nothing
  refers to it. CoatCheck never deletes a session its own state was not referring
  to, so configs sharing one Keychain never sign each other out.
- Refreshed tokens are saved straight away, so a restart keeps the newest
  refresh token. A logout during a refresh or a sign-in wins: the late result
  is dropped.
- A session is bound to the upstream origin (scheme and host) it was issued
  for. A token is never sent to a different origin, even after a hand edit.
- The daemon reads every session once at startup. `status` answers from that
  state and does not touch the Keychain per request.

## Skills folders

A server with `dir` serves a folder of [Agent Skills](https://agentskills.io/specification)
over the MCP Skills extension (`io.modelcontextprotocol/skills`). CoatCheck
answers these requests itself; nothing is proxied.

- The folder is read at startup and on reload into an immutable snapshot, so the
  bytes served are the bytes hashed in the manifest.
- A skill is a subfolder with a valid `SKILL.md`. The frontmatter must pass both
  the `skills-ref` rules and the SEP-2640 name rule. Validation is deliberately
  conservative: rare valid shapes may be skipped, and each skipped skill is
  logged.
- Hidden files are skipped. Skills with symlinks, over 512 files or over 16 MiB
  are skipped.
- Folder servers expose no tools and need no sign-in.

## The /v1 surface

Every `/v1` route requires a loopback `Host` and, when present, a matching
local `Origin`. This blocks DNS rebinding and requests from web pages.
Mutating REST requests also need `X-Coatcheck: 1`, which a browser cannot add
cross-origin without a CORS preflight that CoatCheck never grants.

| Route | Method | Purpose |
| --- | --- | --- |
| `/v1/status` | GET | Servers, profiles, endpoints and sign-in state |
| `/v1/profiles` | GET | Profiles and their endpoints |
| `/v1/profiles/<ref>` | GET, PUT, DELETE | One profile; PUT takes `{name?, icon}` |
| `/v1/servers/<ref>` | PUT, DELETE | PUT takes `{url or dir, profile?, icon?, name?}`; a new profile moves it |
| `/v1/sign-in/<server>` | POST | Start sign-in |
| `/v1/sign-out/<server>` | POST | Forget a sign-in |
| `/v1/oauth/callback` | GET | OAuth redirect |
| `/v1/activity` | GET | Recent calls |
| `/v1/reload` | POST | Reload the config and skills folders |
| `/v1/admin/mcp` | MCP | Administration |

`<ref>` is a name or an id. PUT replaces the whole definition.

The admin MCP endpoint is built on the official Go SDK. Its seven tools
(`status`, `set_server`, `remove_server`, `sign_in`, `sign_out`, `set_profile`,
`remove_profile`) call the same functions as the REST routes. Tools that can
change URLs or forget sign-ins are marked destructive. It also serves one
bundled skill, `coatcheck`, that explains the tools. No response carries a
stored token. Set `admin = false` to turn it off.

## Web UI

The UI is a React app in `web/`, built by Vite and embedded with `go:embed`.
It uses only the public `/v1` API. It shows one row per server, grouped by
profile or not at all. A row moves to another group by drag (`@dnd-kit/react`)
or by Move to in its menu, which is the keyboard path; it moves at once and
the request follows. Removing a server, signing out and deleting a profile are
undoable for a few seconds before the request is sent.

## Not done on purpose

- **No merging.** Each endpoint is one upstream server. Combining servers or
  renaming tools would change what the harness sees.
- **No client configuration.** CoatCheck never edits a harness's config. You
  paste the endpoint yourself.
