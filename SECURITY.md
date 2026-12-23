# Security

CoatCheck holds sign-ins to your MCP servers, so security reports matter.

## Reporting a vulnerability

Please report privately through
[GitHub's private vulnerability reporting](https://github.com/campfireshuffle/coatcheck/security/advisories/new),
not in a public issue. Include the version (`coatcheck --version`), what an
attacker can do, and steps to reproduce.

## Supported versions

Only the latest release gets fixes. Upgrade with `brew upgrade coatcheck`.

## Known limits

CoatCheck doesn't authenticate clients: anything that can reach its address
can use your sign-ins ([issue #2](https://github.com/campfireshuffle/coatcheck/issues/2)).
By default it listens only on `127.0.0.1`. See
[Security](docs/ARCHITECTURE.md#security) for the full model.
