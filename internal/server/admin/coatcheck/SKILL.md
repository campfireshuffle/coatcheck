---
name: coatcheck
description: Manage local MCP servers, profiles and their sign-ins through CoatCheck.
---

# CoatCheck

Use `status` to see profiles, servers, local endpoints and sign-in state.
Each server is in exactly one profile and has its own sign-in. Servers and
profiles are named by name or id.
Use `set_profile` with a profile to create or edit it (icon: a short label, usually one emoji);
add `name` to rename it. Endpoints already pasted keep working after renames.
Use `remove_profile` to delete a profile. Its servers move to the default
profile and keep their sign-ins. The default profile cannot be removed.
Use `set_server` with a server and exactly one of url or dir to replace that
server's configuration; add `name` to rename it and `profile` to move it. A
server moves with its sign-in and its endpoints keep working. Without a profile
a new server joins the default profile.
Use `remove_server` with a server to delete it and its sign-in.
Use `sign_in` with a server to start sign-in. This can open the user's
browser; ask before doing so. Folder servers need no sign-in.
Use `sign_out` with a server to forget its sign-in.

Confirm destructive changes before using set_profile, remove_profile, set_server,
remove_server or sign_out.
Tokens stay in the local credential store. These tools never return them.
