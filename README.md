<p align="center"><img src="web/public/favicon.svg" width="96" height="96" alt=""></p>

# CoatCheck

Sign in to your MCP servers once on your Mac, then use them from every agent
harness through a local URL.

<p align="center"><img src="docs/images/coatcheck-ui.webp" width="800" alt="The CoatCheck web UI listing MCP servers with their status, type and profiles"></p>

```mermaid
flowchart LR
  subgraph harnesses [Your harnesses]
    direction TB
    cc[Claude Code]
    cx[Codex]
    cu[Cursor]
  end
  cc & cx & cu --> coat(("CoatCheck"))
  subgraph servers [Your MCP servers]
    direction TB
    remote[Remote servers, signed in once]
    stdio[Local stdio commands]
    skills[Skills folders]
  end
  coat --> remote & stdio & skills
```

CoatCheck keeps your sign-ins, encrypted with a key in your Keychain, and
refreshes them. Each harness gets a plain local URL with no credentials.

## Install

```sh
brew install campfireshuffle/tap/coatcheck
brew services start coatcheck
```

To upgrade, run `brew upgrade coatcheck`, then `brew services restart coatcheck`.

To upgrade, run `brew upgrade coatcheck`, then `brew services restart
coatcheck`. The CLI refuses a daemon of another version, naming both
versions. If you run `coatcheck serve` in a terminal instead, stop and rerun
it.

## Quick start

1. **Open the UI** and add a server with **+ Server**:

   ```sh
   coatcheck ui
   ```

   Press **Sign in** on its row. Your browser opens the server's sign-in page.

2. **Copy its endpoint** with the copy button on its row, such as
   `http://127.0.0.1:7777/v1/mcp/linear-a58755c853a3`.

3. **Add it to your harness** as a Streamable HTTP server:

   ```sh
   claude mcp add --transport http linear http://127.0.0.1:7777/v1/mcp/linear-a58755c853a3
   ```

   For Cursor and other harnesses with an `mcpServers` file, run
   `coatcheck export --path ~/.cursor/mcp.json`.

Prefer the terminal? Every step has a command:
`coatcheck server add --name linear --url https://mcp.linear.app/mcp`, then
`coatcheck sign-in --server linear` and `coatcheck status`. See the
[CLI and admin MCP reference](docs/reference.md).

## Learn more

- [Connect a harness](docs/harnesses.md)
- [CLI and admin MCP reference](docs/reference.md)
- [Stdio servers](docs/stdio-servers.md)
- [Profiles, second accounts and skills folders](docs/profiles-and-skills.md)
- [Config, state and settings](docs/config.md)
- [Troubleshooting and FAQ](docs/troubleshooting.md)
- [Architecture and security](docs/ARCHITECTURE.md)
- [Contributing](CONTRIBUTING.md)
