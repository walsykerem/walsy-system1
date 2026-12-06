# FIX9 R23 report

Fresh e2e round at `8c06669` (`fix9`, tree clean), requested by the user with agent-lsp + grepika + System One coverage. Three read-only auditors in parallel: runtime `ses_db5f59781ffegL2XfPyaYYm8pf`, static `ses_db5f56a68ffe2sIByVPVyPL7wf`, gate/security `ses_db5f54069ffeD2DVWOXjn0ud7F`. All three reported `no findings above low`. No code fix is needed; R24 is required for the two-consecutive-clean-round condition.

System One subagent gate before dispatch timed out (`RC=28`); fallback reasoning used, as recorded in the dispatch prompts. Auditors attempted one System One gate with a dummy key and got `401` (expected); real endpoint calls remain gated by valid approval/key.

## Runtime e2e

- Live MCP PID 77623 / PPID 88946 untouched; GET-only `/api/health`, `/api/providers`, `/api/combo`, `/api/logs`, `/ui/logs` 200; `/health` 404; cross-origin GET 400.
- Throwaway 8790-8795: dashboard/provider/combo/keytest flows, malformed/cross-origin/non-loopback handling, 200-request load with no 5xx or secret echo; unix/http/stdio transports; duplicate dashboard takeover and SIGTERM.
- Scratch releasegate: tampered binary rejected before any System One POST, matching binary accepted by local mock, unset/empty/mismatched approval fail closed.
- `go test ./...`, targeted race tests, releasegate/finalgate tests passed.
- Not rerun: live POST on 8787, >200-request soak, full `go test -race ./...`.

## Static (grepika + agent-lsp)

- HEAD `8c06669`, clean tree; `gofmt -l` empty; `go vet ./...` clean.
- `decision_items.json` = 58; `internal/app` test funcs = 816; shipped `walsy-system1` sha256 matches `walsy-system1.digest.json` (`472c0247...`).
- `go test ./internal/app/` passed (110.187s); finalgate and releasegate tests passed; finalgate claim citations resolve.
- Audited dashboard start/takeover, transports, providers/combo, logs, registry/decision items, finalgate/releasegate code and tests, R18-R22 report/CHANGELOG drift. `safe-anything` medium+ scan produced only test/report fixture false positives.

## Gate/security

- `binaryDigest`, `manifestDigest`, `approvalOwner`, `freshEvidence`, `configValueFrom`, finalgate `key()`, verify.sh temp handling and redirect refusal verified; no key printed or persisted.

## Low risks left alone

- `binaryDigest` `os.ReadFile` no symlink/FIFO/size hardening (local opt-in gate).
- Approval config-asserted, not signature-verified.
- Provider keys plaintext at rest under 0600 files.
- `WALSY_SO_ENDPOINT` operator-controlled; `internal/app/build.go` deterministic `rel + ".tmp"`.
- `scripts/verify.sh` stage 3 writes `./walsy-system1`; run it only in a scratch copy when the tree must stay clean.

## Status

R23 clean. One more consecutive fresh clean round (R24) is required.
