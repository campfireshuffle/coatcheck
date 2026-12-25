# Sign-in methods

Most servers need nothing but **Sign in**: CoatCheck reads the server's
sign-in metadata and registers itself. This page is for the servers that
need more: your own OAuth client, a sign-in service the server doesn't
name, or an API key.

## How CoatCheck picks a method

CoatCheck follows the order of the MCP authorization spec's "Client
Registration Approaches". The first one that fits wins:

| Order | Method | Used when | Status says |
|---|---|---|---|
| 1 | Pre-registered client | The server has a `client_id` | `pre-registered` |
| 2 | Client ID metadata document | The sign-in service takes one, and the daemon's redirect URL is one the document lists | `client ID document` |
| 3 | Dynamic registration | The sign-in service has a registration endpoint | `registered` |
| 4 | None | Neither | `needs client ID` |

```mermaid
flowchart TD
  start([Sign in]) --> id{client_id set?}
  id -->|yes| pre[Sign in as your client]
  id -->|no| doc{Service takes a client ID document?}
  doc -->|yes, and a listed redirect URL| cimd[Sign in as CoatCheck's document]
  doc -->|no| reg{Service registers clients?}
  reg -->|yes| dcr[Register, then sign in]
  reg -->|no| need[needs client ID]
```

The client ID metadata document is
`https://campfireshuffle.github.io/coatcheck/client-metadata.json`. It lists
the redirect URLs `http://127.0.0.1:7777/oauth/callback` and
`http://localhost:7777/oauth/callback`, so it fits a daemon listening at
`127.0.0.1:7777` (the default), `localhost:7777`, or `0.0.0.0:7777`, whose
redirect URL uses `127.0.0.1`. A daemon at any other address, such as
`127.0.0.1:7778` or `[::1]:7777`, skips the document: it registers if the
sign-in service takes registrations, else it stops at `needs client ID`.

A server with an `api_key` skips all of this: it sends the key, and never
signs in. Adding `api_key` to a server ends its sign-in, even one still
waiting on the browser; `server edit` then says
`signed out: the server uses an API key`, with the step that sets the key
if it has none.

## The fields

Each field is optional and applies to URL servers only. Set them with
`coatcheck server add` or `server edit`, the admin MCP's `set_server`, the
web UI, or by hand in `config.toml`. An empty value, such as
`--client-id=""`, clears one.

In the web UI, the server dialog of a URL server has a folded **Sign-in**
section: **Automatic** (OAuth) keeps `client_id`, `scopes` and
`authorization_server` under **Advanced**, with the client secret; **API
key** takes the header and the key. When a sign-in needs one of these
first, the row's **Sign in** opens the dialog at that field and says why.

### `client_id`

A client you registered with the server's sign-in service yourself:

```sh
coatcheck server edit --server example --client-id my-client
```

```toml
client_id = "my-client"
```

On a terminal, `--client-id` then asks for the client secret. Press Enter
for a public client, one with no secret.

### `scopes`

Scopes to ask for instead of the ones the server names. Repeat `--scope`
for more; it replaces the server's scopes:

```sh
coatcheck server edit --server example --scope files.read --scope files.write
```

```toml
scopes = ["files.read", "files.write"]
```

CoatCheck asks for your `scopes` as you set them, even
`scopes = ["offline_access"]` alone. Without `scopes`, it asks for the
scopes in the server's challenge, else the ones its metadata lists, else
none.

When the server refuses a call with 403 `insufficient_scope`, CoatCheck
keeps the server's challenge from your agent, which would otherwise sign
in to the server around CoatCheck. Status shows the server signed in with
`needs more access: sign in again for scope …`. The sign-in still works for
the calls it allows. Run `coatcheck sign-in --server NAME`: it asks for
your `scopes`, or else the scopes the current sign-in asked for, plus the
ones the server asked for. CoatCheck remembers them until that sign-in
succeeds, or until it restarts.

### `authorization_server`

The sign-in service to use for a server that publishes no sign-in
metadata (RFC 9728 protected resource metadata):

```sh
coatcheck server edit --server example --authorization-server https://auth.example.com
```

```toml
authorization_server = "https://auth.example.com"
```

It's used only when the server publishes no metadata: the metadata URL its
challenge names answers 404 Not Found, or, when it names none, the root
well-known metadata URL does, whatever the path-aware one answered first.
Any other failure to read that URL stops the sign-in with why. When a
sign-in finds that the server publishes its own, status notes
`authorization_server is not used: the server publishes its own sign-in metadata`.

### `api_key`

The header that carries an API key, instead of an OAuth sign-in.
`Authorization` sends `Bearer <key>`; any other header sends the key as
it is:

```sh
coatcheck server edit --server example --api-key-header X-API-Key --api-key
```

```toml
api_key = "X-API-Key"
```

`--api-key` alone uses the header the server has, or `Authorization`.
`api_key` can't be combined with `client_id`, `scopes` or
`authorization_server`; the error names both fields. It can't name a
header HTTP sets itself, such as `Host` or `Content-Length`, one it
drops at the next hop, such as `Connection` or `Proxy-Authorization`, or
one the MCP transport sets, `Mcp-Session-Id` or `MCP-Protocol-Version`.

## Secrets

The client secret and the API key are secrets. They never go in
`config.toml`, a flag value or a command's output.

| Where | How you enter one |
|---|---|
| CLI | `--client-secret` or `--api-key` take no value. On a terminal they prompt without echo; otherwise they read stdin |
| Admin MCP | The write-only `set_server` fields `client_secret` and `api_key_value` |
| Web UI | A password field. Once saved, it shows only that a secret is set, with **Clear** |

Pipe a secret from a password manager:

```sh
op read op://Private/Example/api-key | coatcheck server edit --server example --api-key
```

A flag value such as `--api-key KEY` is refused, without the value in the
error, and nothing is saved.

- **Where it lives**: the file `secrets/<server id>` in the state folder,
  encrypted with the same Keychain key as sign-ins. See
  [Config, state and settings](config.md).
- **What you see**: status says only whether each one is set:
  `clientSecretSet` and `apiKeySet` in `status --json`.
- **How it's used**: each sign-in and each token refresh reads the client
  secret as it is now, so a cleared or changed secret is never sent again.
  A sign-in whose secret is cleared or changed while the browser is open
  ends without sending it; sign in again.
  It goes only to the sign-in service it was first sent to. A client
  secret the sign-in service issues when CoatCheck registers belongs to
  that sign-in instead: it's saved, encrypted, with the sign-in, and goes
  when you sign out. A sign-in saved by an earlier build loses its stored
  client secret on its first refresh, and needs one new sign-in.
- **When it's deleted**: when you clear it or remove the server. Signing
  out keeps it: it belongs to the app, not the account. A change that the
  secret no longer fits deletes it too:
  - a URL on another origin;
  - a folder or command instead of a URL;
  - another `client_id`, or none (the client secret);
  - `api_key` added (the client secret) or removed (the API key).
- **How to clear it**:
  - The client secret: pipe in nothing, as in
    `printf '' | coatcheck server edit --server NAME --client-secret`, or
    press Enter at its prompt. The admin MCP's `client_secret: ""` does the
    same.
  - The API key: `coatcheck server edit --server NAME --api-key-header=""`
    clears `api_key` and the key with it. The admin MCP's `api_key: ""`
    does the same, and `api_key_value: ""` clears only the key.
- **Duplicates**: `server duplicate` copies the client secret, which
  belongs to the app, but not the API key, which belongs to an account.

## Refresh tokens

CoatCheck adds `offline_access` to the scopes when the sign-in service
lists it, or is an OpenID provider, so the sign-in gets a refresh token.
An OpenID provider also gets `prompt=consent`, which OpenID Connect needs
before it issues one. CoatCheck adds it only to a request that already
asks for something: with no scope found, the request names none. When the
server's challenge or metadata names `offline_access`, alone or not, or
your own `scopes` do, CoatCheck asks for it as given.

A sign-in without a refresh token shows
`the sign-in lasts until its access token expires` under the status table.
Sign in again once it ends. When the request named no scope, setting
`scopes` lets CoatCheck add `offline_access` beside them, but only if the
sign-in service lists it or is an OpenID provider.

## Status words

`coatcheck status` shows each URL server's state, with the method in
brackets once known, such as `signed in (registered)`. A sign-in's method
is the one it used, saved with it. After `client_id` changes or is cleared,
a pre-registered sign-in shows the method the next sign-in uses instead:
`pre-registered` with the new `client_id`, and none until the next sign-in
without one. A state that needs a change prints the command under the
table.

| State | What it means | Next step |
|---|---|---|
| `signed in` | CoatCheck holds a working sign-in | Nothing |
| `needs more access: …` | Signed in, but the server refused a call for a scope it lacks | `coatcheck sign-in --server NAME` |
| `not signed in` | No sign-in yet | `coatcheck sign-in --server NAME` |
| `needs client ID` | The sign-in service registers no clients | Register a client with it, then `coatcheck server edit --server NAME --client-id ID` |
| `needs sign-in metadata` | The server publishes no sign-in metadata | `coatcheck server edit --server NAME --authorization-server URL` |
| `needs an API key` | The server has `api_key` but no key | `coatcheck server edit --server NAME --api-key` |
| `key set` | The server sends its API key | Nothing |
| `sign-in failed: …` | The sign-in service refused, or the sign-in ended | Sign in again, or the change status prints; see [Troubleshooting](troubleshooting.md) |
| `credential store unavailable` | The Keychain key that unlocks the server's sign-in, client secret or API key can't be read, for example while the Keychain is locked | Unlock the Keychain; status reads it again, no restart needed |

A server that answers without a token but publishes sign-in metadata
(RFC 9728 protected resource metadata) is `ready`, with `sign-in offered`
and its command under the table: its calls may still need one. In the
web UI its row keeps the green dot, with Sign in beside it. This is the
answer of the server's URL, so every server on that URL shows the same.
Once the URL answers a call without a token 401 Unauthorized, through any
of its servers, they're all `not signed in`, until the URL is checked
again: at a restart, or when a server is added on it, copied, or moved
to it. A sign-in to it that failed or that the sign-in service
ended shows as on any server, never as `ready`: `needs client ID`, or
`sign-in failed: …`, with its next step.

`credential store unavailable` comes before every other state: an API-key
server whose key is set shows it, not `needs an API key`, and status shows
no client secret or API key as set until the store can be read.

`needs client ID` and `needs sign-in metadata` last across a restart,
until the server signs in or out, or its name, URL or sign-in fields
change. A sign-in that fails after such a change, having started before
it, leaves no state behind: what it needed was the server's as it was.

## Examples

### A server that needs your own OAuth client: Google Workspace

Google's Workspace MCP servers, such as Gmail at
`https://gmailmcp.googleapis.com/mcp/v1`, sign in at Google, which
registers no clients. Without a client ID, `coatcheck sign-in` stops
with `NAME: server needs a client ID; next: coatcheck server edit --server NAME --client-id ID`,
and status shows `needs client ID`.

1. Create an OAuth client by following Google's guide,
   [Configure the Google Workspace MCP servers](https://developers.google.com/workspace/guides/configure-mcp-servers).
   For your own account, its
   [quick setup for personal use](https://developers.google.com/workspace/guides/configure-mcp-servers#quick-setup)
   ("Personal mode") does it on one page. Either way:
   - choose **Web application** as the application type;
   - add the authorized redirect URI `http://127.0.0.1:7777/oauth/callback`
     (with your port if you changed the listen address);
   - select **Use this client for an AI-powered agent**. Google rejects
     requests from clients without it.
2. Add the server with the client ID, and paste the client secret at the
   prompt:

   ```sh
   coatcheck server add --name gmail --url https://gmailmcp.googleapis.com/mcp/v1 \
     --client-id 123456789012-abc.apps.googleusercontent.com
   ```

3. Sign in:

   ```sh
   coatcheck sign-in --server gmail
   ```

Each Workspace product is its own server. Add each with the same client ID
and secret.

### A server with no sign-in metadata

A server that asks for a token but publishes no protected resource metadata
stops `coatcheck sign-in` with
`NAME: publishes no sign-in metadata; next: coatcheck server edit --server NAME --authorization-server URL`,
and status shows `needs sign-in metadata`. Find its sign-in service in the
server's docs, then:

```sh
coatcheck server edit --server example --authorization-server https://auth.example.com
coatcheck sign-in --server example
```

The sign-in service must publish its own metadata (RFC 8414 or OpenID
Connect). CoatCheck never guesses endpoints.

### An API-key server

```sh
coatcheck server add --name example --url https://mcp.example.com/mcp --api-key
```

CoatCheck asks for the key and sends it as `Authorization: Bearer <key>`.
For another header, add `--api-key-header X-API-Key`. The server needs no
sign-in: status shows `key set`. Until a key is set, requests to
its endpoint get 503 with the command that sets one.
