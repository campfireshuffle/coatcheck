# Config, state and settings

| | Path | Holds | Sync it? |
|---|---|---|---|
| Config | `~/.config/coatcheck/config.toml` | Servers, profiles, `listen` | Yes, in your dotfiles, without secrets in `env` |
| State | `~/.local/state/coatcheck/` | Sign-ins, client secrets and API keys, encrypted, per server; site icons in `icons/` | Never |

## The config file

- It holds only what you declare. CoatCheck rewrites it only when you change
  something, without comments or default values.
- Edit it by hand or `git pull` it, and the running daemon applies it at once.
- CoatCheck keeps a server's `url` with its scheme and host in lowercase,
  the form its sign-in metadata names; the path stays as you typed it.
- Each server and profile has an `id` that CoatCheck assigns, so add new ones
  with the CLI or the UI, not by hand.
- If the file goes missing or doesn't load, the daemon keeps the last good
  config, shows why, and refuses changes until you fix it.
- Removing a server from the file by hand doesn't delete its sign-in or
  its secrets, so undoing the edit brings them back. They stay until the
  server is removed with CoatCheck (`coatcheck server remove`, or the
  admin MCP).
- Moving a server to another origin by hand keeps its sign-in, unread and
  unsent, until an edit moves it back, but deletes its secrets at once.
- Only signing out, removing the server, or moving it to another origin or
  changing it to a folder or command with CoatCheck, or adding `api_key` by
  hand or with CoatCheck, deletes a sign-in.
- A hand edit that a secret no longer fits deletes it at once, and undoing
  the edit doesn't bring it back. Moving the server to another origin,
  or making it a folder or command, deletes its client secret or API key;
  changing or removing `client_id`, or adding `api_key`, deletes the client
  secret; removing `api_key` deletes the API key. See
  [when a secret is deleted](sign-in.md#secrets).

## Sign-ins

Tokens are encrypted, with the key in the Keychain, and refreshed for you. A
sign-in ends only when the server's sign-in service refuses a refresh;
`status` then shows why, such as `sign-in failed: sign-in expired`.

Client secrets and API keys are kept the same way, never in the config. See
[Sign-in methods](sign-in.md#secrets) for how to set them and when they're
deleted.

## The listen address

The daemon listens on `127.0.0.1:7777`. A new `listen` applies at the next
restart. Set it with `coatcheck settings --listen ADDR`, the Settings dialog
or by hand; `--listen=""` goes back to 127.0.0.1:7777. `coatcheck settings` prints the address in use, then a saved one
with `restart to apply`.

The command and the dialog need a running daemon. To start on another port,
such as when 7777 is taken, put `listen = "127.0.0.1:7778"` in the config
first.

To reach CoatCheck from other devices, see [Security](ARCHITECTURE.md#security).

## Site icons

A server's row shows the icon you picked; with `auto`, the default, its
site's icon if it has one; else its type's glyph. To find site icons, the
daemon contacts the site of each HTTPS server whose icon is `auto` itself,
with no third-party service: it asks the server's host and, if that has
none, its parent domain with one label dropped (`mcp.example.com`, then
`example.com`).

- It keeps a found icon for a month and a missing one for a day, and never
  keeps SVG or anything over 256 KB.
- When a site or its icon can't be reached, it keeps the icon it has and
  tries again an hour later, unless the icon's host name doesn't resolve:
  that counts as no icon.
- It serves them at `/v1/icons/<host>`, only for hosts in your config and
  only to its own UI: requests from other web pages get 403. Tests never
  fetch icons.

## Other locations

Both paths follow the XDG variables, and `COATCHECK_CONFIG` and
`COATCHECK_STATE` override them. A config outside the default path keeps its
state in a `state` folder beside it. The CLI talks to the daemon running on
its state, so give both the same variables.

## Logs

The Homebrew service logs to `$(brew --prefix)/var/log/coatcheck.log`.
`coatcheck serve` in a terminal logs to the terminal.
