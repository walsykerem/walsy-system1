# FIX9 R19 report

Fresh post-R18 round at `97d0e41` (`fix9`, tree clean). Three read-only auditors in parallel: runtime e2e (`ses_db7ee33b4ffe153YocsWO42idE`), grepika+LSP (`ses_db7ee33a8ffeXqqeV0bIYF13IZ`), gate/security (`ses_db7ee3391ffeJKH6E14c0vTMex`). Subagent dispatch gated `go` `0.9474893984212944`. All three reported `no findings above low`. No code or evidence change was needed; this commit records the clean round.

## Runtime e2e

- Repo clean at `97d0e41`; throwaway built with `CGO_ENABLED=0 go build -o /private/var/folders/_h/qvftqp9j125dppqpdv8kyb8m0000gn/T/opencode/r19/bin/walsy-r19 ./cmd/walsy-system1`.
- Live 8787, GET only: `/api/health`, `/api/providers`, `/api/combo`, `/api/logs`, `/ui/logs` 200; `/health` 404; cross-origin GET `/api/health` 400. PID 77623 / PPID 88946 untouched.
- Throwaway 8790-8799: three-instance MCP takeover with a sequential single holder; stdio `/bin/cat` child plus dashboard 200, SIGTERM ended dashboard and child; `tools`, `http`, `unix` dashboards 200; non-loopback listens refused (`too many colons in address`, `http listen host must be loopback`).
- Mutating POSTs only on throwaways: prompts add 200 and listed; logs clear 200; keytest configured `WINNER clef`; combo save chain `Evren System One/clef -> OpenRouter/typesafe/jev-1.14 -> Nace Drex/nace-ai/drex-v2.0`, run winner `Evren System One/clef`, detail `key accepted`; release false 200; malformed 400; cross-origin 400; `secret_echo_hits=0`.
- System One: direct `clef` 200, confidence `0.9464814336291136`; relay via `evren/Cloudflare/clef` 200, `routed_model=Cloudflare/clef`, same confidence.
- Targeted tests: `CGO_ENABLED=0 go test ./internal/app -run '^(TestMCPDashboardComesUpWithTheTransport|TestMCPDashboardTakesOverBusyPort|TestMCPDashboardReportsChosenFreePort|TestDashboardDoesNotSwallowSignalForOtherTransports|TestSimGapUIDashboardBindsLoopbackOnly)$' -count=1` -> `ok 1.870s`; `-count=20` -> `ok 6.128s`; `-race` takeover/signal -> `ok 2.959s`.

Not checked: live POSTs (forbidden), forced combo failover past successful step 1, `release=true` outbound SO path, sustained load, full UI form paths, clean non-loopback bind error instead of composed-address rejection.

## grepika + LSP

- 24 finalgate claims, `CLAIMTEXT 49ddb0bd...fd078` in `scripts/finalgate/evidence/FINALGATE-R9.txt:4`, K12 `816` and digest `472c0247...aee2`, K15/K16 shapes and all cited spans match the tree.
- `scripts/releasegate/main.go:151-249,346-448,450-625`, the R18 diff and its two new pin tests checked; whole-repo LSP diagnostics over 21 files, no severity-1.
- `docs/RAPOR.md`, `docs/SURFACES.md`, `docs/VERIFY.md`, `CHANGELOG.md` paths/counts/digests consistent.
- Low only, left alone: `internal/app/decision_bridge.go:135-142` unused `pinIdentity` (LSP `unusedfunc`, declaration-only refs).

## Gate/security

- R18 fixes verified: `scripts/finalgate/main.go:73-82` uses `app.ReadStateFile` (`internal/app/state.go:131-170` rejects symlink, non-regular, non-0600, oversize); `TestGapScriptKeyRejectsUnsafeFile` and `TestK12ClaimQuotesLiveTestCount` PASS; `scripts/verify.sh:69-75` uses `mktemp` + `rm -f`, `trap 'echo "EXIT=$?"' EXIT` intact, `bash -n` clean.
- `scripts/releasegate/main.go` CLAIMTEXT/freshness/approval binding, fail-closed behavior of finalgate/recondigest/relay56/asciiscan, and dashboard guards checked. `CGO_ENABLED=0 go test ./... -count=1` and `go vet ./...` -> `EXIT=0`.
- Three earlier research leads re-audited low: approval config-asserted and not signature-verified (`scripts/releasegate/main.go:73,555`), SO failover clears on later success (`internal/app/gate.go:133,157-177`), prefix-cache counters docs-only.
- Extra low/opt-in, left alone: `scripts/releasegate/main.go:489` accepts arbitrary `WALSY_SO_ENDPOINT` and sends `x-api-key` without `internal/app/gate.go:54-74` URL checks.

## Skipped / not verified

- Browser click-through unavailable (`relay answered 401: Missing or invalid browse relay token`).
- Stage 9 release path remains opt-in (`WALSY_VERIFY_RELEASE=1`, approval metadata, provider key).
- Static auditors did not run the full e2e suite; the runtime auditor did not run the release path or sustained load. A second consecutive fresh clean round is still required.
