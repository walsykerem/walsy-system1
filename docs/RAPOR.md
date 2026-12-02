# walsy-system1 — static map; mode is operator-selected (unset refuses startup)

Scope: read-only. One binary artifact plus its Go source tree. Static evidence only;
No live SO call was made while producing this report.

## Binary identity

- Artifact: `walsy-system1` (darwin/arm64, `CGO_ENABLED=0`). The sha256 and size are recorded in the repo-root `walsy-system1.digest.json`; the full digest is kept there and not reproduced in this map.
- Build metadata carries no `vcs.modified=true`: the artifact is built with `-buildvcs=false`, so there are no `vcs.*` lines to report.

| ID | Area | Static finding |
| --- | --- | --- |
| 20 | Supervising process | no `KeepAlive+RunAtLoad` launch agent; runs inside the MCP process via `-dashboard-listen` |
| 21 | Config parsing | `so_mode` must be set (`WALSY_SO_MODE` or config); unset or invalid is a startup refusal (exit 2), not a silent advisory default |
| 22 | Mach-O constants | aes_sbox at 0x8b54a0 lives in __DATA,__noptrdata |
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

Default mode, once chosen, is advisory: a denied, low-confidence or unreachable
oracle never blocks the client (the frame is relayed). Enforcing is explicit
opt-in only, and there an SO outage does block `tools/call` with JSON-RPC
`-32001 blocked: so-degraded`.

## Release status

`release.tag` is `0.1.0-fix-9` only. M1 approval is pending: no approval record
exists and the release gate still requires `RELEASE_APPROVAL`. No approval is
claimed by this report.
