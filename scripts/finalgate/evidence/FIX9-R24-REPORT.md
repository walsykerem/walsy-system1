# FIX9 R24 report

Fresh e2e round at `73d261e` (`fix9`, tree clean), requested by the user with agent-lsp + grepika + System One coverage. Three read-only auditors in parallel: runtime `ses_db5e1222cffeJqvsPYfxO75Uz9`, static `ses_db5f8beffeE2SYPU4Q7iqTwn`, gate/security `ses_db5e0d133ffeE1QbO9rmlYmk94`. Runtime and gate/security reported `no findings above low`; static reported one above-low finding.

System One fix and push gates were attempted once and returned `401`; fallback reasoning used, as in R23. No key was printed or persisted.

## Finding fixed (ABOVE LOW)

- `scripts/finalgate/main.go:40` (K3) claimed `internal/app/registry_decisions_test.go` pointed the endpoint at `127.0.0.1:1` and still got reason `registry-local`. The file has no such literal: `TestRegistryItemAdmissionTable` uses an `httptest` server (`internal/app/registry_decisions_test.go:54-62`), and the gate=false `tools.pick` row asserts `registry-local` with zero model calls (`internal/app/registry_decisions_test.go:69-70`); `TestDecisionRegistry` asserts `tools.pick` loads with `Gate false` (`internal/app/registry_decisions_test.go:41-44`). `finalgate` resolved the claim because `citations()` checks path/identifier overlap, not claim literals.
- Fix: K3 now cites the three real line ranges and names the `httptest` endpoint instead of the nonexistent literal. No behavior or evidence-file change.
- Verified: `go test ./scripts/finalgate -count=1` PASS (includes `TestAllClaimsResolve`), `go test ./internal/app -run 'TestDecisionRegistry|TestRegistryItemAdmissionTable' -count=1` PASS, `gofmt -l scripts/finalgate/main.go` empty, `git diff --check` clean.

## Runtime e2e

- Live MCP PID 77623 / PPID 88946 untouched; dashboard GET-only 200/404/400, no secret echo.
- Throwaway 8795 providers/combo/keytest/malformed/cross-origin, duplicate busy-port takeover, stdio `/bin/cat` relay, non-loopback refusal, 1000-request load all 200.
- Scratch releasegate: tampered binary rejected before any outbound POST; matching binary accepted by local mock; unset/empty/mismatched approval fail closed.
- `go test ./internal/app` (127.45s), targeted race tests, `go test ./scripts/...`, `gofmt -l`, `go vet`, digest match all green.
- Not checked: live POST on 8787, >200-request soak, full `go test -race ./...`, live System One endpoint.

## Static (grepika + agent-lsp)

- HEAD `73d261e`; `decision_items.json` = 58, `internal/app` test funcs = 816, shipped `walsy-system1` sha `472c0247...` matches `walsy-system1.digest.json`; K1-K24 citations and mechanisms match the tree; R18-R23 reports/CHANGELOG consistent.
- `go vet ./internal/app` clean; `safe-anything` medium+ hits are test/report fixture false positives.
- Not checked: full `go test ./...` rerun (R23 recorded green), live runtime/browser, Windows targets, >200-request soak.

## Gate/security

- `binaryDigest` hashes `./walsy-system1` and matches the manifest before changelog/approval/System One POST; `approvalOwner` requires `RELEASE_APPROVAL` plus exact tag/digest; `manifestDigest`, `freshEvidence`, `configValueFrom`, finalgate `key()`, verify.sh `mktemp` handling, redirect refusal verified. No API key printed or persisted.
- Not checked: live 8787 POST, full `go test -race ./...`, >200-request soak, non-loopback bind, System One claim calls.

## Low risks left alone

- `binaryDigest` `os.ReadFile` without symlink/FIFO/size hardening; config-asserted (not signature-verified) approval; operator-controlled `WALSY_SO_ENDPOINT`; deterministic `rel + ".tmp"`; `verify.sh` temp remains on stage-5 failure.
- Whole-file `/api/logs`, provider keys plaintext at rest under 0600, `internal/app/build.go` deterministic `.tmp`.

## Status

R24 had one above-low finding, fixed in this commit. Two fresh consecutive clean rounds (R25, R26) are still required.
