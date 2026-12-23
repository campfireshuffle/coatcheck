<p align="center"><img src="web/public/favicon.svg" width="96" height="96" alt=""></p>

# CoatCheck

Sign in to your MCP servers once on your Mac, then use them from every agent
harness through a local URL.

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

## Quick start

1. **Add a server and sign in.** Run `coatcheck ui` and press **+ Server**, or:

   ```sh
   coatcheck server add --name linear --url https://mcp.linear.app/mcp
   coatcheck sign-in --server linear
   ```

2. **Copy its endpoint** from `coatcheck status`:

   ```
   linear  http  -  signed in  http://127.0.0.1:7777/v1/mcp/linear-a58755c853a3
   ```

3. **Add it to your harness** as a Streamable HTTP server:

   ```sh
   claude mcp add --transport http linear http://127.0.0.1:7777/v1/mcp/linear-a58755c853a3
   ```

   For Cursor and other harnesses with an `mcpServers` file, run
   `coatcheck export --path ~/.cursor/mcp.json`.

## Everyday use

| To… | Run |
|---|---|
| See every server and its state | `coatcheck status` |
| Manage servers in a browser | `coatcheck ui` |
| Run a local stdio server | `coatcheck server add --name github --command "npx -y @modelcontextprotocol/server-github"` |
| Serve a folder of skills | `coatcheck server add --name skills --dir ~/skills` |
| Group servers into a profile | `coatcheck server link --server linear --profile work` |
| Use a second account | `coatcheck server duplicate --server linear` |
| See every command | `coatcheck --help` |

## Learn more

- [Connect a harness](docs/harnesses.md)
- [Stdio servers](docs/stdio-servers.md)
- [Profiles, second accounts and skills folders](docs/profiles-and-skills.md)
- [Config, state and settings](docs/config.md)
- [Troubleshooting and FAQ](docs/troubleshooting.md)
- [Architecture and security](docs/ARCHITECTURE.md)
- [Contributing](CONTRIBUTING.md)
