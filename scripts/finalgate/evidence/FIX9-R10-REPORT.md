# fix9 R10 grepika e2e report

HEAD audited: `662ffff98b46a2b319c94da1a4ad96b6b5b751c2` (R9 source commit).
Round verdict: NOT CLEAN at first pass — 1 HIGH and 5 MEDIUM blocking findings; all fixed in this commit. 4 LOW findings are non-blocking. R11 and R12 must each be fully clean before the two-consecutive-clean verdict.
System One ecosystem approval unavailable: subagent gate returned `curl: (28)` after 12s, HTTP 000; prior R10 gates also returned `curl: (28)`, HTTP 000. AGENTS fallback used. No final verdict is issued.

## Fresh read-only lanes

- provider/guard: `ses_db9e63c39ffdw3fhy7r3z2HNET` (1 MEDIUM)
- transport: `ses_db9e63c38ffeGvgzH9ifPfAgH0` (3 MEDIUM, 2 LOW)
- quality/chain: `ses_db9e63c34ffeKlbUVkbQPTUjbX` (1 HIGH, 2 MEDIUM, 2 LOW)
- evidence/CI: `ses_db9e63c33ffenaF3SYx8G1NnIq` (HIGH stale K12/digest chain, overlapping quality/chain HIGH)

Fix lanes: transport `ses_db9daa1a7ffe6tqY0fMd5EVVgT`, stdio bridge `ses_db9da80e4ffequ00Wn3cRUIzBC`; parent repaired the bridge agent's incomplete result. All lanes used grepika MCP for code reading and shell only for tests/commands. No lane committed or pushed.

## Blocking findings and fixes

HIGH — `scripts/finalgate/main.go:49` claimed `app test functions: 808` and the digest in `walsy-system1.digest.json:1`, while `scripts/finalgate/evidence/K12.txt:13` recorded `807` and `:15` recorded `bdea40e170189c71b499842b43f5089e7923e00d9d2f5cdc8a1e0e101a573284`. `scripts/releasegate/main.go:98` `checkEvidence` rejected it (`evidence stale`). Fix: regenerate K12 from the current tree; it now records `813` and `7c0c78664ecadfde5e4df6fe4e46b5957b2e8befc730430313bddedad8ef1d9a`, matching `walsy-system1.digest.json:1`. `scripts/releasegate/main_test.go:511` `TestShippedEvidenceSatisfiesGate` passes.

MEDIUM — `internal/app/decision_bridge.go:1063` called `d.guard.check` before `safeDecideFrameDetailed`; an SO-denied `read_file /tmp/x` primed the unread-write allowlist, then a later `write_file /tmp/x` passed. Fix: move the guard check after every enforcing refusal, before budget spend. `internal/app/e2e_guard_matrix_test.go:799` `TestGrdRefusedDecisionDoesNotPrimeGuard` pins the denied-read/same-path-write sequence.

MEDIUM — `internal/app/transport_unix.go:152` parked on `sem <- struct{}{}` when 64 sessions held the semaphore and the listener closed; shutdown never reached `Accept`/`handlers.Wait`. Fix: dedicated acceptor goroutine plus `done`/`acceptorDone` channels and selectable semaphore acquisition at `internal/app/transport_unix.go:203` and `:213`. `internal/app/sim_r10_transport_test.go:31` `TestServeUnixCloseWithFullSemaphore` requires return within 3s.

MEDIUM — `internal/app/transport_unix.go:199-200` closed the client after a 100ms dial-failure drain, discarding slow in-flight bytes and producing RST instead of transparent EOF. Fix: bounded drain using `httpReadTimeout` that waits for the client's write to finish before close. `internal/app/sim_r10_transport_test.go:74` `TestServeUnixDialFailureDrainsSlowClientWrite` pins EOF/no-ECONNRESET.

MEDIUM — `internal/app/decision_bridge.go:1318` and `:1445`: a stdout writer without `SetWriteDeadline` blocked when the client stopped reading; the full `clientReplies` queue then blocked `serverLoop`, so `bridgeStdio` never returned. Fix: bounded write deadline plus `failWrite()` teardown. `internal/app/sim_r10_stdio_test.go:46` `TestBridgeStdioNoDeadlineWriterFullQueue` pins return within 3s.

MEDIUM — advisory teardown race in `bridgeStdio`: the advisory goroutine could outlive the bridge and write to closed state. Fix: close `advStop`, then wait on `advDone`. `internal/app/sim_r10_stdio_test.go:71` `TestBridgeStdioAdvisoryTeardown` pins the order.

MEDIUM — historical finalgate `AGGREGATE 0.8570` / `VERDICT COMPLETE 24/24` in `scripts/finalgate/evidence/FINALGATE-R9.txt` could satisfy `scripts/releasegate/main.go` while the current live run was incomplete, and `scripts/finalgate/evidence/FIX9-R9-REPORT.md:39` called stale values verbatim. Fix: `docs/VERIFY.md:39` labels the rendering historical and names the current live `VERDICT INCOMPLETE 0/24`; `scripts/finalgate/evidence/FINALGATE-R9.txt:1-4` keeps the historical header and adds `CLAIMTEXT 873e46aaf560e89d62de4589d99344e39ae591a6a05ae8a63426e9a0af4de9bf`; `scripts/releasegate/main.go:193` rejects a transcript whose claim fingerprint differs from `scripts/finalgate/main.go`. LOW K11 row wording and LOW K13 "source copy" wording were corrected in `scripts/finalgate/main.go:48` and `:50`.

## LOW, non-blocking

- `scripts/relay56/main.go:178`: unbounded `ReadString('\n')` on a hostile child line.
- `scripts/relay56/main.go:235`: `cmd.Wait()` has no timeout, so a stuck child hangs the harness.
- `docs/VERIFY.md` finalgate grade label and historical report wording; fixed above.
- Historical `FIX9-R9-REPORT.md` values remain historical, not current proof.

Carried LOW notes from earlier rounds remain unchanged: receipt archives never pruned; `samePromptStamp` ignores perm between before/after; audit rename/append lacks `fsync`; spurious "receipt dropped"; frame dedup not carried across segments; literal `100_000_000` in `transport_unix.go:90`; `routerEvictLocked` cap+1 when all breakers half-open.

## Verification after fixes

- `bash scripts/verify.sh` (verbatim `scripts/finalgate/evidence/K12.txt`) → stages 1-8 pass, `app test functions: 813`, `lrecon digest: 7c0c78664ecadfde5e4df6fe4e46b5957b2e8befc730430313bddedad8ef1d9a`, `lrecon kind: macho`, digest matches manifest, `ascii clean: 277 files`, `internal/app/decision_items.json: OK`, stage 9 `SKIP 9/10` (no `RELEASE_APPROVAL`), stage 10 `PASS 9/10, skipped: 9`, `EXIT=0`. Race package times: `internal/app 402.882s`, `scripts 168.250s`, `asciiscan 3.567s`, `finalgate 10.443s`, `recondigest 5.835s`, `relay56 11.067s`, `releasegate 4.905s`. The shell wrapper hit its 600s deadline after K12 had been written; K12 itself is complete with `EXIT=0`.
- Rebuilt darwin artifact sha `7c0c78664ecadfde5e4df6fe4e46b5957b2e8befc730430313bddedad8ef1d9a`, size `14034610`, gitoid `gitoid:blob:sha1:9f1d29e04b1a10604426577be6cc5e4177eb5e60`, `pclntab:11351`; reproducible with pinned `lrecon` sha `ab31a21a3d94619eb34dbd8bb60f3013bf8ee072ef5f1ac9ce68225435281219`.
- `go run ./scripts/relay56` → 28 PASS, 0 FAIL, `RELAY-OK`; scripted source sha `ffb7a2cb969f33df35867872ce0e7611d2bb87c378a38e674c378dce5292bb71`, harness test sha `2a920fc41bf90628c85347032e4a1df0c86f0b0e1a6f27279fefd14a03cb05bf`, relay binary sha `d32677b2457de2dec7059d2c61292133cf58ffeed56e74388050c56db3b23333`, shipped sha `7c0c78664ecadfde5e4df6fe4e46b5957b2e8befc730430313bddedad8ef1d9a`.
- `CGO_ENABLED=0 go test ./scripts/releasegate -count=1 -run 'TestShippedEvidenceSatisfiesGate|TestCheckEvidence'` → ok, `EXIT=0`. K21 citation repaired to spans `internal/app/transport_unix.go:203-206` and `:211-216`; `CLAIMTEXT` recomputed as `4d600070452061ce32b2396c1a73251d5a279d7b7da21ded176eea110ce8f699`.
- `scripts/finalgate/main.go` K17 line citation `internal/app/decision_bridge.go:360`, K21 `internal/app/transport_unix.go:124`, `:203-206`, `:211-216`, K23 `internal/app/decision_bridge.go:1235`, `:1239`, `:1243` all checked against the current tree; `CGO_ENABLED=0 go test ./scripts/finalgate -count=1 -run TestAllClaimsResolve` passes.

## Remaining

R11 must be a fresh fully clean grepika round; R12 must repeat clean. Push source to `fix9`, obtain the authoritative `ci-linux-build` artifact, then re-pin the Linux fixture in a separate normal commit/push. Final verdict withheld until System One approval is available; current status is fallback-only.
