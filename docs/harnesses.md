# Connect a harness

Each server in CoatCheck has an endpoint, a local URL that `coatcheck status`
and `coatcheck server add` print:

```
http://127.0.0.1:7777/v1/mcp/linear-a58755c853a3
```

Add it to your harness as a Streamable HTTP server, with no credentials.
CoatCheck adds the sign-in on the way through.

## Claude Code and Codex

```sh
claude mcp add --transport http linear http://127.0.0.1:7777/v1/mcp/linear-a58755c853a3
codex mcp add linear --url http://127.0.0.1:7777/v1/mcp/linear-a58755c853a3
```

## Harnesses with an `mcpServers` JSON file

For Cursor and other harnesses that read an `mcpServers` JSON file, export
your servers:

```sh
coatcheck export                                           # print the JSON
coatcheck export --path ~/.cursor/mcp.json --profile work  # merge into a file
coatcheck export --path ~/.cursor/mcp.json --dry-run       # show the changes only
```

How `--path` treats the file:

- It adds, updates and removes CoatCheck's own entries and keeps the rest of
  the file, though it re-indents it.
- The file must be plain JSON. One with comments, as some `mcp.json` files
  have, is refused and left unchanged.
- With `--profile`, CoatCheck's entries for servers in other profiles go, so
  give each profile its own file.
- A key in the file that isn't CoatCheck's but has a CoatCheck server's name
  is an error, and nothing is written.
- In its entries it sets only `type` and `url`, so other settings you add stay.
- It prints each change, such as `added linear` or `renamed one → uno`.
  `--dry-run` shows the changes without writing, and fails as the write would
  if the folder is missing or read-only.

Stdio and folder servers export as `type: http` like the rest: harnesses
reach every server through its endpoint.

## Renamed servers

Renaming a server changes the name in its endpoint, but the old URL keeps
working: only the id at the end routes. Run `export` again to tidy the names.

## Manage CoatCheck from an agent

`http://127.0.0.1:7777/v1/admin/mcp` is the admin MCP. The CLI and the UI
call its tools, and an agent can too: `status`, `set_server`,
`duplicate_server`, `remove_server`, `link`, `sign_in`, `sign_out`,
`set_profile`, `remove_profile`, `set_settings` and `export`.
