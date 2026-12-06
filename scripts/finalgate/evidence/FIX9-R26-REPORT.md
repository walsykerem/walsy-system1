# FIX9 R26 report

Fresh e2e round at `2498222` (`fix9`, tree clean), requested by the user with agent-lsp + grepika + System One coverage. Three read-only auditors in parallel: runtime `ses_db5b319f2ffejVVwmnw8qmg6ym`, static `ses_db5b319f1ffewl0KftB1e9UE3T`, gate/security `ses_db5b319f1ffdGZV4u3xzNI6Ekr`. All three reported `no findings above low`. System One gate attempts returned `401`; fallback reasoning used. No key printed or persisted.

## Runtime e2e

- Live MCP PID 89185 / PPID 88946 untouched; GET-only 8787 `/api/health`, `/api/providers`, `/api/combo`, `/api/logs`, `/ui/logs`, 404, 400, cross-origin all expected; `health=200` after the round.
- Throwaway dashboard/provider/combo/keytest/malformed/cross-origin probes, 500-request load (0 failures), non-loopback refusal, secret-echo scan, stdio `/bin/cat` relay, http/unix transports, busy-port takeover and SIGTERM.
- Full `go test ./...` PASS; targeted unix/socket/stdio, race, dashboard/signal, releasegate shipped-evidence and tampered-binary tests PASS.
- Shipped binary sha matches `walsy-system1.digest.json`; releasegate dummy-key attempt returned `401` as expected.
- Stale throwaway listeners from older rounds (PIDs 3805 `:8792`, 99092 `:8790`, Python mock 77824 `:8791`) were cleaned up by main; live 8787 untouched.
- Not checked: browser click-through, real provider credentials, long-duration soak.

## Static (grepika + agent-lsp)

- HEAD `2498222`, clean tree; `gofmt -l` empty; `go vet ./...` and `go build ./...` clean; `go test ./scripts/...` and `./internal/...` green.
- `decision_items.json` = 58; `internal/app` test funcs = 816; shipped `walsy-system1` sha/size match digest; all 24 finalgate claims/citations resolve; K3 lines 41-44/54-62/69-70 verified; `FINALGATE-R9.txt` `CLAIMTEXT` matches recomputed `62c78e3b...dc45d`; `TestShippedEvidenceSatisfiesGate` passes.
- R18-R25 reports present and consistent with HEAD; transports/providers/combo/logs/registry/dashboard targeted tests green.
- Not checked: live 8787 POST/browser click-through, full `-race ./...`, >200-request soak, Windows targets, live System One scoring, real provider keys.

## Gate/security

- `binaryDigest` hashes `./walsy-system1`; `run()` validates manifest/binary before changelog/approval/System One POST; `approvalOwner` requires `RELEASE_APPROVAL` plus exact tag/digest; `manifestDigest`, `freshEvidence`, `claimTextFingerprint`, `configValueFrom`, finalgate `key()`, verify.sh `mktemp`, redirect refusal verified. No key printed or persisted.
- Scratch repros: matching binary PASS; tampered binary, approval/tag/digest mismatches and stale claim text fail closed before POST.
- Not checked: signature-level approval verification (config-asserted by design), parent-directory/file-ownership and TOCTOU hardening, packages outside releasegate/finalgate.

## Low risks left alone

- Approval config-asserted, not signature-verified; `WALSY_SO_ENDPOINT` operator-controlled; finalgate prints truncated non-200 response body.
- `binaryDigest`/evidence reads lack symlink/FIFO/size hardening; deterministic `rel + ".tmp"`; verify.sh temp remains on stage-5 failure; plaintext provider keys under 0600; whole-file `/api/logs`; recorded finalgate scores are historical.

## Status

R26 clean. One more consecutive fresh clean round (R27) is required.
