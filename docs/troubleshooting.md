# Troubleshooting and FAQ

## Guide

Start with `coatcheck status`. A problem with CoatCheck itself, such as a
config that doesn't load, comes first, on stderr. Then each server has one
line, and its state says what to do next.

```mermaid
flowchart TD
  start([coatcheck status]) --> state{Server's state}
  state -->|signed in / ready| harness[Check the harness has the endpoint]
  state -->|not signed in| signin[Run sign-in]
  state -->|sign-in failed| again[Sign in again]
  state -->|keeps exiting / exit status| cmd[Fix the command, then save it again]
  state -->|server unreachable| net[Check the server's URL or that the app is running]
```

| State | What it means | What to do |
|---|---|---|
| `signed in` | CoatCheck holds a working sign-in | Nothing |
| `ready` | The server needs no sign-in: a folder, a stdio server, or an HTTP server that asks for none | Nothing |
| `not signed in` | No sign-in yet | `coatcheck sign-in --server NAME` |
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
