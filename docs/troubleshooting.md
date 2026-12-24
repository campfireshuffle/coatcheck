# Troubleshooting and FAQ

## Guide

Start with `coatcheck status`. A problem with CoatCheck itself, such as a
config that doesn't load, comes first, on stderr. Then each server has one
line, and its state says what to do next.

```mermaid
flowchart TD
  start([coatcheck status]) --> state{Server's state}
  state -->|signed in / ready / key set| harness[Check the harness has the endpoint]
  state -->|not signed in| signin[Run sign-in]
  state -->|needs client ID / sign-in metadata / an API key| next[Run the command status prints]
  state -->|sign-in failed| again[Sign in again]
  state -->|credential store unavailable| unlock[Unlock the Keychain, or set a damaged key or secret again]
  state -->|keeps exiting / exit status| cmd[Fix the command, then save it again]
  state -->|server unreachable| net[Check the server's URL or that the app is running]
```

| State | What it means | What to do |
|---|---|---|
| `signed in` | CoatCheck holds a working sign-in | Nothing |
| `ready` | The server needs no sign-in: a folder, a stdio server, or an HTTP server that asks for none | Nothing. If status adds `sign-in offered`, the server publishes sign-in metadata: sign in if its calls need it |
| `not signed in` | No sign-in yet | `coatcheck sign-in --server NAME` |
| `needs client ID` | The server's sign-in service registers no clients | Register your own OAuth client, then `coatcheck server edit --server NAME --client-id ID`; see [Sign-in methods](sign-in.md#a-server-that-needs-your-own-oauth-client-google-workspace) |
| `needs sign-in metadata` | The server publishes no sign-in metadata | `coatcheck server edit --server NAME --authorization-server URL`; see [Sign-in methods](sign-in.md#a-server-with-no-sign-in-metadata) |
| `needs an API key` | The server has `api_key` but no key is set | `coatcheck server edit --server NAME --api-key` |
| `key set` | The server sends its API key | Nothing |
| `credential store unavailable` | The Keychain key that unlocks the server's sign-in, client secret or API key can't be read, for example while the Keychain is locked. Or the file that holds the client secret or API key is damaged: the log says `stored session is damaged` | If the Keychain is locked, unlock it. Status reads it again, so no restart is needed. Don't type the key again: it's still stored. If the file is damaged, set the key or secret again: `coatcheck server edit --server NAME --api-key`, or `--client-secret` |
| `sign-in failed: …` | The server's sign-in service refused a refresh, for example `sign-in expired` | Sign in again |
| `exit status N: …` | A stdio command failed its check; the last stderr line follows | Fix the command, see [Stdio servers](stdio-servers.md#when-a-command-fails) |
| `keeps exiting` | A stdio command exited within 10 seconds three times in a row | As above; new sessions wait up to 5 minutes between tries |
| `server unreachable` | The server didn't answer | Check its URL, or start the app that serves it |

If a state isn't clear, read the log:

```sh
tail -f "$(brew --prefix)/var/log/coatcheck.log"
```

Stdio servers write their stderr there too, prefixed with the server's name.

## FAQ

**Sign-in stops with `server needs a client ID`, and status shows `needs client ID`.**
The server's sign-in service registers no clients, so you register one
yourself and give CoatCheck its ID and secret. See
[Sign-in methods](sign-in.md#a-server-that-needs-your-own-oauth-client-google-workspace).

**Sign-in fails with `authorization server changed`.**
The client secret was first used with another sign-in service, and goes
only to that one. Set it again: `coatcheck server edit --server NAME
--client-secret`.

**Sign-in fails with `token request refused (invalid_client: …)`.**
The sign-in service didn't accept your client. Its secret may be missing,
as on a machine your config was synced to, or wrong. Set it:
`coatcheck server edit --server NAME --client-secret`.

**Status says the sign-in lasts until its access token expires.**
The sign-in service issued no refresh token, so you'll sign in again when
the token ends. See [Refresh tokens](sign-in.md#refresh-tokens).

**Where do I put an API key or client secret?**
Never in `config.toml` or a flag value: CoatCheck asks for it, or reads it
from a pipe, and stores it encrypted. See [Secrets](sign-in.md#secrets).
**The CLI says the daemon is another version.**
You upgraded, but the daemon still runs the old binary. The CLI refuses it
and names both versions. Run `brew services restart coatcheck`, or stop and
rerun `coatcheck serve` if it runs in a terminal.

**Port 7777 is taken.**
Put `listen = "127.0.0.1:7778"` in `~/.config/coatcheck/config.toml`, then
start CoatCheck. See [the listen address](config.md#the-listen-address).

**My stdio command works in a terminal but not in CoatCheck.**
CoatCheck gives it your login shell's environment, which covers `.zprofile`
but not `.zshrc`. Set `PATH` in `.zprofile`, or pass `--env`. See
[Stdio servers](stdio-servers.md#the-command).

**My harness lost its connection to a stdio server.**
CoatCheck ends a stdio session after 15 minutes with no request open, and
when a server has more than 16 sessions. The harness gets a 404 and starts a
new session on its next request, as the MCP spec requires.

**I edited the config by hand and nothing changed.**
The daemon applies valid edits at once. If the file doesn't load, `status`
says why and the daemon keeps the last good config until you fix it.

**Is it safe to use?**
CoatCheck doesn't check who's asking: anything that can reach its address can
use your sign-ins. By default that means only processes on your Mac. Read
[Security](ARCHITECTURE.md#security) before opening it to other devices.

**Can I use it from my phone or another computer?**
Yes, with care. See [Security](ARCHITECTURE.md#security).
