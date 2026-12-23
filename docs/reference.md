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
| `coatcheck server duplicate --server NAME [--name NEW]` | `duplicate_server` | Copies a server into the same profiles, signed out, for a second account |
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

## Sign-in

| CLI | Admin MCP tool | Does |
|---|---|---|
| `coatcheck sign-in --server NAME` | `sign_in` | Signs in through your browser |
| `coatcheck sign-out --server NAME` | `sign_out` | Forgets the sign-in |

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
tool result carries a stored token.

The tools' input schemas and error shapes are in
[the architecture doc](ARCHITECTURE.md#the-admin-mcp).
