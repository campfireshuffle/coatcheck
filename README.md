<p align="center"><img src="web/public/favicon.svg" width="96" height="96" alt=""></p>

# CoatCheck

Sign in to your MCP servers once on your Mac, then use them from every agent
harness through a local URL.

```
Claude Code ─┐                     ┌─► Linear    (signed in once)
Codex ───────┼─► CoatCheck on ─────┼─► Sentry
Cursor ──────┘   127.0.0.1:7777    └─► a local stdio server, a skills folder…
```

- **One sign-in per server.** CoatCheck keeps the tokens, encrypted with a
  key in your Keychain, and refreshes them. Harnesses get a plain URL with no
  credentials.
- **Any kind of server.** Remote MCP servers, local commands that speak stdio,
  and folders of Agent Skills all get the same kind of URL.
- **Profiles.** Group servers as work, personal and so on, and give each
  harness the set it needs.

## Install

```sh
brew install campfireshuffle/tap/coatcheck
brew services start coatcheck
```

This runs CoatCheck in the background on `127.0.0.1:7777`, and starts it
again when you log in. Homebrew is the supported install; the release
binaries are not notarised.

To upgrade, run `brew upgrade coatcheck`, then `brew services restart
coatcheck`. The CLI refuses a daemon of another version, naming both
versions. If you run `coatcheck serve` in a terminal instead, stop and rerun
it.

## Quick start

**1. Add a server and sign in.** Open the UI with `coatcheck ui` and press
**+ Server**, or use the CLI:

```sh
coatcheck server add --name linear --url https://mcp.linear.app/mcp
coatcheck sign-in --server linear   # opens your browser
```

**2. Check it.**

```sh
coatcheck status
```

```
linear  http  -  signed in  http://127.0.0.1:7777/v1/mcp/linear-a58755c853a3
```

The last column is the server's endpoint. A server that needs no sign-in
shows `ready`. One that can't be used says why.

**3. Add the endpoint to your harness**, as a Streamable HTTP server with no
credentials:

```sh
claude mcp add --transport http linear http://127.0.0.1:7777/v1/mcp/linear-a58755c853a3
codex mcp add linear --url http://127.0.0.1:7777/v1/mcp/linear-a58755c853a3
```

For a harness that reads an `mcpServers` JSON file, such as Cursor, write
them all at once:

```sh
coatcheck export --path ~/.cursor/mcp.json
```

## Everyday use

| To… | Run |
|---|---|
| See every server and its state | `coatcheck status` |
| Manage servers in a browser | `coatcheck ui` |
| Run a local stdio server | `coatcheck server add --name github --command "npx -y @modelcontextprotocol/server-github"` |
| Serve a folder of skills | `coatcheck server add --name skills --dir ~/skills` |
| Put a server in a profile | `coatcheck profile add --name work` then `coatcheck server link --server linear --profile work` |
| Use a second account | `coatcheck server duplicate --server linear`, then sign in to the copy |
| Sign out | `coatcheck sign-out --server linear` |
| See every command | `coatcheck --help` |

## Guides

- [Connect a harness](docs/harnesses.md): endpoints, `export` and its rules,
  and managing CoatCheck from an agent.
- [Stdio servers](docs/stdio-servers.md): commands, environment and secrets,
  and when processes start and stop.
- [Profiles, second accounts and skills folders](docs/profiles-and-skills.md)
- [Config, state and settings](docs/config.md): where things live, editing
  the config by hand, the listen address and logs.
- [Security](docs/security.md): who can reach CoatCheck, and using it from
  other devices.

## Security in one paragraph

CoatCheck doesn't authenticate clients: anything that can reach its address
can use your signed-in servers. By default it listens only on `127.0.0.1`, so
that means processes on your Mac. Read [Security](docs/security.md) before
opening it to other devices.

## Troubleshooting

- **`status` shows a problem first, on stderr**, such as a config that doesn't
  load. Fix that first.
- **Logs** are in `$(brew --prefix)/var/log/coatcheck.log`.
- **A stdio server shows `keeps exiting`**: check its last stderr line in
  `status`, and see [Stdio servers](docs/stdio-servers.md#when-a-command-fails).
- **Port 7777 is taken**: see [the listen address](docs/config.md#the-listen-address).

## Contributing

Build, test and release steps are in [CONTRIBUTING.md](CONTRIBUTING.md). How
CoatCheck works inside is in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Credits

The UI is set in [Allo](https://allo.joshpuckett.me) by Josh Puckett (SIL Open Font License 1.1).
The emoji picker is [Frimousse](https://frimousse.liveblocks.io) (MIT) with [Emojibase](https://emojibase.dev) data (MIT).
