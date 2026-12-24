# Stdio servers

A server can run a command that speaks MCP over stdio, the way harness
configs do:

```sh
coatcheck server add --name github \
  --command "op run -- npx -y @modelcontextprotocol/server-github" \
  --env GITHUB_PERSONAL_ACCESS_TOKEN=op://Private/GitHub/token --cwd ~/code
```

Harnesses reach it at its endpoint like any other server, and `export` lists
it as `type: http`.

In `coatcheck ui`, choose stdio under Type. Command takes the line,
Environment takes one `NAME = value` row per variable, each name once, and
Working folder is optional.

## The command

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

## Secrets

Values in `env` are stored in the config as written. Keep secrets out of it:
store a reference there and run the server through a wrapper that resolves
it, as `op run --` does above.

## When processes start and stop

Each harness session gets its own process. It starts with the session's
first request and stops when:

- the session ends;
- that first request gives up before the process answers;
- 15 minutes pass after its last request ends (a harness that keeps its
  event stream open keeps its process);
- the server already has 16 sessions and a new one needs room (the least
  recently used idle one goes);
- you change the command, env or cwd;
- the daemon stops.

Stopping a process stops everything it started, except a process that left
its process group and whose parent had already exited: macOS hands that one
to launchd, and CoatCheck can't trace it back.

## When a command fails

Adding or changing the command, or starting the daemon, starts it once to
check that it answers. If it doesn't, `status` shows why, with its exit
status and last stderr line, until a process answers.

A command that exits within 10 seconds of starting three times in a row
shows as `keeps exiting` until one stays up for 10 seconds. New sessions then
get 503 with `Retry-After` at once, without starting it, until a wait has
passed: 1 second at first, doubling with each further failure up to 5
minutes.
