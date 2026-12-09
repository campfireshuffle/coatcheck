<p align="center"><img src="web/public/favicon.svg" width="96" height="96" alt=""></p>

# CoatCheck

Sign in to your MCP servers once on your Mac, then use them from any agent
harness through a local URL.

## Install

```sh
brew install campfireshuffle/tap/coatcheck
brew services start coatcheck
```

Homebrew is the supported install. The release binaries are not notarised.

## Add a server

Run `coatcheck ui` and press Add server. Or use the CLI:

```sh
coatcheck add linear https://mcp.linear.app/mcp
coatcheck login linear
coatcheck status
```

`login` opens your browser. CoatCheck keeps the tokens encrypted, with the key
in the Keychain, and refreshes them. `status` prints each server's profile,
sign-in state and endpoint. Before `login`, it looks like this:

```
linear           (no profile)     not signed in  http://127.0.0.1:7777/v1/mcp/default-000000000000/linear-a58755c853a3
```

## Use it in a harness

Add the endpoint as a Streamable HTTP server, without any credentials.

```sh
claude mcp add --transport http linear http://127.0.0.1:7777/v1/mcp/default-000000000000/linear-a58755c853a3
pi mcp add linear --url http://127.0.0.1:7777/v1/mcp/default-000000000000/linear-a58755c853a3
codex mcp add linear --url http://127.0.0.1:7777/v1/mcp/default-000000000000/linear-a58755c853a3
```

For harnesses that read an `mcpServers` JSON file, export them all at once:

```sh
coatcheck export                                   # print the JSON
coatcheck export --file ~/.cursor/mcp.json -p work # merge into a file
```

`--file` adds and updates CoatCheck's servers, removes ones you deleted or
left out with `-p`, and keeps everything else. `--dry-run` shows the change;
`--overwrite` makes the file only CoatCheck's servers.

## Profiles

A profile groups servers. Each server is in one profile and has one sign-in.
To use two accounts on the same MCP server, add it twice under two names: in
the UI, Duplicate it and sign in to the copy.

```sh
coatcheck profile add work
coatcheck add linear-work https://mcp.linear.app/mcp -p work
coatcheck login linear-work
```

A server added without `-p` has no profile. Move a server by dragging its row
to another group, with Move to in its menu, or with `coatcheck add <server> <url> -p <profile>`.
It keeps its sign-in. Deleting a profile keeps its servers: they move to no
profile and stay signed in. Renaming or moving keeps pasted endpoints working.

## Skills folders

A server can serve a folder of [Agent Skills](https://agentskills.io/specification)
instead of a URL. In the UI, choose Skills in Add server. Each subfolder with a
valid `SKILL.md` is served over the MCP Skills extension. Folder servers need
no sign-in. Folder edits appear after a restart or an explicit reload
(`POST /v1/reload`). Other configuration changes keep the current snapshot.
A missing folder or one with no valid skills shows as unavailable; other
servers keep working. You can edit or remove the unavailable server.

## Admin MCP

`http://127.0.0.1:7777/v1/admin/mcp` lets an agent manage CoatCheck. It has
seven tools: `status`, `set_server`, `remove_server`, `sign_in`, `sign_out`,
`set_profile` and `remove_profile`. Turn it off with `admin = false` in
`~/.config/coatcheck/config.toml`.

## Config and state

`~/.config/coatcheck/config.toml` holds only what you declare, so it can live
in a dotfiles repo. Only a change you make rewrites it. Sign-ins live apart, in
`~/.local/state/coatcheck`, which never syncs. Both follow the XDG variables;
`COATCHECK_CONFIG` and `COATCHECK_STATE` override them.

## Security

CoatCheck listens on loopback only. It does not yet authenticate local
clients, so any process on your Mac can use your signed-in servers. That is
tracked in [issue #2](https://github.com/campfireshuffle/coatcheck/issues/2).

## Credits

The UI is set in [Allo](https://allo.joshpuckett.me) by Josh Puckett (SIL Open Font License 1.1).
The emoji picker is [Frimousse](https://frimousse.liveblocks.io) (MIT) with [Emojibase](https://emojibase.dev) data (MIT).
