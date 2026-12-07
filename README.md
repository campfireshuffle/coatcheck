# Coatcheck

Sign in to your MCP servers once. Coatcheck keeps the tokens in the macOS
Keychain and serves each server account at its own local URL, so every
agent harness on your Mac can use it without signing in again.

```
http://127.0.0.1:7777/linear/work/mcp     → Linear, work account
http://127.0.0.1:7777/linear/personal/mcp → Linear, personal account
```

Servers are passed through unchanged: no merging, no renamed tools. Coatcheck
only adds the `Authorization` header and refreshes tokens.

## Use

```sh
brew services start coatcheck
coatcheck add linear https://mcp.linear.app/mcp -a work
coatcheck login linear/work
coatcheck status
coatcheck ui
```

Then add the endpoint from `coatcheck status` to your harness as a
Streamable HTTP MCP server.

## Config

```toml
[servers.linear]
url = "https://mcp.linear.app/mcp"
accounts = ["work", "personal"]
```

Each server has one upstream URL. Accounts default to `["default"]` when omitted.
Adding an account keeps existing accounts. Changing the shared URL keeps sign-ins
only when its origin stays the same. `remove linear/work` removes one account;
`remove linear` removes the server and all its sign-ins. Login and logout accept
`linear` alone when it has one account. Old profiles-shaped configs are refused.

## Develop

```sh
make build        # web UI + binary in bin/
make dev          # UI dev server; run "bin/coatcheck serve" alongside
make test
```

Requires Go and pnpm. Releases use GoReleaser.
