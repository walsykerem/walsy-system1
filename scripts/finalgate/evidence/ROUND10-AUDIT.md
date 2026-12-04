# Round 10 e2e audit report

User request: continue `fix8` with grepika-only e2e rounds; cover MCP local link/port, providers/combo/logs, prompts/platforms/routing, smart router automatic operation, decision path, model support, cache hit, guard/transport/receipt, docs/evidence/release parity. Each round must include general per-unit simulation tests. Commit only after the round is reported; no new round before commit+report.

## Scope

- `/Users/keremurhan/walsy-system1-fresh/internal/app/main.go`
- `/Users/keremurhan/walsy-system1-fresh/internal/app/bootstrap.go`
- `/Users/keremurhan/walsy-system1-fresh/internal/app/dashboard.go`
- `/Users/keremurhan/walsy-system1-fresh/internal/app/router_policy.go`
- `/Users/keremurhan/walsy-system1-fresh/internal/app/decision_bridge.go`
- `/Users/keremurhan/walsy-system1-fresh/internal/app/mcp_tools.go`
- `/Users/keremurhan/walsy-system1-fresh/internal/app/cache.go`
- `/Users/keremurhan/walsy-system1-fresh/internal/app/diff_guard.go`
- `/Users/keremurhan/walsy-system1-fresh/internal/app/final_audit.go`
- `/Users/keremurhan/walsy-system1-fresh/internal/app/transport_unix.go`
- `/Users/keremurhan/walsy-system1-fresh/internal/app/transport_stdio.go`
- `/Users/keremurhan/walsy-system1-fresh/internal/app/receipt.go`
- `/Users/keremurhan/walsy-system1-fresh/internal/app/combo.go`
- `/Users/keremurhan/walsy-system1-fresh/internal/app/logs.go`
- `/Users/keremurhan/walsy-system1-fresh/internal/app/state.go`
- `/Users/keremurhan/walsy-system1-fresh/internal/app/ui.go`
- `/Users/keremurhan/walsy-system1-fresh/scripts/finalgate/main.go`
- `/Users/keremurhan/walsy-system1-fresh/scripts/finalgate/evidence/K12.txt`
- `/Users/keremurhan/walsy-system1-fresh/scripts/releasegate/main.go`
- `/Users/keremurhan/walsy-system1-fresh/scripts/relay56/TRANSCRIPT.txt`
- `/Users/keremurhan/walsy-system1-fresh/scripts/verify.sh`
- `/Users/keremurhan/walsy-system1-fresh/docs/VERIFY.md`
- `/Users/keremurhan/walsy-system1-fresh/docs/RAPOR.md`
- `/Users/keremurhan/walsy-system1-fresh/README.md`
- `/Users/keremurhan/walsy-system1-fresh/walsy-system1.digest.json`

## Findings and approved fixes

1. Dashboard companion signal handler hijacked process-wide SIGTERM for all transports. Fixed by passing a caller-owned context into `startDashboardWithMCP` and installing signal handling only for stdio. Gate `846b0998-9de2-45f4-8c15-e3cd1aae2989`: scope go 0.8697449063207532, destructive go 0.9837505824436381, fix 0.9751366982936283, test 0.9404798121080715.
2. Refused writes primed the guard path because `d.guard.check` ran before args/diff/router refusals. Fixed by running the guard check only after all refusals pass. Gate `7b025ed3-dbce-4ab4-b722-d4fcec6f1132`: scope go 0.8536705571887535, fix 0.9917961414842653.
3. Replay cache ignored the decision pin generation and replayed under raw params. Fixed by keying replay on `(id, generation, params)` for `system1_decide`. Earlier mirror-store change was reverted after `TestFix4_19ToolsCallReplayIsIdempotent` failed; gates `366cf08b-f474-4f82-baec-4af291048a7e` cache_all 0.9230676159633515, mirror_store 0.03846619201832428, and `b505e343-3b82-4d51-9665-09cfb6878534` scope go 0.988976131578386, destructive go 0.9843682224214227.
4. Unix transport armed a shared write deadline at accept, dropping replies after 30s. Fixed with `SetReadDeadline`; gate `c690f18f-144c-400f-a87e-b99502b34e3c` H1 fix 0.9768052763527342.
5. stdio relay hung on upstream EOF while client stdin stayed open. Fixed with a non-blocking done check and a regression test; same gate H2 fix 0.9297103071984134.
6. Documented Windows build targets did not compile because of unix-only syscalls. Windows targets removed from `build.go`, README and tests; same gate H3 drop_windows 0.9427336035961504.
7. Receipt append re-read/re-verified the whole chain. Fixed with a `diskInfo` stamp cache and an external-append regression test; same gate H4 fix 0.8734989560130535.
8. Evidence citations and counts were stale after the code fixes. K12 claim moved 759 to 763; gate `c2f12921-bd49-4b1b-a255-dad9e1a7a55c` regenerate 0.9872233581805576, safe go 0.9522583300951382. K19/K23 line citations and manifest digest were corrected; gate `dc98104b-183f-4041-b273-422b49cddaad` fix_citation 0.977683937503832, safe go 0.9607124786448809.
9. Shipped binary re-pinned to `7e720d4b2cc95e302bc386870af637b3ffd96b92dfe5d396554e062ae42712f7`, size 13963666, `pclntab:11308`, `aes_sbox 0x8bd4a0`. Relay transcript regenerated: 28 PASS, 0 FAIL, RELAY-OK.

## Simulation tests added or corrected

- `TestDashboardDoesNotSwallowSignalForOtherTransports`
- `TestReplayCacheableMirrorsDecisionStoreGuard` (later removed with the mirror-store approach)
- `TestGrdRefusedWriteDoesNotPrimeGuard`
- `TestSimGapTransportUnixConnDeadlineArmed`
- `TestRelayStdioReturnsOnUpstreamEOF`
- `TestResolveBuildTarget` Windows rejection rows
- `TestAppendReceiptDetectsExternalAppend`
- `TestFix4_19ToolsCallReplayIsIdempotent` remains the idempotency guard

Current app test-function count: 763.

## Verification

- Targeted tests after each fix passed.
- Full `CGO_ENABLED=0 go test -count=1 ./internal/app ./scripts` passed after the replay correction.
- `CGO_ENABLED=0 go vet ./internal/app ./scripts/finalgate ./scripts/releasegate` clean.
- `CGO_ENABLED=1 go test -race -count=1 -timeout 25m ./internal/app` passed earlier with 760 PASS lines.
- Final `verify.sh` after K23 citation corrections: pending at report write time. Result will be recorded in K12 evidence before commit.

## Blocker

The four fresh `9router/subagent` rounds launched before this report all returned BLOCKED because the grepika MCP toolset was absent in their sessions. No fallback reads were performed and no audit verdict was issued. Grepika has since been restarted and `tools.grepika.add_workspace` succeeded: 289 files, indexed. These four blocked rounds are not counted as clean.

## Status

Current round is a fix-and-evidence round, not yet a clean audit round. No commit or push until verification is green and this report is committed. Next round starts only after commit, with fresh grepika-enabled subagents and general per-unit simulation tests.
