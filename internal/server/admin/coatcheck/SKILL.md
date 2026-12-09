---
name: coatcheck
description: Manage local MCP servers, profiles and their sign-ins through CoatCheck.
---

# CoatCheck

Use `status` to see profiles, servers, local endpoints and sign-in state.
Servers and profiles are named by name or id.
Use `set_profile` with a profile to create or edit it (icon: a short label, usually one emoji);
add `name` to rename it. Endpoints already pasted keep working after renames.
Use `remove_profile` to delete a profile, removing it from its servers and
forgetting those sign-ins; a server in no other profile is removed. The last
profile cannot be removed.
Use `set_server` with a server, exactly one of url or dir, and existing profiles
to replace that server's configuration; add `name` to rename it. A server needs
at least one profile.
Use `remove_server` with a server to delete it and its sign-ins. Supply a
profile to remove only that profile.
Use `sign_in` with a server and profile to start sign-in. This can open the user's
browser; ask before doing so. Folder servers need no sign-in.
Use `sign_out` with a server and profile to forget that sign-in.

Confirm destructive changes before using set_profile, remove_profile, set_server,
remove_server or sign_out.
Tokens stay in the local credential store. These tools never return them.
