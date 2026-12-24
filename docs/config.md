# Config, state and settings

| | Path | Holds | Sync it? |
|---|---|---|---|
| Config | `~/.config/coatcheck/config.toml` | Servers, profiles, `listen` | Yes, in your dotfiles, without secrets in `env` |
| State | `~/.local/state/coatcheck/` | Sign-ins, client secrets and API keys, encrypted, per server | Never |

## The config file

- It holds only what you declare. CoatCheck rewrites it only when you change
  something, without comments or default values.
- Edit it by hand or `git pull` it, and the running daemon applies it at once.
- Each server and profile has an `id` that CoatCheck assigns, so add new ones
  with the CLI or the UI, not by hand.
- If the file goes missing or doesn't load, the daemon keeps the last good
  config, shows why, and refuses changes until you fix it.
- Removing a server from the file by hand doesn't delete its sign-in, so
  undoing the edit brings it back. Only signing out, removing the server,
  moving it to another origin or adding `api_key` deletes one.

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
or by hand. `coatcheck settings` prints the address in use, then a saved one
with `restart to apply`.

The command and the dialog need a running daemon. To start on another port,
such as when 7777 is taken, put `listen = "127.0.0.1:7778"` in the config
first.

To reach CoatCheck from other devices, see [Security](ARCHITECTURE.md#security).

## Other locations

Both paths follow the XDG variables, and `COATCHECK_CONFIG` and
`COATCHECK_STATE` override them. A config outside the default path keeps its
state in a `state` folder beside it. The CLI talks to the daemon running on
its state, so give both the same variables.

## Logs

The Homebrew service logs to `$(brew --prefix)/var/log/coatcheck.log`.
`coatcheck serve` in a terminal logs to the terminal.
