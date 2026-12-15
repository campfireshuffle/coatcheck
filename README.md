<p align="center"><img src="web/public/favicon.svg" width="96" height="96" alt=""></p>

# CoatCheck

Sign in to your MCP servers once on your Mac, then use them from any agent
harness through a local URL.

## Install and start

```sh
brew install campfireshuffle/tap/coatcheck
brew services start coatcheck
```

The service runs `coatcheck serve`, the daemon, on `127.0.0.1:7777`. Its log
is `$(brew --prefix)/var/log/coatcheck.log`; `coatcheck serve` in a terminal
logs to the terminal.
After `brew upgrade coatcheck`, run `brew services restart coatcheck`, or stop
and rerun `coatcheck serve` if it runs in a terminal: the CLI refuses a daemon
of another version, naming both versions.
Homebrew is the supported install. The release binaries are not notarised.

## Add a server and sign in

Run `coatcheck ui` and press **+ Server**, or use the CLI:

```sh
coatcheck server add --name linear --url https://mcp.linear.app/mcp
coatcheck sign-in --server linear
coatcheck status
```

`server add` prints the server's endpoint. `sign-in` opens your browser.
CoatCheck keeps the tokens encrypted, with the key in the Keychain, and
refreshes them. A sign-in ends only when the server's sign-in service refuses
a refresh; `status` then shows why, such as `sign-in failed: sign-in expired`.

`status` prints one line per server: name, transport, profiles, state,
endpoint and, if you set one, its icon. Before `sign-in`:

```
linear  http  -  not signed in  http://127.0.0.1:7777/v1/mcp/linear-a58755c853a3
```

After it, the state is `signed in`. A server that needs no sign-in shows
`ready`: a folder, a stdio server, or an HTTP server that asks for none. One
that can't be used shows why.

Problems, such as a config that doesn't load, come first, on stderr.

## Use it in a harness

Add the endpoint as a Streamable HTTP server, with no credentials:

```sh
claude mcp add --transport http linear http://127.0.0.1:7777/v1/mcp/linear-a58755c853a3
codex mcp add linear --url http://127.0.0.1:7777/v1/mcp/linear-a58755c853a3
```

For a harness that reads an `mcpServers` JSON file, export them all:

```sh
coatcheck export                                    # print the JSON
coatcheck export --path ~/.cursor/mcp.json --profile work  # merge into a file
```

`--path` adds, updates and removes CoatCheck's own entries and keeps the rest
of the file, though it re-indents it. The file must be plain JSON: one with
comments, as some `mcp.json` files have, is refused and left unchanged. With
`--profile`, CoatCheck's entries for servers in other profiles go, so give
each profile its own file. A key in
the file that isn't CoatCheck's but has a CoatCheck server's name is an error,
and nothing is written. In its entries it sets only `type` and `url`, so other
settings you add stay. It prints each change (`added linear`,
`renamed one → uno`). `--dry-run` shows the changes without writing, and fails as the write would
if the folder is missing or read-only.

## Profiles

A profile is a tag. A server can be in any number of profiles, or none. It
keeps one endpoint and one sign-in whatever its profiles. Renaming changes the
name in its endpoint, but the old URL keeps working: only the id at the end
routes.

```sh
coatcheck profile add --name work --icon 💼
coatcheck server add --name sentry --url https://mcp.sentry.dev/mcp --profile work
coatcheck server link --server linear --profile work
coatcheck server unlink --server linear --profile work
```

In the UI, pick a profile in the sidebar to see its servers, and drag a row
onto a profile to add it there. Tick rows to change
several at once from the bar below the list. Deleting a profile keeps its
servers. Deletes and sign-outs can be undone until their toast closes.

To use two accounts on one MCP server, duplicate it and sign in to the copy:
Duplicate in the UI, or `coatcheck server duplicate --server linear`.

## Skills folders

A server can serve a folder of [Agent Skills](https://agentskills.io/specification)
instead of a URL:

```sh
coatcheck server add --name skills --dir ~/skills
```

Each subfolder with a valid `SKILL.md` is served over the MCP Skills
extension. Folder servers, like stdio servers, need no sign-in. CoatCheck reads the folder at
start and when you save the server with its folder again
(`coatcheck server edit --server skills --dir ~/skills`). Skills it leaves out,
such as invalid or symlinked ones, appear in `status` and the UI with the
reason:

```
skills skipped linked: is a link, not a folder
```

## Stdio servers

A server can run a command that speaks MCP over stdio, the way harness
configs do:

```sh
coatcheck server add --name github \
  --command "op run -- npx -y @modelcontextprotocol/server-github" \
  --env GITHUB_PERSONAL_ACCESS_TOKEN=op://Private/GitHub/token --cwd ~/code
```

Harnesses reach it at its endpoint like any other server, and `export` lists
it as `type: http`. Each harness session gets its own process, started by the
session's first request and stopped when the session ends, when that first
request gives up before the process answers, after 8 hours without
requests, when you change the command, env or cwd, or when the daemon stops.
Stopping a process stops everything it started, except a process that
left its process group and whose parent had already exited: macOS hands that
one to launchd, and CoatCheck can't trace it back.

- `--command` is split like a shell line, then run without a shell. An
  unquoted `|`, `;`, `&`, `<` or `>` is an error, and `$VARS` stay as
  written. For either, write `sh -c '…'`.
- The process gets your login shell's environment, read when the daemon
  starts, plus `--env`. That covers `.zprofile`, not `.zshrc`, so set PATH
  in `.zprofile`. Repeat `--env` for more; on `server edit` it replaces
  the server's env, and `--env=""` clears it.
- It runs in your home folder unless `--cwd` says otherwise; `--cwd=""`
  goes back to home.
- Its stderr goes to the daemon log, prefixed with the server's name.

In `coatcheck ui`, choose stdio under Type: Command takes the line, Environment
takes one `NAME = value` row per variable, each name once, and Working folder
is optional.

Adding or changing the command, or starting the daemon, starts it once to
check that it answers. If it doesn't, `status` shows why, with its exit
status and last stderr line, until a process answers. A command that exits
within 10 seconds of starting three times in a row shows as `keeps exiting`
until one stays up for 10 seconds. New sessions then get 503 with
`Retry-After` at once, without starting it, until a wait has passed: 1 second
at first, doubling with each further failure up to 5 minutes.

Values in `env` are stored in the config as written. Keep secrets out of it:
store a reference there and run the server through a wrapper that resolves
it, as `op run --` does above.

## Config and state

| | Path | Holds | Sync it? |
|---|---|---|---|
| Config | `~/.config/coatcheck/config.toml` | Servers, profiles, `listen` | Yes, in your dotfiles, without secrets in `env` |
| State | `~/.local/state/coatcheck/` | Sign-ins, one encrypted file per server; site icons in `icons/` | Never |

The config holds only what you declare. CoatCheck rewrites it only when you
change something, without comments or default values. Edit it by hand or
`git pull` it, and the running daemon applies it at once. Each server and
profile has an `id` that CoatCheck assigns, so add new ones with the CLI or
the UI, not by hand. If the file goes
missing or doesn't load, the daemon keeps the last good config, shows why,
and refuses changes until you fix it. A new `listen` applies at the next
restart. Set it with `coatcheck settings --listen ADDR`, the Settings dialog or
by hand; `--listen=""` goes back to 127.0.0.1:7777. `coatcheck settings` prints the address in use, then a saved one with
`restart to apply`. The command and the dialog need a running daemon, so to
start on another port, such as when 7777 is taken, put
`listen = "127.0.0.1:7778"` in the config first.

Removing a server from the file by hand doesn't delete its sign-in, so
undoing the edit brings it back. Only signing out, removing the server or
moving it to another origin deletes one.

Both paths follow the XDG variables, and `COATCHECK_CONFIG` and
`COATCHECK_STATE` override them. A config outside the default path keeps its
state in a `state` folder beside it. The CLI talks to the daemon running on
its state, so give both the same variables.

## Admin MCP

`http://127.0.0.1:7777/v1/admin/mcp` is how everything manages CoatCheck. The
CLI and the UI call its tools, and an agent can too: `status`, `set_server`,
`duplicate_server`, `remove_server`, `link`, `sign_in`, `sign_out`,
`set_profile`, `remove_profile`, `set_settings` and `export`. Run `coatcheck --help` for the
commands.

## Security

CoatCheck doesn't authenticate clients. Anything that can reach its address
can use your signed-in servers. That is tracked in
[issue #2](https://github.com/campfireshuffle/coatcheck/issues/2).

By default it listens on `127.0.0.1:7777`, so only processes on your Mac can
reach it. There it answers only requests addressed to this machine or a local
network name, which stops DNS rebinding. The admin MCP refuses browser
requests from other sites in every mode, so the UI works only on your Mac, at
`127.0.0.1` or `localhost`.

To use it from other devices, such as over a tailnet, listen on every
network and restart:

```sh
coatcheck settings --listen 0.0.0.0:7777
```

Then any device that can reach your Mac on port 7777 can use your sign-ins,
with no check of who it is. Only do this on a network you trust, and block
the port elsewhere with a firewall or tailnet ACLs. Sign in from a browser on
the Mac itself. Exports and printed endpoints still use `127.0.0.1`; other
devices use your Mac's address instead.

Use `0.0.0.0`, not one address such as `192.168.1.5`. Sign-in sends the
browser back to the listen address over plain http, and sign-in servers
accept that only for a loopback address.

A server's row shows the icon you picked; with `auto`, the default, its
site's icon if it has one; else its type's glyph. To find site icons, the
daemon contacts the site of each HTTPS server whose icon is `auto` itself,
with no third-party service:
it asks the server's host and, if that has none, its parent domain with one
label dropped (`mcp.example.com`, then `example.com`). It keeps a found icon
for a month and a missing one for a day, and never keeps SVG or anything over
256 KB. When a site or its icon can't be reached, it keeps the icon it has and tries again
an hour later, unless the icon's host name doesn't resolve: that counts as
no icon. It serves them at `/v1/icons/<host>`, only for hosts in your config
and only to its own UI: requests from other web pages get 403. Tests never
fetch icons.

## Credits

The UI is set in [Allo](https://allo.joshpuckett.me) by Josh Puckett (SIL Open Font License 1.1).
The emoji picker is [Frimousse](https://frimousse.liveblocks.io) (MIT) with [Emojibase](https://emojibase.dev) data (MIT).
