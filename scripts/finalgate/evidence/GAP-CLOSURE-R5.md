# GAP CLOSURE — branch 0.1.0-fix-5 (base 9bc4103)

Line numbers below point at the current tree (`internal/app/`, commit 5c6bd40):
the round-5 branch itself is not in this repository's history, so the original
line numbers could not be reproduced. Claim scores are the ones recorded in
`FINALGATE-R5.txt`.

The five gaps documented at the end of round 4 (G1–G5) were re-decided by a
System One severity table (m13749) that asked, per gap, MUST vs SHOULD vs
not-a-gap. Every verdict came back below 0.8 (weak) and was retried once under a
tighter state; the labels were stable across the two passes, so the decision was
taken on them with the weakness stated here.

| gap | SO severity verdict (weak, retried once) | decision | closure |
|-----|------------------------------------------|----------|---------|
| G1 model generic-no passes a tool call through | not-a-gap 0.248 / should | close as by design | K22 |
| G2 retry budget refills without bound | should 0.544 | fix | K20 |
| G3 `samePath` mixed read/write | must 0.563 | fix | K18 |
| G4 destructive shell command not judged | must 0.537 | fix | K19 |
| G5 three unbounded inputs | should 0.422 / low | fix | K21,K23,K24 |

## What changed

- **G3** `internal/app/write_guard.go:75` `samePath` is now directional in the mixed case: a
  pathed read (`/repo/sub/a.go`) still licenses the same file named bare
  (`a.go`), but a bare read never licenses a pathed write. Test
  `TestWriteGuardBareReadDoesNotLicensePathedWrite`; the earlier
  `TestWriteGuardMatchesRelativeToAbsolute` still passes. Claim K18 0.8286.
- **G4** `internal/app/diff_guard.go:45` `destructiveCommand` matches `rm -rf`, `mkfs`,
  `dd of=`, `shred`, `truncate -s 0` only on a command tool
  (`argsDestructiveCheck` :120, `argsGuardCheck` :129), so an ordinary write whose
  body merely mentions `rm` is not refused; the refusal is read back live from
  the audit log (`TRANSCRIPT.txt:20-21`, reason `diff-dangerous-command`). Test
  `TestArgsDestructiveCheck`. Claim K19 0.8211.
- **G2** `internal/app/router_policy.go:156` `routerMaxRefills = 8`; `routerBudgetReset`
  (:161) stops refilling once the counter reaches it, so looping `initialize`
  cannot refill forever. Test `TestRouterBudgetRefillsAreBounded`. Claim K20 0.8798.
- **G5** `internal/app/transport_unix.go:124` `unixMaxConns = 64` bounds concurrent served
  connections (semaphore :130, `TestServeUnixConcurrencyCap`); `internal/app/decision_bridge.go:1169`
  `maxStdioFrame` bounds one stdin frame via `readFrame` (:1177) returning
  `errFrameTooLarge` (:1173, `TestToolsServerRejectsOversizedFrame`); `internal/app/transport_http.go:196`
  `requestID` echoes the caller's id on an upstream failure instead of `id:null`
  (`TestRequestIDReadsFrameID`, `TestProxyHTTPFailureEchoesID`). Claims K21
  0.8404, K23 0.8106, K24 0.8916.
- **G1** left as designed behaviour: the model's generic `no` still forwards
  (`TRANSCRIPT.txt:22`), and only deterministic refusals block (unread-write,
  diff-secret, diff-dangerous-command, budget). The model is advisory and never
  the sole gate. Claim K22 0.8494.

The gaps list is gone: `scripts/finalgate/main.go` now carries the 24 claim
entries and no gaps. All 24 claims are `done`
at ≥0.8; see `FINALGATE-R5.txt` (AGGREGATE 0.8600 over 24, min 0.8106,
VERDICT COMPLETE 24/24) and `K12.txt` (the shipped verify.sh transcript: stage 9
prints `SKIP 9/10` because the release gate was not opted in, stage 10 prints
`PASS 9/10, skipped: 9` and the script ends `EXIT=0`).
