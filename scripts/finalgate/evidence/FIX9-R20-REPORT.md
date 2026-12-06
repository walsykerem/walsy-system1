# FIX9 R20 report
Fresh post-R19 round at `c787c1d` (`fix9`, tree clean). Three read-only auditors in parallel (subagent gate `go` `0.9616051016048397`): runtime e2e `ses_db7c1323affeDK7ezE08ayefW4`, docs/evidence `ses_db7c13237ffeLq342P9fBnHYW6`, gate/security `ses_db7c13235ffeMQcOqcryncO75R`. Runtime and docs reported `no findings above low`; security reported one HIGH finding. Fix gate `go` `0.9611613036351028`.

## HIGH finding: release approval did not bind to shipped binary bytes
`scripts/releasegate/main.go:472-475` only checked that `manifestDigest(root)` was non-empty. `approvalOwner` compared the config digest string to the manifest string, and `freshEvidence` (`scripts/releasegate/main.go:391-394`) compared recorded evidence to the manifest, so nothing hashed `./walsy-system1`.

Scratch repro at `c787c1d`: edit `internal/app/gate.go` `soTimeout = 150 * time.Millisecond` to `151`, rebuild -> sha `1fc0ef06794ba0574ab42c89b89e1de928fab5baef31ad32c6a9bfb600e1119e`, while `walsy-system1.digest.json` still recorded `472c0247d4fc3d0ea4033eee40693d106be8193bb72ddcc2b100ee2da723aee2`. With `HOME` approval set and a local mock System One, `go run ./scripts/releasegate -so-final-complete 0.8` printed `release gate: PASS`, `RC=0`. Second repro changed manifest and finalgate evidence digest lines to `d` x 64 with the original binary: also PASS. Negative controls already failed closed: `EXIT=1` -> `evidence records failed run`; contradictory `PASS 10/10` plus skip line -> `... not add up`; `app test functions: 999` -> `tree has 816`.

Fix: `binaryDigest(root)` hashes `walsy-system1` with `sha256.Sum256` and hex; `run()` compares it to the manifest digest before any System One POST and reuses that digest for `approvalOwner`. `scripts/releasegate/main_test.go` fixture now writes a real binary whose sha equals `fixtureDigest`; `TestRunRejectsBinaryThatDiffersFromManifest` overwrites it and asserts the mismatch error and zero outbound requests. A `if false && actual != digest` mutation makes that test fail (`run error = <nil>, want release binary sha256 mismatch`); restored code passes. Real tree binary with a local mock and a matching approval still prints `release gate: PASS`, `RC=0`.

## Fresh e2e evidence (read-only auditors, live instance untouched)
- Live 8787 GET-only: `/api/health`, `/api/providers`, `/api/combo` 200; cross-origin GET 400. PID 77623 / PPID 88946 unchanged.
- Throwaway 8790-8799: forced failover bad step `http://127.0.0.1:1` -> `error/request failed`, good step -> `200 OK/key accepted`, winner `R20-GOOD/m1`; bad key absent from response and `/api/logs`. Approval unset/empty/mismatched fail closed before outbound; correct approval -> one local-mock `POST /v1/systemone`.
- Load 20 clients x 50 x 2 GETs on 8796: 2000/2000 HTTP 200, 0 errors, p50 1.77/1.95 ms, p95 3.36/3.42 ms. `index.html` action fetches exercised; no 500s, cross-origin 400.
- Non-loopback dashboard binds refused: `dashboard: not started: listen tcp: address 127.0.0.1:0.0.0.0:8793: too many colons in address`. No listener on 8793-8795.

## Low findings left alone
- With stdin held, PIDs 42662/42719/42771 stayed alive after an invalid dashboard bind; no listener remained. Non-loopback binds are refused, MCP still runs.
- Stage-6 ASCII scan is Go-only; older non-ASCII `CHANGELOG.md:13,33` left alone.
- Scratch transcripts are sensitive: one exported parent-session tool output displayed a key-bearing command line. No key value was persisted in the repo or repeated by auditors.

## Verification and status
`gofmt -l ./scripts` empty; `CGO_ENABLED=0 go test ./scripts/releasegate ./scripts/finalgate -count=1` ok; agent-lsp diagnostics for both edited files empty. Full `WALSY_VERIFY_LRECON=1 ./scripts/verify.sh` result recorded by the commit that follows. No shipped binary, digest JSON or finalgate evidence changed; script and test only. R20 is not a clean round because of the HIGH finding; two consecutive fresh clean rounds R21/R22 are still required before a final verdict.
