# Security Policy

## What this software is

`walsy-system1` is a local MCP relay and decision bridge: a single static Go
binary (`CGO_ENABLED=0`, standard library only) that a client spawns as its
`type: local` MCP server. It relays JSON-RPC frames byte-for-byte to a real
upstream MCP server, and can ask a System One decision model whether an in-scope
frame should proceed. All listeners are loopback-only (`stdio`, unix socket,
`127.0.0.1` HTTP/dashboard). Every listener binds loopback only: the HTTP
listener rejects a non-loopback host (`errNonLoopback`) and the dashboard
binds `127.0.0.1` explicitly.

`release.tag` names `0.1.0-fix-9` as repo metadata: `internal/app/build.go:93-94` reads it as the installed build version, recorded in `build-version.txt` rather than compiled into the binary, and `scripts/releasegate/main.go:379-397` requires it to appear in `CHANGELOG.md`; no workflow reads it. No release approval is implied and M1 approval is pending.

## In scope

- The relay itself: frame handling, stdio/unix/HTTP transports, the write/diff
  guards, and the enforcing-mode gate in `internal/app`.
- The decision bridge: capability checks, SO outage handling, and the
  `-32001` JSON-RPC refusals it returns.
- The local dashboard: `/api/*` and `/ui/*` handlers, same-origin checks, and
  the provider/combo/prompt endpoints.
- Secret handling: provider keys are read from the environment var named by the
  provider's `keyEnv` (`EVREN_API_KEY`, `COMMANDCODE_API_KEY`, default `API_KEY`);
  dashboard `ADD KEY` stores key *values* in `~/.walsy-system1/keys/` (dir
  `0700`, files `0600`), and the provider registry stores only env var *names*,
  never key values. Relay state lives under `~/.walsy-system1/` (dir
  `0700`, files `0600`; state, key and registry reads reject symlinks, non-regular
  files and any other mode), and receipts and
  audit rows are allowlisted: method and tool names, status/reason/decision
  labels, counts, latency, provider, receipt hashes and ids only. Key values,
  prompts, response bodies and raw SO answers are never written to receipts or
  audit rows and never rendered.
- Supply chain of the checked-in artifact: the digest recorded in
  `walsy-system1.digest.json` and the `decision_items.json` sha256 checksum
  (`decision_items.json.sha256.sig`, checked with `sha256sum -c` (or `shasum -a 256 -c`); the `.sig`
  suffix is a name, not a signature).

Out of scope: the System One model service itself, third-party MCP servers this
relay forwards to, and anything reachable only by editing files the user already
controls.

## Reporting a vulnerability

Open a private security advisory on this repository (GitHub → Security →
Advisories → "Report a vulnerability"). Do not open a public issue for a
suspected vulnerability, and do not include live API keys or customer data in
the report.

Please include: affected release tag, transport (`stdio`/`unix`/`http`/
`dashboard`), mode (`advisory`/`enforcing`), a minimal reproduction, and the
impact you believe it has. Fixes land on the supported tag with a `CHANGELOG.md`
entry that names the behaviour change.
