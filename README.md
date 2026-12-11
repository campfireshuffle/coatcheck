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
coatcheck server add --name linear --url https://mcp.linear.app/mcp
coatcheck sign-in --server linear
coatcheck status
```

`sign-in` prints "Signing in to linear…" and opens your browser.
CoatCheck keeps the tokens encrypted, with the key in the Keychain, and
refreshes them, also when the server rejects one early. Only the server's
sign-in service can end a sign-in; then the server shows as not signed in
until you sign in again. `status`
prints each server's profiles, sign-in state, endpoint and the harnesses that
used it lately, after any reason the config is not applied. Before `sign-in`, it
looks like this:

```
linear  -  not signed in  http://127.0.0.1:7777/v1/mcp/linear-a58755c853a3
```

## Use it in a harness

Add the endpoint as a Streamable HTTP server, without any credentials.

```sh
claude mcp add --transport http linear http://127.0.0.1:7777/v1/mcp/linear-a58755c853a3
pi mcp add linear --url http://127.0.0.1:7777/v1/mcp/linear-a58755c853a3
codex mcp add linear --url http://127.0.0.1:7777/v1/mcp/linear-a58755c853a3
```

For harnesses that read an `mcpServers` JSON file, export them all at once:

```sh
coatcheck export                                   # print the JSON
coatcheck export --file ~/.cursor/mcp.json -p work # merge into a file
```

The daemon gives the entries; the CLI writes the file.

`--file` adds and updates CoatCheck's servers, removes ones you deleted or
left out with `-p`, and keeps everything else. An update sets only `type` and
`url`, so settings you add to an entry stay. A renamed server keeps its
entry and its settings (`renamed one → uno`), and an entry you named yourself
for a CoatCheck endpoint stays under your name. An entry of yours with the same
name as one of CoatCheck's is replaced and reported as
`replaced NAME (not CoatCheck's)`. `--dry-run` shows the change first;
`--overwrite` makes the file only CoatCheck's servers.

## Profiles

A profile is a tag. A server can be in any number of profiles, or none, and
keeps one endpoint and one sign-in whatever its profiles. Renaming anything
or changing profiles never changes a pasted endpoint.

```sh
coatcheck profile add --name work --icon 💼
coatcheck profile add --name home
coatcheck server add --name linear --url https://mcp.linear.app/mcp -p work
coatcheck server link --server linear --profile home
coatcheck server unlink --server linear --profile work
```

`server edit --server linear` changes only the options you give; `-p` there
replaces its profiles. An edit that changes nothing says "nothing to change".

In the UI, choose a profile in the sidebar to see its servers. Drop a row on
a profile to add it there, or hold Option to move it out of the one you are
in. Profiles in a row's menu does the same by keyboard. Tick rows (Shift-click
for a range) to change several at once: drag them together, or use the bar
below the list to set their profiles, copy their MCP JSON, sign out or delete.
Deleting a profile keeps its servers. A delete or sign-out can be undone until
its toast closes; the toast stays while the pointer or focus (⌥T) is on it.
Signing in again cancels a sign-out that is still waiting. Copy MCP JSON, the
button beside the title or in a profile's menu, copies what `coatcheck export`
prints for those servers.
Drag the sidebar's edge to resize it; the button beside the title hides it.

To use two accounts on the same MCP server, duplicate it and sign in to the
copy: Duplicate in the UI, or `coatcheck server duplicate --server linear`.

## Skills folders

A server can serve a folder of [Agent Skills](https://agentskills.io/specification)
instead of a URL. In the UI, choose Skills in Add server. Each subfolder with a
valid `SKILL.md` is served over the MCP Skills extension. Folder servers need
no sign-in. Folder edits appear after a restart, or when you save the server
with its folder again (`coatcheck server edit --server skills --dir ~/skills`).
Other changes keep the current snapshot.
A missing folder or one with no valid skills shows as unavailable; other
servers keep working. You can edit or remove the unavailable server. Skills
that don't pass validation are left out, and so are symlinked skill folders;
`coatcheck status` and the status tooltip in the UI list each one with its
reason.

## Admin MCP

`http://127.0.0.1:7777/v1/admin/mcp` is how everything manages CoatCheck: the
CLI and the UI call its tools, and an agent can too. The tools are `status`,
`set_server`, `duplicate_server`, `remove_server`, `link`, `sign_in`,
`sign_out`, `set_profile`, `remove_profile` and `export`. The CLI commands
call them; run `coatcheck` (or `coatcheck help`) for the list.

## Config and state

`~/.config/coatcheck/config.toml` holds only what you declare, so it can live
in a dotfiles repo. Only a change you make rewrites it, without comments and
without values left at their defaults. Edit it by hand or pull
it with git and the running daemon applies it at once. If the edit doesn't
load, or the file goes missing, CoatCheck keeps running the last good config
and shows why; the UI and the CLI still show it, export and sign in, and
refuse changes until you restore it. A new `listen` applies when you restart
the daemon; `status` says so until then. A sign-in is deleted
only by signing out, removing its server, or changing the server's URL to
another origin (a token works only where it was issued), so undoing a hand
edit, by hand or with `server edit`, brings it back. Sign-ins live apart, one file per server in `~/.local/state/coatcheck/sessions`, which
never syncs. Both follow the XDG variables; `COATCHECK_CONFIG` and
`COATCHECK_STATE` override them. The CLI finds the daemon through the state
folder and talks only to the daemon running on that state, so give it the
same `COATCHECK_STATE` as the daemon, or the same
`COATCHECK_CONFIG` (any config other than the default keeps its state in a
`state` folder beside it).

The admin MCP is always on. If your config still has an `admin` line, delete it;
`serve` will not start until you do.

## Security

CoatCheck listens on loopback only. It does not yet authenticate local
clients, so any process on your Mac can use your signed-in servers. That is
tracked in [issue #2](https://github.com/campfireshuffle/coatcheck/issues/2).

## Credits

The UI is set in [Allo](https://allo.joshpuckett.me) by Josh Puckett (SIL Open Font License 1.1).
The emoji picker is [Frimousse](https://frimousse.liveblocks.io) (MIT) with [Emojibase](https://emojibase.dev) data (MIT).
