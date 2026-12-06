# FIX9 R27 report

Fresh e2e round at `6348b8c` (`fix9`, tree clean), requested by the user with agent-lsp + grepika + System One coverage. Three read-only auditors in parallel: runtime `ses_db5846a73ffeW0D4oJsvyQdl4f`, static `ses_db5846a73ffd29reDMS9etLIIE`, gate/security `ses_db5846a72ffe58H3fj3M0sZ8uT`. All three reported `no findings above low`. System One gate attempts returned `401`; fallback reasoning used. No key printed or persisted.

## Runtime e2e

- Live MCP PID 89185 / PPID 88946 untouched; GET-only 8787 `/api/health`, `/api/providers`, `/api/combo`, `/api/logs`, `/ui/logs`, 404 and cross-origin refusal as expected; `health=200` after the round.
- Throwaway dashboard provider/combo/keytest malformed/cross-origin, busy-port retry, SIGTERM, stdio `/bin/cat` relay, http/unix transports, non-loopback refusal, no secret echo, 2000-request load (0 failures).
- Scratch releasegate: tampered binary rejected before POST; matching binary accepted by local mock; approval fail-closed.
- `go test ./...` PASS; targeted race tests; `gofmt -l` and `go vet` clean; shipped binary sha matches `walsy-system1.digest.json`; `TestShippedEvidenceSatisfiesGate` PASS.
- Stale R27 scratch mocks on 8791/8792 (PIDs 50961/51102) were cleaned by main; live 8787 untouched.
- Not checked: full `go test -race ./...`, live POST on 8787, >2000-request soak, real network-interface non-loopback bind.

## Static (grepika + agent-lsp)

- HEAD `6348b8c`, clean tree; `gofmt -l` empty; `go vet ./scripts/... ./internal/...` clean; `go test ./scripts/...` and `./internal/...` green.
- `decision_items.json` = 58; `internal/app` test funcs = 816; shipped `walsy-system1` SHA matches digest; all 24 finalgate claims/citations resolve; K3 lines 41-44/54-62/69-70 verified; `FINALGATE-R9.txt` `CLAIMTEXT` matches recomputed fingerprint; `TestShippedEvidenceSatisfiesGate` passes; relay transcript 28 PASS / 0 FAIL.
- R18-R26 reports and CHANGELOG entries correspond to commits.
- Not checked: live 8787 POST/browser click-through, full `go test -race ./...`, >200-request soak, real provider keys, live System One scoring, Windows targets.

## Gate/security

- `binaryDigest` hashes `./walsy-system1`; manifest/binary validated before changelog/approval/POST; `approvalOwner` requires `RELEASE_APPROVAL` plus exact tag/digest; `manifestDigest`, `freshEvidence`, `claimTextFingerprint`, `configValueFrom`, finalgate `key()`, verify.sh `mktemp`, redirect refusal verified. No key printed/persisted.
- Scratch repros: matching binary PASS with one POST; tampered binary, approval mismatch and stale claim text fail closed with 0 POSTs.
- Not checked: full `go test ./...`/race in this audit, finalgate live endpoint, redirect-target exfiltration beyond refusal, TOCTOU/file-replacement races, evidence-file symlink hardening.

## Low risks left alone

- Approval config-asserted, not signature-verified; `WALSY_SO_ENDPOINT` operator-controlled; finalgate prints truncated non-200 response body.
- `binaryDigest`/evidence reads lack symlink/FIFO/size hardening; deterministic `rel + ".tmp"`; verify.sh temp remains on stage-5 failure; plaintext provider keys under 0600; whole-file `/api/logs`; recorded finalgate scores are historical.

## Status

R26 and R27 are two consecutive fresh clean rounds with no finding above low. The requested two-round condition is met.
