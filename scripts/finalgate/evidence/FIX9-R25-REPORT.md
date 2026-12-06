# FIX9 R25 report

Fresh e2e round at `9394b99` (`fix9`, tree clean), requested by the user with agent-lsp + grepika + System One coverage. Three read-only auditors in parallel: runtime `ses_db5c9e24fffeIWhz8Grpnj0fUp`, static `ses_db5c9e24effe7qpkrA3SmbX7De`, gate/security `ses_db5c9e24effd7SY5QO19DvzMZB`. All three independently reported the same above-low finding. System One gate attempts returned `401`; fallback reasoning used. No key printed or persisted.

## Finding fixed (ABOVE LOW)

- `scripts/finalgate/evidence/FINALGATE-R9.txt:4` still recorded `CLAIMTEXT 49ddb0bdfe4f496fca75c695380bda62b8830ed769054baa01c170f5a65fd078`, but R24 changed `scripts/finalgate/main.go:40` (K3 claim text). The current claim-text fingerprint is `62c78e3b49b0bc1ec317b984ed14744a019e1374388a3d598ad879ad745dc45d`.
- Repro: `go test ./scripts/releasegate -run TestShippedEvidenceSatisfiesGate -count=1` → `shipped evidence rejected: evidence FINALGATE-R9.txt claim text differs from scripts/finalgate/main.go` (`scripts/releasegate/main_test.go:646`), so the shipped release-gate test was red at `9394b99`.
- Fix: refresh only the `CLAIMTEXT` fingerprint line; scores, counts and verdict remain the historical round-9 record. No claim text or binary changed.
- Verified: `go test ./scripts/releasegate -run TestShippedEvidenceSatisfiesGate -count=1` PASS, `go test ./scripts/finalgate -count=1` PASS, `go test ./scripts/... -count=1` PASS, `git diff --check` clean.

## Runtime e2e

- Live 8787 untouched; GET-only `/api/health`, `/api/providers`, `/api/combo`, `/api/logs`, `/ui/logs`, 404, 400, cross-origin all expected.
- Throwaway 8790-8799: providers/combo/keytest/malformed/cross-origin, 200-request load 0 errors, busy-port retry, SIGTERM, stdio `/bin/cat`, http/unix transports, non-loopback refusal, no secret echo.
- `go test -race ./internal/app` and `./scripts/...` PASS; `go vet ./...`, `gofmt -l`, asciiscan, decision_items signature, shipped binary sha `472c0247...` match digest.
- Not checked: real provider keys, browser click-through (browse offline), full releasegate run (M1 approval pending by design), live System One scoring.

## Static (grepika + agent-lsp)

- HEAD `9394b99`; 58 decision items, 816 app tests, K3 citations `internal/app/registry_decisions_test.go:41-44`, `:54-62`, `:69-70` all match; `gofmt -l` and `go vet ./...` clean.
- Targeted transport/provider/combo/log/registry/dashboard tests green; `go test ./scripts/...` green except the stale-claimtext test above.
- Not checked: live runtime/browser, full `-race ./...`, Windows, >200-request soak.

## Gate/security

- `binaryDigest` hashes `./walsy-system1` and compares before changelog/approval/System One POST; `approvalOwner` requires `RELEASE_APPROVAL` plus exact tag/digest; `manifestDigest`, `freshEvidence`, `configValueFrom`, finalgate `key()`, verify.sh `mktemp`, redirect refusal verified; no key printed/persisted.
- Dummy System One call returned `401`; no real key used.
- Not checked: live 8787 POST, full `go test -race ./...`, non-loopback bind, System One claim calls.

## Low risks left alone

- Config-asserted (not signature-verified) approval; `binaryDigest` and evidence reads without symlink/FIFO/size hardening; operator-controlled `WALSY_SO_ENDPOINT`; deterministic `rel + ".tmp"`; verify.sh temp remains on stage-5 failure.
- Plaintext provider keys under 0600; whole-file `/api/logs`; recorded evidence scores are from the original run.

## Status

R25 had one above-low finding, fixed in this commit. Two fresh consecutive clean rounds (R26, R27) are still required.
