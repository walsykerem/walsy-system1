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

`release.tag` names `0.1.0-fix-9` as repo metadata: `internal/app/build.go:93-94` reads it as the installed build version, recorded in `build-version.txt` rather than compiled into the binary, and `scripts/releasegate/main.go:522-548` requires it to appear in `CHANGELOG.md`; no workflow reads it. No release approval is implied and M1 approval is pending.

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
- Supply chain of the locally built artifact: `walsy-system1` is not checked in;
  `walsy-system1.digest.json` records the reproducible local build digest, and
  `decision_items.json` has a sha256 checksum
  (`decision_items.json.sha256.sig`, checked with `sha256sum -c` (or `shasum -a 256 -c`); the `.sig`
  suffix is a name, not a signature).

## Adversary model and trust boundaries

Adversary: a local process or MCP client that can send frames, choose tool
arguments and paths, plant files/symlinks in writable temp directories, or set
`WALSY_*` environment variables for its own launch, but is not already running
as the user and does not hold the user's `~/.walsy-system1` state or keys.
Directory mode 0700 and file mode 0600 protect those files from other users,
not from same-UID processes. It cannot change the repo source or forge a TLS
certificate for the baked System One host. A remote MCP server is untrusted
content: its replies are forwarded to the client, not allowed to widen the gate.

Trust boundaries: client frame → `decodeFrame`; tool arguments → `diffSecurityCheck`
and `oldContentOnDisk`; config/state → `ReadStateFile`; gate → System One over the
baked endpoint; gate → upstream MCP server; build/receipt → installed binary.

STRIDE: spoofing is answered by session pinning and the fixed endpoint;
tampering by strict SO decoding, diff/wipe/secret checks and `O_NOFOLLOW` on
harness fixtures; repudiation by the hash-chained audit log and receipts;
information disclosure by key redaction and no prompt/response bodies in logs;
denial of service by bounded reads, timeouts and fail-open advisory mode;
elevation of privilege by capability opt-in and no config backfill of `soCapability`.

OWASP/CWE map: untrusted input decoding (CWE-20, OWASP A03) → strict JSON
allowlists; path/root escapes and unverified write targets (CWE-22/CWE-59,
A01/A04) → canonical absolute allowed roots, symlink-renamed-root rejection and
diff precheck over every string body; credential exposure (CWE-522, A02) → redacted logs, no key on
`WALSY_SO_ENDPOINT` overrides; insecure temp files (CWE-59/CWE-73, A01/A04) →
`O_NOFOLLOW` and private homes; incomplete denial of a write (CWE-693, A04) →
unknown or multiple body strings refuse rewriting; resource exhaustion (CWE-400/CWE-772, A04) →
bounded reads and timeout cleanup; artifact mismatch (CWE-345, A08) → recorded
build digest with no checked-in binary claimed.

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
