# fix9 R9 grepika e2e report

HEAD audited: `662ffff98b46a2b319c94da1a4ad96b6b5b751c2` (R8 source commit).
Round verdict: NOT CLEAN at first pass — provider/guard reported 1 HIGH and 1 MEDIUM; both are being fixed in this commit. One reported MEDIUM (cache identity) was rejected as a false positive with a passing invariant test. R10 must be clean before the two-consecutive-clean verdict.
System One ecosystem approval unavailable: first call returned 422 `questions: 'continue' sorusunun type alanı choice, score ya da noul olmalı`; corrected call timed out `curl: (28)` after 30s, HTTP 000; third call timed out `curl: (28)` after 120s, HTTP 000. AGENTS fallback used.

## Fresh read-only lanes

- provider/guard: `ses_dba7229a9ffe6z32xqUwVWWqz1` (1 HIGH + 2 MEDIUM reported; 1 MEDIUM rejected; fixes in flight)
- quality/chain: `ses_dba720029fferdQJidsN3L5QVS` (CLEAN)
- evidence/CI: `ses_dba71d85cffe2jV26T1ouiU3kv` (CLEAN)

All lanes used grepika MCP for code reading and shell only for tests/commands. No lane committed or pushed.

## Blocking findings and fixes

MEDIUM — `internal/app/main.go:197` used `net.Dial("unix", upstream)`; an unreachable upstream could park one `unixMaxConns` slot indefinitely, filling the semaphore and stalling the accept loop. Fix: `net.DialTimeout("unix", upstream, unixDialTimeout)` with `const unixDialTimeout = 5 * time.Second` in `internal/app/transport_unix.go:126`. New `internal/app/sim_r9_dial_timeout_test.go` AST-parses `main.go` and pins zero `net.Dial("unix")` calls and exactly one bounded upstream dial.

HIGH — `internal/app/decision_bridge.go:703-711`: `unwrapParams` decodes `params` into `var p map[string]any`; `params:null` leaves `p` nil with `err==nil`, so `p["method"] = f.Method` panics. Reachable without `recover` from `enforcingGate:1008`; a malicious unix frame can terminate the relay. Fix: initialize `p` before assignment. New `sim_r9_provider_guard_test.go` pins null-params safety and method injection.

MEDIUM — `internal/app/decision_bridge.go:777-791` chains a receipt with `AdmitDeny:"admit"` for a decPin decision, but `enforcingGate:1080` can then refuse the same frame via `steerBlocks(r)`. Fix: when enforcing and steer-blocked, emit the single receipt from a local `decDeny` copy and `Outcome:"steer-block"` so the ledger records the final enforcement action; the returned routeResult is unchanged. Test pins deny/outcome.

REJECTED MEDIUM — cache identity/concurrency: claim said `tool_output` must be added to `volatileKeys`. False positive: `internal/app/sim_tool_output_cache_test.go:5-23` explicitly pins that frames differing only in `tool_output` MUST hash different gate keys, or a benign verdict could be reused for a malicious tool result. Adding it to `volatileKeys` would break that invariant. `cache.go` unchanged.

LOW, non-blocking, carried: receipt archives never pruned; `samePromptStamp` ignores perm between before/after; audit rename/append lacks `fsync`; spurious "receipt dropped"; frame-dedup not carried across segments; literal `100_000_000` in `transport_unix.go:90`; `routerEvictLocked` cap+1 when all breakers half-open.

## Lane results

Quality/chain CLEAN for HIGH/MEDIUM: re-read `router_policy.go`, `receipt.go`, `state.go`, `decision_bridge.go`, `cache.go`, `flight.go`, `transport_unix.go` and the R7/R8/R9 sim pins. Exact tests: `CGO_ENABLED=0 go test ./internal/app -count=1` ok `380.224s`; `CGO_ENABLED=0 go test -race ./internal/app -count=1` ok `434.159s`; targeted subset ok `2.238s`.

Provider/guard reported HIGH nil-map panic, MEDIUM steer-block receipt mismatch and MEDIUM cache identity (rejected above); otherwise CLEAN for providers, guard paths, credentials, strict decode, threshold/breaker/budget gates, registry, receipt HMAC chain, soMode startup refusal and diff guards. Lane test `CGO_ENABLED=0 go test ./internal/app -count=1 -timeout 600s` → ok `242.400s`. MEDIUM `soStableIDs` endpoint-scoping reported as LOW.
Evidence/CI CLEAN for HIGH/MEDIUM at first pass (historical values; current values in "Verification after fixes"): `K12.txt` 27 lines / 964 bytes, `807` test functions, `lrecon digest: bdea40e1…`, `PASS 9/10, skipped: 9`, single `EXIT=0`. Binary sha matches `walsy-system1.digest.json` (`bdea40e1…`, size `14000626`, gitoid `gitoid:blob:sha1:99f807b2…`, `pclntab:11343`). K1–K24 IDs in `scripts/finalgate/main.go` identical to `FINALGATE-R9.txt`; `AGGREGATE 0.8570`, `VERDICT COMPLETE 24/24`. K15/K16 evidence each has one PASS. Linux fixture triple consistent across both manifests: size `14537016`, sha `82c1f6fb6d832e7526b0c286ae24a889db8c3ff687fe7d4cf353408b33db9b26`, gitoid `gitoid:blob:sha1:5aa16a101fe371255c11c8f21a8d64ff8f5149d6` (accepted pin). `scripts/releasegate` and `scripts/finalgate` tests ok; `decision_items.json` 58 items with valid sha256sig.

## Verification after fixes

- `CGO_ENABLED=0 go test ./... -count=1` → `ok walsy-system1/internal/app 313.382s`; `ok scripts 201.527s`; all other packages ok (EXIT=0)
- `CGO_ENABLED=0 go vet ./...` → EXIT=0
- `CGO_ENABLED=0 go test ./scripts/finalgate ./scripts/releasegate -count=1` → both ok
- `bash scripts/verify.sh` (verbatim `scripts/finalgate/evidence/K12.txt`) → `808` `internal/app` test functions, `lrecon digest: decd30edb247b7c4365e7a3578ba3b1f737c95d573c93827abd16aa3f95de97c`, `PASS 9/10, skipped: 9`, single `EXIT=0`
- `CGO_ENABLED=0 go run ./scripts/relay56` → 28 PASS, 0 FAIL, `RELAY-OK`; harness sha `ffb7a2cb969f33df35867872ce0e7611d2bb87c378a38e674c378dce5292bb71`; harness test sha `2a920fc41bf90628c85347032e4a1df0c86f0b0e1a6f27279fefd14a03cb05bf`; relay binary sha `1c1953ef9e97bed26c7225e57e417275118c2ea83647dd45ff146549cdc497ff`
- Rebuilt darwin artifact sha `decd30edb247b7c4365e7a3578ba3b1f737c95d573c93827abd16aa3f95de97c`, size `14000626`, gitoid `gitoid:blob:sha1:a6582f478a99c5ad540eb80fc62563649e8469e1`, `pclntab:11343`; reproducible from current tree with pinned `lrecon` sha `ab31a21a3d94619eb34dbd8bb60f3013bf8ee072ef5f1ac9ce68225435281219`
- finalgate saved rendering `scripts/finalgate/evidence/FINALGATE-R9.txt`: `AGGREGATE 0.8570`, `VERDICT COMPLETE 24/24` (historical rendering; current binary prints `AGGREGATE ... mean over N closed claims`)
- live `EVREN_API_KEY=… go run ./scripts/finalgate -so-final-complete 0.8` completed with `AGGREGATE 0.0000 mean over 0 closed claims, min 0.0000, open 24` / `VERDICT INCOMPLETE 0/24` (EXIT=1): endpoint returned `http 429` (max 4 concurrent requests) and `Post "https://evren-llmapi.ssyz.org.tr/v1/systemone": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`; saved rendering retained

Open: two provider/guard fixes and their tests; System One verdict unavailable. R10 fresh grepika round required for the two-consecutive-clean verdict. Linux fixture pin `82c1f6fb…` is already consistent with the current tree but must be re-confirmed from the CI artifact produced after this source push.
