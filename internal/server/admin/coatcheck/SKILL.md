---
name: coatcheck
description: Manage local MCP servers, profiles and their sign-ins through CoatCheck.
---

# CoatCheck

Use `status` to see servers, profiles, local endpoints and sign-in state.
Each server has one endpoint and one sign-in. A profile is a tag: a server can
be in any number of profiles, or none. Servers and profiles are named by name
or id.

Use `set_server` with a name and a url, dir or command to add a server. A
command runs a stdio MCP server, one process per session, with optional `env`
(name to value) and `cwd`. With `server`, it changes that server: `name`
renames it, `url`, `dir` or `command` points it elsewhere, `profiles` replaces
its profiles. Fields left out stay as they are. The endpoint and sign-in
never depend on profiles.
A URL server signs in automatically. When `status` says it needs something,
`set_server` gives it: `client_id` (with `client_secret` for a confidential
client), `scopes`, `authorization_server` for a server that publishes no
sign-in metadata, or `api_key_value`, an API key, with `api_key`, the header
for it (default: Authorization). `signInNeeds` names the field a sign-in is
waiting for. An empty value clears a field. Ask the user to type a secret
themselves (the web UI or `coatcheck server edit`) rather than pass it
through the conversation; `status` says only whether one is set.
Use `duplicate_server` to copy a server for a second account; the copy is
signed out, keeps the client secret and has no API key.
Use `link` to put a server in a profile, and `link` with `unlink` to take it out.
Use `remove_server` to delete a server and its sign-in.
Use `set_profile` with a name to add a profile (icon: a short label, usually
one emoji). With `profile`, it renames it or changes its icon.
Use `remove_profile` to delete a profile. Its servers stay.
Use `sign_in` with a server to start sign-in. This can open the user's
browser; ask before doing so. Folder and stdio servers need no sign-in.
Use `sign_out` with a server to forget its sign-in.
Use `export` for the mcpServers entries a harness file needs.
Use `set_settings` with `listen` to change the address CoatCheck listens on,
such as `0.0.0.0:7777` for every network; it applies after a restart, and until
then `status` shows it as `restart`. Anything that can reach the address can
use the signed-in servers, so ask first.

A change's `message` says what it did and what comes next. A refused call says why. When one input field is at fault, its structured
content names it: `{"field": "dir"}`.

Confirm destructive changes before using set_server, remove_server, sign_out,
set_profile, remove_profile or set_settings.
Tokens stay in the local credential store. These tools never return them.
Env values are stored as written in the config; keep secrets out of them.
