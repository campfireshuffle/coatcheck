# Security

CoatCheck doesn't authenticate clients. Anything that can reach its address
can use your signed-in servers. That is tracked in
[issue #2](https://github.com/campfireshuffle/coatcheck/issues/2).

## On your Mac (the default)

By default it listens on `127.0.0.1:7777`, so only processes on your Mac can
reach it. There it answers only requests addressed to this machine or a local
network name, which stops DNS rebinding. The admin MCP refuses browser
requests from other sites in every mode, so the UI works only on your Mac, at
`127.0.0.1` or `localhost`.

## From other devices

To use it from other devices, such as over a tailnet, listen on every
network and restart:

```sh
coatcheck settings --listen 0.0.0.0:7777
brew services restart coatcheck
```

Then any device that can reach your Mac on port 7777 can use your sign-ins,
with no check of who it is. Only do this on a network you trust, and block
the port elsewhere with a firewall or tailnet ACLs.

- Sign in from a browser on the Mac itself.
- Exports and printed endpoints still use `127.0.0.1`; other devices use your
  Mac's address instead.
- Use `0.0.0.0`, not one address such as `192.168.1.5`. Sign-in sends the
  browser back to the listen address over plain http, and sign-in servers
  accept that only for a loopback address.
