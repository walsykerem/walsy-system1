# FIX9 R13 report

Round 1 of the requested clean-round loop. Three read-only auditors ran in
parallel (purpose/runtime, code+LSP, security/tests) with grepika, agent-lsp
and System One gates. Purpose/runtime found no finding above low: local 127
dashboard returned 200, Cloudflare/clef key test returned `WINNER`, combo won
on round 1, and the live System One endpoint returned 200. Security/tests
found two MEDIUM defects; both are fixed here.

## Findings and fixes

- MEDIUM — releasegate read `~/.walsy-system1/config.txt` with plain
  `os.ReadFile` at `scripts/releasegate/main.go:617-628`, while
  `internal/app/state.go:131-168` `readStateFile` rejects symlinks, non-regular
  files, non-`0600` modes and oversize files. Releasegate feeds that file to
  `x-api-key` and approval metadata. Fix: exported thin `app.ReadStateFile`
  wrapper at `internal/app/state.go:171` and routed `configValueFrom` through
  it. `TestConfigValueFromRejectsUnsafeFile` pins `0600`, `0644`, symlink and
  oversize behavior.
- MEDIUM — `freshEvidence` compared test count and digest only when those
  lines existed, and `scripts/finalgate/evidence/FINALGATE-R9.txt` had neither;
  a stale verdict could unlock a changed tree. Fix: added `app test functions:
  815` and `lrecon digest:
  ec61e157f4f62399db331429af784827963a106bd02e02a2a61a472387a30a9d` anchors,
  required both in `evidenceAnchors`, and added
  `TestFinalgateEvidenceFreshness`.

## Verification

- `go vet ./scripts/releasegate ./internal/app`: clean.
- `gofmt -w` on changed Go files and `git diff --check`: clean.
- `go test ./scripts/releasegate -count=1`: `ok`.
- `CGO_ENABLED=0 go test ./... -count=1`: all packages `ok` (`internal/app`
  237.016s, `scripts` 128.549s, `releasegate` 2.262s).
- `agent-lsp get_diagnostics` on changed Go files: empty.

## Gate status

System One loop gate `continue` confidence `0.9724108340753563`; push gate
`go` confidence `0.985308346851046`. This is not a final release verdict. Two
fresh rounds with no MEDIUM+ finding are still required.
