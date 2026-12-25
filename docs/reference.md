# CLI and admin MCP reference

Most people manage CoatCheck in the web UI (`coatcheck ui`). Everything the
UI does is also a CLI command and an admin MCP tool, for scripts and agents.

```mermaid
flowchart LR
  ui[Web UI] --> admin
  cli[coatcheck CLI] --> admin
  agent[Your agent] --> admin
  admin[["Admin MCP<br/>127.0.0.1:7777/v1/admin/mcp"]] --> coat[("Config and<br/>sign-ins")]
```

The CLI calls the running daemon's admin MCP, so every command but `serve`
and `ui` needs CoatCheck running. Run `coatcheck <command> --help` for a
command's flags. Servers and profiles can be named by name or id.

## Servers

| CLI | Admin MCP tool | Does |
|---|---|---|
| `coatcheck status [--json]` | `status` | Lists servers with their transport, profiles, state and endpoint, plus problems such as a config that doesn't load |
| `coatcheck server add --name NAME (--url URL \| --dir DIR \| --command CMD)` | `set_server` | Adds a server |
| `coatcheck server edit --server NAME [flags]` | `set_server` with `server` | Changes a server; flags left out stay as they are |
| `coatcheck server duplicate --server NAME [--name NEW]` | `duplicate_server` | Copies a server into the same profiles, signed out, for a second account. The copy keeps the sign-in fields and the client secret, but not the API key |
| `coatcheck server remove --server NAME` | `remove_server` | Removes a server and its sign-in |

Flags for `server add` and `server edit`:

| Flag | Meaning |
|---|---|
| `--name` | Lowercase letters, digits and dashes |
| `--url` | Upstream MCP server URL: https, or http on loopback |
| `--dir` | A folder of skills to serve: absolute or under `~/`. Setting it reads the folder again |
| `--command` | A stdio MCP server's command, such as `"npx -y pkg"`. Runs without a shell |
| `--env NAME=VALUE` | A variable for the command. Repeat for more; replaces the server's env. `--env=""` clears it |
| `--cwd` | The folder the command runs in. Default: `~`. `--cwd=""` goes back to it |
| `--icon` | `auto`, or a short label such as one emoji |
| `--profile` | Profiles to put the server in, in place of the ones it has. Repeat for more |

Sign-in flags, for URL servers whose sign-in needs more than discovery. An
empty value, such as `--client-id=""`, clears a field. See
[Sign-in methods](sign-in.md) for when each one helps, with examples:

| Flag | `set_server` field | Meaning |
|---|---|---|
| `--client-id ID` | `client_id` | A pre-registered OAuth client. On a terminal it then asks for the client secret; press Enter for a public client |
| `--scope SCOPE` | `scopes` | A scope to ask for instead of the ones the server names. Repeat for more; replaces the server's scopes |
| `--authorization-server URL` | `authorization_server` | Where to sign in, for a server that publishes no sign-in metadata. Not used when it does; status then notes it |
| `--client-secret` | `client_secret` | Reads the client secret: typed at a prompt that doesn't echo, or piped in. It takes no value |
| `--api-key` | `api_key_value` | Signs in with an API key instead of OAuth, read like the client secret: `op read … \| coatcheck server edit --server NAME --api-key`. It takes no value. The key goes in `--api-key-header`, or the header the server has, or `Authorization` |
| `--api-key-header HEADER` | `api_key` | The header that carries the API key. `Authorization` sends `Bearer <key>`; another header sends the key as it is. `--api-key-header=""` clears it and its key |

A secret is never a flag value: `--client-secret=S`, `--api-key S` and the
like are refused, without the value in the error, and nothing is saved.
`client_secret` and `api_key_value` are write-only: they're stored
encrypted in the state folder, never in `config.toml`, and no command or
tool returns them. Status says only whether each is set.

Status shows each URL server's sign-in state: `signed in`, `not signed in`,
`needs client ID`, `needs sign-in metadata`, `needs an API key` or `key set`,
and, once known, the method: pre-registered, client ID document,
registered, or API key. A state that needs a change prints the command for
it under the table, such as
`NAME: needs client ID; next: coatcheck server edit --server NAME --client-id ID`.
The command names the server as it is now: renaming a server ends a failed
sign-in's state, and the next sign-in says what it needs.
A server that answers without a sign-in but publishes sign-in metadata is
`ready`, with `sign-in offered` under the table, until its URL answers a
call without a token 401 Unauthorized; then every server on that URL is
`not signed in`, until a restart or a server is added on, copied to or
moved to the URL, which checks it again. A sign-in to it that
failed or ended shows as on any server, with its next step.
`status --json` has the same in `label`, `notes`, `signInState`,
`signInMethod`, `signInNeeds`, `signInStarts`, `signInOffered`, `next`, `note`, `clientSecretSet` and `apiKeySet`.

## Sign-in

| CLI | Admin MCP tool | Does |
|---|---|---|
| `coatcheck sign-in --server NAME` | `sign_in` | Signs in through your browser. An API-key server needs none |
| `coatcheck sign-out --server NAME` | `sign_out` | Forgets the sign-in. The client secret and API key stay |

How CoatCheck picks a sign-in method, and what each state needs, is in
[Sign-in methods](sign-in.md).

## Profiles

| CLI | Admin MCP tool | Does |
|---|---|---|
| `coatcheck profile add --name NAME [--icon ICON]` | `set_profile` | Adds a profile |
| `coatcheck profile edit --profile NAME [--name NEW] [--icon ICON]` | `set_profile` with `profile` | Renames a profile or changes its icon |
| `coatcheck profile remove --profile NAME` | `remove_profile` | Removes a profile; its servers stay |
| `coatcheck server link --server NAME --profile PROFILE` | `link` | Puts a server in a profile |
| `coatcheck server unlink --server NAME --profile PROFILE` | `link` with `unlink` | Takes a server out of a profile |

## Export

| CLI | Admin MCP tool | Does |
|---|---|---|
| `coatcheck export [--profile P]` | `export` | Prints `mcpServers` JSON for all servers, or those in the profiles named |
| `coatcheck export --path FILE [--profile P] [--dry-run]` | (the CLI writes the file itself) | Merges the entries into a harness's file; see [Connect a harness](harnesses.md) |

## Settings and the daemon

| CLI | Admin MCP tool | Does |
|---|---|---|
| `coatcheck settings` | `status` | Prints the listen address in use, and a saved one waiting for a restart |
| `coatcheck settings --listen ADDR` | `set_settings` | Saves a listen address, such as `127.0.0.1:7778` or `0.0.0.0:7777`, to apply after a restart. `--listen=""` goes back to `127.0.0.1:7777` |
| `coatcheck serve` | | Runs the daemon in the foreground. The Homebrew service runs this for you |
| `coatcheck ui` | | Opens the web UI in your browser |
| `coatcheck --version` | | Prints the version |

## Using the admin MCP from an agent

Add `http://127.0.0.1:7777/v1/admin/mcp` to your harness like any MCP server:

```sh
claude mcp add --transport http coatcheck http://127.0.0.1:7777/v1/admin/mcp
```

The agent can then add servers, link them to profiles and read `status`.
`sign_in` opens a browser on your Mac, so someone at the Mac finishes it. No
tool result carries a stored token, client secret or API key.

The tools' input schemas and error shapes are in
[the architecture doc](ARCHITECTURE.md#the-admin-mcp).
