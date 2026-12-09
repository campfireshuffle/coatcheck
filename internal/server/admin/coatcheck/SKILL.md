---
name: coatcheck
description: Manage local MCP servers, profiles and their sign-ins through CoatCheck.
---

# CoatCheck

Use `status` to see servers, profiles, local endpoints and sign-in state.
Each server has one endpoint and one sign-in. A profile is a tag: a server can
be in any number of profiles, or none. Servers and profiles are named by name
or id.
Use `set_server` with a server and exactly one of url or dir to replace that
server's configuration; add `name` to rename it and `profiles` to replace its
profiles. Leave `profiles` out to keep them. The endpoint and sign-in never
depend on profiles.
Use `remove_server` with a server to delete it and its sign-in.
Use `set_profile` with a profile to create or edit it (icon: a short label,
usually one emoji); add `name` to rename it.
Use `remove_profile` to delete a profile. Its servers stay.
Use `sign_in` with a server to start sign-in. This can open the user's
browser; ask before doing so. Folder servers need no sign-in.
Use `sign_out` with a server to forget its sign-in.

Confirm destructive changes before using set_profile, remove_profile, set_server,
remove_server or sign_out.
Tokens stay in the local credential store. These tools never return them.
