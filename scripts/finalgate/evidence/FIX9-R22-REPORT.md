# FIX9 R22 report

Fresh post-push round at `b1c5053` (`fix9`, tree clean). Three read-only auditors in parallel: runtime e2e `ses_db69f94abffe6hM9dqBDt0dPrq`, static grepika/LSP `ses_db69f578bffeHpqPiHBkiiluPx`, gate/security `ses_db69f2e05ffet3AncOTJxT3KJW`. All three reported `no findings above low`. Together with R21 this gives the two consecutive fresh clean rounds required before a final verdict. No code or evidence change was needed; this commit records the round.

System One endpoint was unreachable throughout this sequence (`HTTP=000`, curl `RC=28`). Per AGENTS.md fallback reasoning is used and stated: the same three-way read-only split as R19/R20/R21, docs-only commit, reversible branch push.

## Runtime e2e

- Live MCP PID 77623 / PPID 88946 untouched; GET-only `/api/health`, `/api/providers`, `/api/combo`, `/api/logs`, `/ui/logs` 200; `/health` 404; cross-origin GET 400.
- Throwaway 8792/8793: duplicate dashboard takeover, SIGTERM close, non-loopback refusal, provider/combo/keytest, malformed/cross-origin handling, 150-request load with no 5xx or secret echo.
- Scratch releasegate: tampered binary rejected before any System One POST, matching binary accepted by local mock, unset/empty/mismatched approval fail closed.
- Targeted Go tests for dashboard/transport/provider/combo/logs/MCP and scripts/releasegate/finalgate passed.
- Not rerun: full `go test ./... -race` (R20 evidence records a full race pass), live POST/mutation on 8787, Windows targets, load beyond 150 requests, real System One endpoint.

## Static

- HEAD `b1c5053`, clean tree; finalgate tests (`TestAllClaimsResolve`, `TestClaimsNameOnlyExistingTests`, K12 live-count) pass.
- `decision_items.json` = 58 with valid sha256 signature; `internal/app` test count 816; shipped `walsy-system1` sha matches `walsy-system1.digest.json`.
- Releasegate tests including `TestRunRejectsBinaryThatDiffersFromManifest` pass; `gofmt`/`go vet ./...` clean; R20/R21 report digest and binary claims match current tree.

## Gate/security

- `scripts/releasegate/main.go:437-444` `binaryDigest` hashes actual `./walsy-system1`; `run()` compares to manifest before changelog/approval/System One POST. Tampered binary -> `release binary sha256 ... != manifest ...` with zero outbound requests; matching binary -> `release gate: PASS` on local mock.
- `approvalOwner` `scripts/releasegate/main.go:576-592` requires `RELEASE_APPROVAL == m1_approval_owner`, exact config tag and digest; stale digest rejected pre-POST.
- `manifestDigest` `:419-433`; `freshEvidence` `:346-397` validates 816 app test functions and digest; config/key reads via `app.ReadStateFile` (`internal/app/state.go:131-170`); `scripts/verify.sh:71` uses `mktemp ...XXXXXX` and removes the recon report. No API key printed or persisted.

## Low risks left alone

- `binaryDigest` uses `os.ReadFile` without symlink/FIFO/size hardening: local opt-in gate, sha must still match manifest and approval config.
- Approval remains config-asserted, not signature-verified (`scripts/releasegate/main.go:574` `shortcut:`).
- `internal/app/build.go:364` uses deterministic `rel + ".tmp"` for local builds.
- `/api/logs` large payload (~29k rows), keytest `INVALID KEY` in throwaway environment, empty `build_sha` from `-buildvcs=false`.

## Status

R21 and R22 are two consecutive fresh clean e2e rounds. Final verdict: fix9 quality loop complete for the audited scope. No shipped binary, digest JSON or evidence file changed by this round.
