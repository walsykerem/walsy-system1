# Security Policy

## What this software is

`walsy-system1` is a local MCP relay and decision bridge: a single static Go
binary (`CGO_ENABLED=0`, standard library only) that a client spawns as its
`type: local` MCP server. It relays JSON-RPC frames byte-for-byte to a real
upstream MCP server, and can ask a System One decision model whether an in-scope
frame should proceed. All listeners are loopback-only (`stdio`, unix socket,
`127.0.0.1` HTTP/dashboard); no port is exposed to a network.

## Supported releases

| Release | Supported |
| ------- | --------- |
| 0.1.0-fix-9 | :white_check_mark: |
| older tags | :x: |

Only the release named in `release.tag` (currently `0.1.0-fix-9`) is supported;
older tags are kept for history and receive no fixes.

## In scope

- The relay itself: frame handling, stdio/unix/HTTP transports, the write/diff
  guards, and the enforcing-mode gate in `internal/app`.
- The decision bridge: capability checks, SO outage handling, and the
  `-32001` JSON-RPC refusals it returns.
- The local dashboard: `/api/*` and `/ui/*` handlers, same-origin checks, and
  the provider/combo/prompt endpoints.
- Secret handling: provider keys are read from environment variables
  (`EVREN_API_KEY`, `COMMANDCODE_API_KEY`); the provider registry stores env var
  *names*, never key values. Relay state lives under `~/.walsy-system1/` (dir
  `0700`, files `0600`, any other mode is rejected on read), and receipts and
  audit rows are redacted so key values, prompts and raw SO answers are never
  persisted or rendered.
- Supply chain of the checked-in artifact: the digest recorded in
  `walsy-system1.digest.json` and the `decision_items.json` signature.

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
