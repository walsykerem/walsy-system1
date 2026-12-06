# FIX9 R29 report (2026-12-06)

Scope: close the three MEDIUM findings from the R29 audit and preserve one evidence-backed commit for all 29 user-reported major findings (22 + 7). No release action: M1 approval is still pending.

## Fixes

- `scripts/releasegate/main.go:427-431`: `countAppTests` errors now fail closed. Regression: `TestFinalgateEvidenceUnreadableTreeFailsClosed` in `scripts/releasegate/main_test.go`.
- `internal/app/receipt.go:959-971`: `readBoundedReceiptLine` streams a receipt line and rejects it past `maxReceiptLineBytes` before `ReadBytes` can buffer it. Used by both verification loops. Regression: `TestReceiptFix9BoundedLineReaderRejectsOversize` in `internal/app/receipt_fix9_test.go`.
- `internal/app/receipt.go:920-947`: `receiptSegment.ArchiveIndex` carries the collision suffix written by `writeReceiptRotationMarker`; recovery resolves the exact `.archive` name and verifies it before rewriting the live segment. Regression: `TestReceiptFix9RotationRecoversCollidedArchive` in `internal/app/receipt_fix9_test.go`.

## Evidence

Fresh full verify transcript installed as `scripts/finalgate/evidence/K12.txt` from `WALSY_VERIFY_LRECON=1 LRECON_SHA256=ab31a21a3d94619eb34dbd8bb60f3013bf8ee072ef5f1ac9ce68225435281219 ./scripts/verify.sh`:

- `PASS 9/10, skipped: 9`
- `EXIT=0` (transcript copy omits only the wrapper's `OUTER_EXIT=0`)
- `app test functions: 845`, all packages green under `== 4/10 go test -race ==`
- `lrecon digest: 0d203c790065b41e97bf18b0e4f48477428a7799586833e533b9982c67748abd`, `lrecon kind: macho`, digest matches manifest
- `ascii clean: 289 files`
- `internal/app/decision_items.json: OK`
- Stage 9: `SKIP 9/10: set WALSY_VERIFY_RELEASE=1 ... (M1 approval is pending)`; no release gate was run.

Rebuilt and re-pinned artifacts:

- `walsy-system1.digest.json`: `file_sha256 0d203c790065b41e97bf18b0e4f48477428a7799586833e533b9982c67748abd`, size `14070706`, `pclntab:11379`, `aes_sbox` at `0x8d14c0` unchanged.
- `docs/VERIFY.md:30`: digest/size/pclntab updated.
- `scripts/finalgate/main.go:59-60`: K12/K13 claims updated to 845 tests and the new digest.
- `scripts/relay56/TRANSCRIPT.txt`: fresh run, test binary `840b1c4e6437d76fe4a7f0d9ae3fd14958afa2a382347be58d0f533255f1967e`, shipped binary `0d203c790065b41e97bf18b0e4f48477428a7799586833e533b9982c67748abd`, ends `RELAY-OK`.

Targeted check: `CGO_ENABLED=0 go test ./scripts/releasegate ./scripts/finalgate -count=1` → both `ok`.

## System One approvals

Three high-confidence `choice=go` verdicts, model `clef`; key read from local config into a shell variable only, never printed or persisted:

- commit: `0.9343260879455095`, id `ebafa144-652e-4d5f-a61f-1eed8d1ba4a8` (bundled gate, question `approve_commit`).
- push: `0.9734522250912283`, id `206a3d1e-df8d-47c8-b4e2-7e3793ddae8d` (`push_feature_branch`).
- claim after push: `0.9518928942111478`, id `a73205e8-1c12-4036-a925-5c29371e6693` (`claim_after_push`).

The bundled gate also returned `approve_push=0.4213` and `approve_claim=0.6444`; both were below `0.8` and were not counted. Separate gates supplied the required approvals.

## Live instance

`/Users/keremurhan/walsy-system1/walsy-system1 -transport tools -dashboard-listen 8787` PID `89185` stayed alive; `GET /` returned `200`. No POST, no kill, no restart, no install. Throwaway work used only scratch paths.

## Limits

- M1 release approval pending; stage 9 remains SKIP. No release, merge, tag, or deploy was performed.
- R30/R31 fresh clean e2e audit rounds are still required after the push; R29 itself had findings and does not count as a clean round.
- Auditors are read-only: no commit, push, install, or edits outside scratch files.
