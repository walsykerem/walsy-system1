# walsy-system1 — static map; mode is operator-selected (unset refuses startup)

Scope: read-only. One binary artifact plus its Go source tree. Static evidence only;
No live SO call was made while producing this report.

## Binary identity

- Artifact: the CI linux fixture, an ELF `linux/amd64` build (`CGO_ENABLED=0`, `go1.26.5 linux/amd64 trimpath`, `-buildvcs=false`). Its sha256 `fb23ca806ac3e72f8083e352d9f6f4b67c514aa84cd3bf7ebe070c0feaee9eac` and size (14537358 bytes) are recorded in the sibling `walsy-system1.digest.json`; the full digest is kept there and not reproduced in this map.
- Build metadata carries no `vcs.modified=true`: the fixture is built with `-buildvcs=false`, so there are no `vcs.*` lines to report.

| ID | Area | Static finding |
| --- | --- | --- |
| 20 | Supervising process | no `KeepAlive+RunAtLoad` launch agent; runs inside the MCP process via `-dashboard-listen` |
| 21 | Config parsing | `so_mode` must be set (`WALSY_SO_MODE` or config); unset or invalid is a startup refusal (exit 2), not a silent advisory default |
| 22 | Build identity | the fixture is a static ELF image; its own digest file carries the sections and hash |
| 23 | Procedures | procedures are pclntab names only; Go names recovered from the Go metadata tables |

## Decision path (single surviving diagram)

```text
[transport: stdio|unix|http|dashboard|tools]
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
