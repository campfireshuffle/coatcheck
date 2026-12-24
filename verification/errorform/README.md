# Error form

**Promise.** Every error CoatCheck answers itself reads
`coatcheck: [<server>: ]<problem>[; next: <command>]`: one `coatcheck: `
prefix, a lowercase start, and a `next:` that names a coatcheck or brew command.

**Harm.** When it breaks, the user gets a message that names the wrong thing
(a Kong command, `server x:`), says nothing they can act on (a bare library
error), or tells them to run something that isn't a command. Every harness
and script that reads these lines gets a second shape to handle.

Run: `verification/errorform/run.sh` (about 2 s; exit 1 on a violation).
`--mutants` runs each broken copy below (about 18 s; exit 1 if one passes).
`--untag` also fails on tagged violations. `--list` prints every message checked.

The check is `TestErrorForm` in `cmd/coatcheck/errorform_test.go`, so
`make test` and `go test ./...` run it too. It uses the package's own
harness (`servedWith` in `cli_test.go`): the real CLI (`run`) against an
in-process daemon (`server.New(...).Handler()`), with no network, no fixed
port and nothing bound except loopback test servers on port 0.

## Rules

Each message the table produces is checked against all of these
(`formViolations`):

1. **One line.**
2. **Prefix.** It starts with `coatcheck: `, and no `coatcheck: ` follows.
   Admin MCP tool errors are checked as the CLI prints them, `coatcheck: ` +
   the tool's text, so a tool error that carries its own prefix fails here.
3. **Some problem.** Something follows the prefix, and the server name if it leads.
4. **No command prefix.** The first segment (before `: `) is not one of
   Kong's command paths (`server add`, `export`, `settings`, …), read from
   the CLI's Kong model.
5. **No `server <name>:` wording** in any `: `-separated segment.
   `server names:` (the rule for names) is not a server.
6. **Lowercase start**, both after the prefix and after a leading server name.
7. **No bare library error.** The problem (after the prefix and a leading
   server name) does not start with a dependency's error text: go-shellwords'
   own error (read from the library at run time), `fs.ErrNotExist`,
   `fs.ErrPermission`, `io.EOF`, `io.ErrUnexpectedEOF`, context errors,
   encoding/json syntax errors, `toml: `, `open `, `dial tcp`, `Post "`,
   `Get "`, `parse "`.
8. **`next:`** comes after `; ` and is followed by a command a user can run,
   with at most one `(or <command>)` after it. A `coatcheck …` command is
   read as the shell reads it (go-shellwords, so an empty `--env=""` is
   empty), and must parse with the CLI's own Kong model (`cliParser`, `run`'s own
   `newParser`, parsed but never run): a known command path and its flags, nothing
   after them. A `brew …` command must be `brew services start coatcheck`,
   `brew services restart coatcheck` or `brew upgrade coatcheck`. One
   alternative is allowed that is not a command, and only after brew's
   restart (`byHand`): `brew services restart coatcheck (or stop and rerun
   coatcheck serve)`, the version refusal's advice for a daemon run in a
   terminal. So `next: coatcheck endpoints` (no such command), `next:
   coatcheck status to find the endpoint` (prose after the command), and
   prose after or instead of that `(or …)` all fail.

## Exceptions (from docs/ARCHITECTURE.md, "Request path", the error-form paragraph)

- The MCP SDK's own plain-text answers on MCP endpoints (`/v1/admin/mcp`,
  skills and stdio servers under `/v1/mcp/`): not sampled.
- Advice endings (`session not found; start a new one with initialize`,
  `shutting down; try again once it restarts`): sampled; they pass, since the
  rules ask nothing of a `; ` clause that isn't `next:`.
- `/oauth/callback` (Q-B): outside `/v1/`, not sampled.

## Mapping

| Part of the check | Code it stands for |
|---|---|
| `errorLine(err)` of each refused command | `cmd/coatcheck/main.go:80` `errorLine`, what `main` prints |
| Kong cases (unexpected argument, unknown flag, missing flags, missing value, bad bool, xor) | Kong's parse through `run` and `unprefixed` (`main.go:109`) |
| `--env novalue`, `server edit`/`profile edit` without the ref | `envMapper` (`main.go:874`), `Validate` (`main.go:591,797`) |
| `server add/duplicate`, `profile add/edit` refusals | `ServerSpec.Validate`, `SetServerInput.Validate`, `SetProfileInput.Validate` (`internal/server/tools.go:42,103,148`) |
| `--command` cases (quote, `|`, `>`, `&`, blank, `A=1 x`, trailing `\`) | `stdio.Words` (`internal/stdio/stdio.go:55`) |
| `--url` cases, `--listen` cases | `config.ValidateURL`, `config.ValidateListen` (`internal/config/config.go`) |
| Daemon refusals (no server/profile, name used, CoatCheck itself, unknown profile on add/export) | `internal/server/operations.go`, `config.ErrSelf` |
| Not running, stopped daemon file, already running, another state, another version (an older daemon and an older CLI), no answer | `main.go:38,246,296,326`, `otherVersion` (`main.go:407`) |
| A config that doesn't load (missing, bad TOML, `[admin]`, unknown key, wrong shape) | `config.Reread` (`internal/config/config.go`) via the daemon |
| A hand-edited config that breaks a rule (19 cases) | `Config.validate`, `validateEntity`, `Server.validate`, `IconError` (`internal/config/config.go`) |
| `status` with a config that doesn't load: each line plain `coatcheck status` prints to stderr (`stderrLines`; `status --json` only waits for the daemon to see the change) | `statusCmd.Run` (`main.go:517-522`) |
| Export guards (invalid JSON, not an object, key twice, mcpServers not an object, foreign entry, dangling link, missing folder, a folder, an answer with no order) | `cmd/coatcheck/export.go:32,68,101,107,229,311,339,354,364` |
| Admin MCP tools called directly with bad input (13 messages) | the tool handlers (`internal/server/admin.go:132` `tool`) and `refuse` (`tools.go:199`) |
| Secret flags (combinations, a value after the flag, an empty or over-64 KB pipe), a secret with no field to use it (and the field that excludes it, which its next step clears), a sign-in that needs a client ID or sign-in metadata or stops at a client secret bound to another authorization server, an API key server with no key | `secretFlags.check`, `secretFlag.Decode`, `readSecret` and `signInCmd.Run` (`cmd/coatcheck/main.go`); the secrets loop and `signIn` in `internal/server/operations.go` |
| A hand-edited sign-in field that breaks a rule (8 cases) | `SignIn.validate` (`internal/config/config.go`) |
| The admin tool's secret fields (on a server without a URL, an add without its field, an edit without it, not a string, arguments not an object) | `internal/server/operations.go`, `secretsAreStrings` (`internal/server/admin.go`) |
| An API key server with no key stored (503) | `errNoKey` in `internal/proxy/proxy.go` |
| `/v1` 404s, forbidden host/origin, cross-site icon | `internal/server/server.go:141,180,184,550` |
| Unknown icon host | `NotFound` in `internal/icons/icons.go` |
| A page's `tools/call` without `X-Coatcheck` | `internal/server/admin.go:108` |
| Unknown suffix, not signed in, moved upstream, upstream down, body over 16 MB | `ServeHTTP` and `explain` in `internal/proxy/proxy.go` |
| Skills folder with no skill | `server.go:163` |
| stdio: no session (POST, GET), stale session, missing command, body over 16 MB | `internal/stdio/stdio.go:230,246,250,258` |

Parts that stand for nothing in the code: the `source` labels (each case is
labelled by hand with the file that builds its message), and the test's
config builder `formConfig`.

## Reach (at the sync commit)

172 samples, 138 distinct messages:

| Source | Distinct messages |
|---|---|
| cmd/coatcheck/export.go | 11 |
| cmd/coatcheck/main.go | 9 |
| cmd/coatcheck/main.go (secret flags) | 7 |
| cmd/coatcheck/main.go (sign-in) | 2 |
| cmd/coatcheck/main.go (status stderr) | 2 |
| internal/config/config.go (ValidateURL) | 6 |
| internal/config/config.go (listen) | 1 |
| internal/config/config.go (load) | 5 |
| internal/config/config.go (sign-in fields) | 7 |
| internal/config/config.go (validate) | 19 |
| internal/icons/icons.go | 1 |
| internal/proxy/proxy.go | 6 |
| internal/server (admin tool error) | 13 |
| internal/server (admin tool error, secrets) | 5 |
| internal/server/admin.go | 1 |
| internal/server/operations.go | 6 |
| internal/server/operations.go (secrets) | 3 |
| internal/server/server.go | 5 |
| internal/server/tools.go | 9 |
| internal/stdio/stdio.go | 4 |
| internal/stdio/stdio.go (Words) | 6 |
| kong (via main.go `run`) | 10 |

The table is enumerated, not sampled: every case runs every time. A case
the code no longer refuses fails the run ("the table is out of date").

## Scope and bounds

The check covers the messages in its table, not every message the code can
build. Left out:

- Sign-in failures past discovery (`sign-in failed: …`, most `auth.Error`
  lines, the OAuth callback page): they need an OAuth flow. The three that
  stop before the browser, a client ID, sign-in metadata and a client
  secret bound to another authorization server, are sampled against
  loopback servers.
- stdio backoff (`keeps exiting: …`), a child that exits mid-session,
  `no answer to initialize within 10s`, and `shutting down` (`ErrStopping`,
  `errClosing`): they need timing or a stopping daemon.
- `credential store unavailable`, `read keychain`, `save <path>`, write
  failures in export (`write <path>: …`): they need a failing Keychain or disk.
- A JSON-RPC error from the admin MCP (as opposed to a tool error): no input
  in the table reached one; the SDK did not refuse a `pattern` violation
  (`cwd: "relative"`), the tool's `Validate` did.
- The SDK's own plain-text answers (the documented exception), and
  `/` (the web UI), whose `web UI not built; next: make web` is outside `/v1/`.
- Notes printed to stderr that are not errors: `listen <addr>: restart to apply`.
- `; ` clauses other than `next:` (such as `; left it unchanged`) are not
  checked; the form doesn't settle them.
- The path that leads config refusals (`coatcheck: <path>: notes: …`) is
  not checked (backlog r2 cli-admin LOW 2).
- The bare-library rule knows only the texts listed in rule 7.

Assumptions that make it kinder than the world: the daemon is in-process,
with `routeTransport` in place of the network; the skills folder is loaded
in the test the way `config.Load` does at `serve`.

## Mutants

`run.sh --mutants` copies the tree, applies one change, and expects the
check to fail on the named rule.

| Mutant | Code change it stands for | Rule it breaks |
|---|---|---|
| command-prefix | `run` returns Kong's error without `unprefixed` (G8 r1: `coatcheck: server add: …`) | 4 |
| server-wording | proxy's not-signed-in line says `server <name>:` (G8 r1: config's `server <name>:`) | 5 |
| bare-library-error | `stdio.Words` returns go-shellwords' error (R2-8: `invalid command line string`) | 7 |
| capital-start | `errDaemonNotRunning` starts with `Not` | 6 |
| next-prose | proxy's unknown-suffix line has prose after `next:` (G8 r1: `/v1/mcp/zzz`) | 8 |
| next-trailing-prose | proxy's unknown-suffix line reads `next: coatcheck status to find the endpoint` (review r3) | 8 |
| next-not-a-command | server's `/v1` 404 reads `next: coatcheck endpoints`, a command the CLI doesn't have (review r3) | 8 |
| or-trailing-prose | the version refusal reads `(or stop and rerun coatcheck serve) to load this build` | 8 |
| or-other-advice | the version refusal's alternative is other prose, `(or restart it however you run it)` | 8 |
| by-hand-after-upgrade | the older CLI's `brew upgrade coatcheck` carries the by-hand alternative | 8 |
| secret-server-wording | a secret on a server without a URL is refused as `server <name>: …` (the loop branch's wording before the merge with PR 29) | 5 |
| signin-command-prefix | a secret flag refusal carries Kong's `server edit: ` | 4 |
| key-next-not-a-command | the API key 503's next step gives `--api-key` a value, which the CLI refuses | 8 |
| signin-next-in-detail | a sign-in failure prints its detail's `next:` inside the parentheses, `(…; next: coatcheck server edit --server x --client-secret)` (round 2 merge) | 8 |
| double-prefix | operations' `no server` carries `coatcheck: ` (caught only on the admin MCP sample) | 2 |

## Found

- **F-errorform-1** (r3, G3-4, fixed): `coatcheck status` with a config that
  doesn't load printed the reason to stderr with no `coatcheck: ` prefix.
  It now prints `coatcheck: config.toml is missing; restore it first` and
  `coatcheck: read <path>: toml: …`, sampled untagged; `knownTags` is empty.

The trigger's defects are each re-found by a mutant: Kong prefixes
(command-prefix), `server <name>:` (server-wording; the 19 config cases also
catch it in `config.go`), prose after `next:` (next-prose, next-trailing-prose), a `next:` naming no command (next-not-a-command), prose in or after the one by-hand `(or …)` (or-trailing-prose, or-other-advice, by-hand-after-upgrade), the bare
shellwords error (bare-library-error). A `/v1` route falling through to Go's
`404 page not found` fails rule 2 on the `/v1/nope`, `/v1/mcp/a/b` and
`DELETE /v1/icons` samples.

## Covers

`cmd/coatcheck/main.go`, `cmd/coatcheck/export.go`,
`internal/server/tools.go`, `internal/server/operations.go`,
`internal/server/server.go`, `internal/server/admin.go`,
`internal/config/config.go`, `internal/stdio/stdio.go`,
`internal/proxy/proxy.go`, `internal/icons/icons.go`, and docs/ARCHITECTURE.md's
error-form paragraph.

**Sync commit:** 9f199c0.
