# Coatcheck

Sign in to your MCP servers once. Coatcheck keeps the tokens in the macOS
Keychain and serves each server, per profile, at its own local URL, so every
agent harness on your Mac can use it without signing in again.

```
http://127.0.0.1:7777/work/linear/mcp     → Linear, work account
http://127.0.0.1:7777/personal/slack/mcp  → Slack, personal account
```

Servers are passed through unchanged: no merging, no renamed tools. Coatcheck
only adds the `Authorization` header and refreshes tokens.

## Use

```sh
brew services start coatcheck
coatcheck add -t work/linear --url https://mcp.linear.app/mcp
coatcheck login -t work/linear
coatcheck status
coatcheck ui
```

Then add the endpoint from `coatcheck status` to your harness as a
Streamable HTTP MCP server.

## Develop

```sh
make build        # web UI + binary in bin/
make dev          # UI dev server; run "bin/coatcheck serve" alongside
make test
```

Requires Go and pnpm. Releases use GoReleaser.
