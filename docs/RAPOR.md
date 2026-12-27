# walsy-system1 — static map; mode is operator-selected (unset refuses startup)

Scope: read-only. One locally built binary plus its Go source tree. Static
evidence only; no live SO call was made while producing this report. The binary
is not checked in; `walsy-system1.digest.json` records the reproducible build.

## Threat model and boundaries

Adversary: a local MCP client/process that controls frames, tool arguments,
writable temp paths and `WALSY_*` overrides, but is not already running as the
user and does not hold the user's `~/.walsy-system1` state or keys; 0700/0600
protect those files from other users, not from same-UID processes. Repo source
and the baked endpoint's TLS identity are also out of scope. Trust boundaries are
client frame → `decodeFrame`, tool arguments → diff/wipe/secret checks,
config/state → `ReadStateFile`, gate → System One, gate → upstream MCP server,
and build/receipt → installed binary. STRIDE/OWASP/CWE mapping: spoofing via
session pinning and endpoint pinning; tampering via strict decoding,
`O_NOFOLLOW` and bounded reads (CWE-20/CWE-59, OWASP A03/A01); repudiation via
hash-chained audit and receipts; disclosure via key redaction (CWE-522, A02);
denial of service via read caps and timeout cleanup (CWE-400/CWE-772, A04);
elevation via capability opt-in and no config backfill (CWE-862, A01).

## Binary identity

- Artifact: the locally built `walsy-system1` (darwin/arm64, `CGO_ENABLED=0`).
  The sha256 and size are recorded in the repo-root `walsy-system1.digest.json`;
  the full digest is kept there and not reproduced in this map.
- Build metadata carries no `vcs.modified=true`: the artifact is built with `-buildvcs=false`, so there are no `vcs.*` lines to report.
- No live SO call: this map is static evidence only.

| ID | Area | Static finding |
| --- | --- | --- |
| 20 | Supervising process | no `KeepAlive+RunAtLoad` launch agent; runs inside the MCP process via `-dashboard-listen` |
| 21 | Config parsing | `so_mode` must be set (`WALSY_SO_MODE` or config); unset or invalid is a startup refusal (exit 2), not a silent advisory default |
| 22 | Mach-O constants | crypto/internal/fips140/aes.sbox0 at 0x1009114a0 (sbox1 at 0x1009115a0) lives in __DATA,__noptrdata |
| 23 | Procedures | procedures are pclntab names only; Go names recovered from __gopclntab |

## Decision path (single surviving diagram)

```text
[transport: stdio|unix|http|dashboard]
        │
        ▼
   decodeFrame
        │
        ├─ ADVISORY ─ upstream (byte-for-byte, fail-open)
        │
        └─ ENFORCING ─ SO endpoint ─ upstream or -32001
```

Advisory is an explicitly configured mode; a denied, low-confidence or unreachable
oracle never blocks the client (the frame is relayed). Enforcing is explicit
opt-in only, and there an SO outage does block `tools/call` with JSON-RPC
`-32001 blocked: so-degraded`.

## Release status

`release.tag` is `0.1.0-fix-9` only. M1 approval is pending: no approval record
exists and the release gate still requires `RELEASE_APPROVAL`. No approval is
claimed by this report.
