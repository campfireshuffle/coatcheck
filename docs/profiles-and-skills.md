# Profiles, second accounts and skills folders

## Profiles

A profile is a tag. A server can be in any number of profiles, or none. It
keeps one endpoint and one sign-in whatever its profiles.

```sh
coatcheck profile add --name work --icon 💼
coatcheck server add --name sentry --url https://mcp.sentry.dev/mcp --profile work
coatcheck server link --server linear --profile work
coatcheck server unlink --server linear --profile work
```

In the UI, pick a profile in the sidebar to see its servers, and drag a row
onto a profile to add it there. Tick rows to change several at once from the
bar below the list. Deleting a profile keeps its servers. Deletes and
sign-outs can be undone until their toast closes.

To give each harness only one profile's servers, export per profile:
`coatcheck export --path FILE --profile work` (see
[Connect a harness](harnesses.md)).

## Two accounts on one server

Duplicate the server and sign in to the copy: Duplicate in the UI, or

```sh
coatcheck server duplicate --server linear
coatcheck sign-in --server linear-2
```

The copy starts signed out, in the same profiles, with its own endpoint.

## Skills folders

A server can serve a folder of [Agent Skills](https://agentskills.io/specification)
instead of a URL:

```sh
coatcheck server add --name skills --dir ~/skills
```

Each subfolder with a valid `SKILL.md` is served over the MCP Skills
extension. Folder servers need no sign-in.

CoatCheck reads the folder at start and when you save the server with its
folder again:

```sh
coatcheck server edit --server skills --dir ~/skills
```

Skills it leaves out, such as invalid or symlinked ones, appear in `status`
and the UI with the reason:

```
skills skipped linked: is a link, not a folder
```
