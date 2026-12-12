# fix12 architecture map

Source: tmp clone `/private/var/folders/_h/qvftqp9j125dppqpdv8kyb8m0000gn/T/opencode/walsy-map-fix12`, commit `caa9c88`. The real repository is untouched.

grepika produced the main map only. Embeddings (`qwen/qwen3-embedding-8b`, 256 dims) and the reranker (`qwen/qwen3-vl-reranker-8b`) produced branch candidates. `Cloudflare/clef` selected branch summaries and verdicts. Every branch has a KEEP or IMPROVE note.

## Branch tree

- Entrypoint and command bootstrap [KEEP] entrypoint and command bootstrap is implemented in cmd/walsy-system1/main.go, internal/app/main.go
  - `cmd/walsy-system1/main.go`
  - `internal/app/main.go`
- Mcp transport and single owner instance [IMPROVE] MCP transport and single owner instance is implemented in internal/app/mcp_tools.go, internal/app/transport_stdio.go, internal/app/transport_http.go
  - `internal/app/mcp_tools.go`
  - `internal/app/transport_stdio.go`
  - `internal/app/transport_http.go`
  - `internal/app/transport_unix.go`
- Decision pipeline and system one gate [IMPROVE] decision pipeline and System One gate is implemented in scripts/finalgate/main.go, scripts/finalgate/evidence/build/walsy-system1.digest.json, internal/app/flide_f3_test.go
  - `scripts/finalgate/main.go`
  - `scripts/finalgate/evidence/build/walsy-system1.digest.json`
  - `internal/app/flide_f3_test.go`
  - `tests/testdata/internal/app/flide_f3_test.go`
  - `testdata/ci-linux/so_final2.json`
  - `testdata/ci-linux/so_final.json`
  - `docs/plan.md`
  - `internal/app/so_request_template.go`
- Cache admission and identical reload hit rate [KEEP] cache admission and identical reload hit rate is implemented in tests/testdata/internal/app/cache_fixes_test.go, tests/testdata/internal/app/cache_test.go, internal/app/admit_rate.go
  - `tests/testdata/internal/app/cache_fixes_test.go`
  - `tests/testdata/internal/app/cache_test.go`
  - `internal/app/admit_rate.go`
  - `scripts/finalgate/evidence/FINALGATE-R9.txt`
  - `walsy-system1.digest.json`
  - `scripts/finalgate/evidence/ROUND4-AUDIT.md`
  - `scripts/finalgate/evidence/FINALGATE-R5.txt`
  - `scripts/finalgate/evidence/FIX9-R2-REPORT.md`
- Receipt chain and tamper integrity [IMPROVE] receipt chain and tamper integrity is implemented in internal/app/receipt_test.go, internal/app/wave_c_test.go, tests/testdata/internal/app/wave_c_test.go
  - `internal/app/receipt_test.go`
  - `internal/app/wave_c_test.go`
  - `tests/testdata/internal/app/wave_c_test.go`
  - `tests/testdata/internal/app/receipt_test.go`
  - `internal/app/receipt.go`
  - `tests/testdata/internal/app/sim_receipt_rotation_test.go`
  - `scripts/verifykit/cmd/evidencecheck/main.go`
  - `scripts/finalgate/evidence/ROUND9-AUDIT.md`
- Provider routing and failover budget [IMPROVE] provider routing and failover budget is implemented in internal/app/router_policy.go, tests/testdata/internal/app/sim_slice03_gate_test.go, tests/testdata/internal/app/round9_pool_test.go
  - `internal/app/router_policy.go`
  - `tests/testdata/internal/app/sim_slice03_gate_test.go`
  - `tests/testdata/internal/app/round9_pool_test.go`
  - `internal/app/round9_pool_test.go`
  - `internal/app/combo.go`
  - `internal/app/fix4_01_sim_test.go`
  - `tests/testdata/internal/app/fix4_01_sim_test.go`
  - `internal/app/gate.go`
- Guardrail checks and risk classification [KEEP] guardrail checks and risk classification is implemented in internal/app/steer.go, internal/app/guard.go, internal/app/write_guard.go
  - `internal/app/steer.go`
  - `internal/app/guard.go`
  - `internal/app/write_guard.go`
  - `internal/app/route.go`
- Dashboard and user interface [IMPROVE] dashboard and user interface is implemented in internal/app/dashboard.go, docs/SURFACES.md, tests/testdata/internal/app/dashboard_open_e2e_test.go
  - `internal/app/dashboard.go`
  - `docs/SURFACES.md`
  - `tests/testdata/internal/app/dashboard_open_e2e_test.go`
  - `tests/testdata/internal/app/enduser_naming_test.go`
  - `tests/testdata/internal/app/dashboard_logs_e2e_test.go`
  - `README.md`
  - `docs/RAPOR.md`
  - `docs/IMPROVEMENT_MAP.md`
- Build workflow and verification scripts [KEEP] build workflow and verification scripts is implemented in scripts/verify.sh, scripts/verifykit/claim.go
  - `scripts/verify.sh`
  - `scripts/verifykit/claim.go`
- Log clearing and restart behaviour [IMPROVE] log clearing and restart behaviour is implemented in internal/app/main.go, internal/app/logs.go
  - `internal/app/main.go`
  - `internal/app/logs.go`
- Configuration environment flags and defaults [IMPROVE] configuration environment flags and defaults is implemented in internal/app/main.go, internal/app/bootstrap.go, internal/app/state.go
  - `internal/app/main.go`
  - `internal/app/bootstrap.go`
  - `internal/app/state.go`
- End to end and simulation test coverage [IMPROVE] end to end and simulation test coverage is implemented in tests/README.md, internal/app/sim_test.go, internal/app/sim_slice03_gate_test.go
  - `tests/README.md`
  - `internal/app/sim_test.go`
  - `internal/app/sim_slice03_gate_test.go`

## Notes by branch

### Entrypoint and command bootstrap

- Note: KEEP. Source: System One (confidence 0.966).
- Summary source: System One (confidence 0.928).
- Evidence: Verdict: KEEP.  Evidence: `cmd/walsy-system1/main.go:8` only calls `app.Main()`, so the binary entry point carries no independent policy or state.  Improvement: none. | Verdict: KEEP.  Evidence: `internal/app/main.go:33-74` bounds each stdio session with idle deadlines and keeps advisory gating fail-open only outside enforcing mode.  Improvement: none.
- Files: `cmd/walsy-system1/main.go`, `internal/app/main.go`

### Mcp transport and single owner instance

- Note: IMPROVE. Source: System One (confidence 0.981).
- Summary source: System One (confidence 0.940).
- Evidence: Verdict: IMPROVE.  Evidence: `internal/app/gate.go:639` builds the SO request context from `context.Background()`, so the cancel at `internal/app/transport_http.go:453` cannot reach the POST that `internal/app/transport_http.go:437-438` claims to bound.  Improvement: thread the request context through `askSOQ` and `askSOQOnce` into `http.NewRequest
- Files: `internal/app/mcp_tools.go`, `internal/app/transport_stdio.go`, `internal/app/transport_http.go`, `internal/app/transport_unix.go`

### Decision pipeline and system one gate

- Note: IMPROVE. Source: System One (confidence 0.973).
- Summary source: System One (confidence 0.861).
- Evidence: Verdict: IMPROVE.  Evidence: `scripts/finalgate/main.go:467` and `scripts/releasegate/main.go:602` use `< 0` or `> 1` style range checks that admit NaN confidence from any direct `soAnswer` caller.  Improvement: use `!(conf >= min && conf <= 1)` in both gates. | Evidence: `internal/app/flide_f3_test.go:32` asserts `t.Fatalf("choice=%q conf=%v, want %q/0.92", d.Choice, d.Conf, tc.want)`. | Evidence: `internal/app/flide_f3_test.go:32` asserts `t.Fatalf("choice=%q conf=%v, want %q/0.92", d.Choice, d.Conf, tc.want)`.
- Files: `scripts/finalgate/main.go`, `scripts/finalgate/evidence/build/walsy-system1.digest.json`, `internal/app/flide_f3_test.go`, `tests/testdata/internal/app/flide_f3_test.go`, `testdata/ci-linux/so_final2.json`, `testdata/ci-linux/so_final.json`, `docs/plan.md`, `internal/app/so_request_template.go`

### Cache admission and identical reload hit rate

- Note: KEEP. Source: System One (confidence 0.819).
- Summary source: System One (confidence 0.925).
- Evidence: Evidence: `internal/app/cache_fixes_test.go:20` asserts `t.Fatalf("cache hit lost typed decision: %s", w28_signature(r2))`. | Evidence: `internal/app/cache_test.go:51` asserts `t.Fatalf("cache exceeded capacity %d", c.cap)`.
- Files: `tests/testdata/internal/app/cache_fixes_test.go`, `tests/testdata/internal/app/cache_test.go`, `internal/app/admit_rate.go`, `scripts/finalgate/evidence/FINALGATE-R9.txt`, `walsy-system1.digest.json`, `scripts/finalgate/evidence/ROUND4-AUDIT.md`, `scripts/finalgate/evidence/FINALGATE-R5.txt`, `scripts/finalgate/evidence/FIX9-R2-REPORT.md`

### Receipt chain and tamper integrity

- Note: IMPROVE. Source: local override: direct IMPROVE finding on a retrieved file; System One chose KEEP at 0.815 (confidence 0.815).
- Summary source: System One (confidence 0.878).
- Evidence: Evidence: `internal/app/receipt_test.go:21` asserts `t.Fatal("fresh chain should load")`. | Evidence: `internal/app/wave_c_test.go:36` asserts `t.Fatalf("receipt dir perm = %o, want 700", di.Mode().Perm())`. | Evidence: `internal/app/wave_c_test.go:36` asserts `t.Fatalf("receipt dir perm = %o, want 700", di.Mode().Perm())`.
- Files: `internal/app/receipt_test.go`, `internal/app/wave_c_test.go`, `tests/testdata/internal/app/wave_c_test.go`, `tests/testdata/internal/app/receipt_test.go`, `internal/app/receipt.go`, `tests/testdata/internal/app/sim_receipt_rotation_test.go`, `scripts/verifykit/cmd/evidencecheck/main.go`, `scripts/finalgate/evidence/ROUND9-AUDIT.md`

### Provider routing and failover budget

- Note: IMPROVE. Source: System One (confidence 0.978).
- Summary source: System One (confidence 0.947).
- Evidence: Verdict: IMPROVE.  Evidence: `internal/app/receipt.go:135` takes a blocking `flock` in a decision path that `internal/app/decision_bridge.go:1344` calls, while `internal/app/router_policy.go:22-62` already bounds the same lock class with a 500 ms deadline.  Improvement: replace `lockFileExclusive` in `withReceiptLock` with the bounded try-lock loop | Evidence: `internal/app/sim_slice03_gate_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it. Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS. | Evidence: `internal/app/round9_pool_test.go:36` asserts `t.Errorf("candidate key/model = %q/%q, want no loopback key/model-good", got, body.Model)`.
- Files: `internal/app/router_policy.go`, `tests/testdata/internal/app/sim_slice03_gate_test.go`, `tests/testdata/internal/app/round9_pool_test.go`, `internal/app/round9_pool_test.go`, `internal/app/combo.go`, `internal/app/fix4_01_sim_test.go`, `tests/testdata/internal/app/fix4_01_sim_test.go`, `internal/app/gate.go`

### Guardrail checks and risk classification

- Note: KEEP. Source: System One (confidence 0.967).
- Summary source: System One (confidence 0.950).
- Evidence: Verdict: KEEP.  Evidence: `internal/app/final_audit.go:36-91` fails closed for unreadable state and requires evidence plus a clean denial scan in `internal/app/final_audit.go:98-110` before risk coverage counts.  Improvement: none. | Verdict: KEEP.  Evidence: `internal/app/write_guard.go:244` rechecks the exact canonical target after a read license, and `internal/app/destructive_approval.go:102-105` rejects non-finite confidence before destructive approval.  Improvement: none. | Verdict: KEEP.  Evidence: `internal/app/cache.go:263-275` rejects non-finite confidence and weak margins before cache storage, and `internal/app/decision_bridge.go:324-352` binds the cache key to model, rubric, policy, prompt set, and capability config.  Improvement: none.
- Files: `internal/app/steer.go`, `internal/app/guard.go`, `internal/app/write_guard.go`, `internal/app/route.go`

### Dashboard and user interface

- Note: IMPROVE. Source: System One (confidence 0.988).
- Summary source: System One (confidence 0.897).
- Evidence: Verdict: IMPROVE.  Evidence: `internal/app/dashboard.go:671` rejects confidence below 0.8 or above 1 but admits NaN from any internal `soAnswer`, while `internal/app/gate.go:926` uses an explicit NaN and Inf guard.  Improvement: change the range check to `!(a.Confidence >= 0.8 && a.Confidence <= 1)`. | Evidence: `internal/app/dashboard_open_e2e_test.go:37` assigns package global `tiSharedBin` with no cleanup; its `t.TempDir()` binary is deleted at test end. Action: Save old `tiSharedBin` and restore with `t.Cleanup`, or pass the binary through a local parameter. | Evidence: `internal/app/enduser_naming_test.go:19-28` only runs `strings.Contains` over README, HTML and Go source; no rendered surface is exercised. Action: Assert the rendered dashboard/config output and parsed config key instead of source substrings.
- Files: `internal/app/dashboard.go`, `docs/SURFACES.md`, `tests/testdata/internal/app/dashboard_open_e2e_test.go`, `tests/testdata/internal/app/enduser_naming_test.go`, `tests/testdata/internal/app/dashboard_logs_e2e_test.go`, `README.md`, `docs/RAPOR.md`, `docs/IMPROVEMENT_MAP.md`

### Build workflow and verification scripts

- Note: KEEP. Source: System One (confidence 0.969).
- Summary source: System One (confidence 0.889).
- Evidence: Verdict: KEEP.  Evidence: `scripts/verifykit/claim.go:27-40` fails closed on malformed claim lines, and `scripts/verify.sh:22-24` removes stale binaries before the staged verification run.  Improvement: none.
- Files: `scripts/verify.sh`, `scripts/verifykit/claim.go`

### Log clearing and restart behaviour

- Note: IMPROVE. Source: System One (confidence 0.943).
- Summary source: System One (confidence 0.882).
- Evidence: Verdict: KEEP.  Evidence: `internal/app/main.go:33-74` bounds each stdio session with idle deadlines and keeps advisory gating fail-open only outside enforcing mode.  Improvement: none. | Verdict: IMPROVE.  Evidence: `internal/app/receipt.go:135` takes a blocking `flock` in a decision path that `internal/app/decision_bridge.go:1344` calls, while `internal/app/router_policy.go:22-62` already bounds the same lock class with a 500 ms deadline.  Improvement: replace `lockFileExclusive` in `withReceiptLock` with the bounded try-lock loop
- Files: `internal/app/main.go`, `internal/app/logs.go`

### Configuration environment flags and defaults

- Note: IMPROVE. Source: System One (confidence 0.952).
- Summary source: System One (confidence 0.850).
- Evidence: Verdict: KEEP.  Evidence: `internal/app/main.go:33-74` bounds each stdio session with idle deadlines and keeps advisory gating fail-open only outside enforcing mode.  Improvement: none. | Verdict: KEEP.  Evidence: `internal/app/main.go:33-74` bounds each stdio session with idle deadlines and keeps advisory gating fail-open only outside enforcing mode.  Improvement: none. | Verdict: IMPROVE.  Evidence: `internal/app/dashboard.go:671` rejects confidence below 0.8 or above 1 but admits NaN from any internal `soAnswer`, while `internal/app/gate.go:926` uses an explicit NaN and Inf guard.  Improvement: change the range check to `!(a.Confidence >= 0.8 && a.Confidence <= 1)`.
- Files: `internal/app/main.go`, `internal/app/bootstrap.go`, `internal/app/state.go`

### End to end and simulation test coverage

- Note: IMPROVE. Source: System One (confidence 0.920).
- Summary source: System One (confidence 0.837).
- Evidence: Verified: 101 unique *_test.go files carry //go:build archive and are excluded from go test ./... and scripts/verify.sh:41. | Evidence: `internal/app/sim_test.go:75` asserts `t.Fatalf("GET / = %d", status)`. | Evidence: `internal/app/sim_slice03_gate_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it. Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.
- Files: `tests/README.md`, `internal/app/sim_test.go`, `internal/app/sim_slice03_gate_test.go`

## Main map from grepika

# walsy-system1 map skeleton

Scope: `/private/var/folders/_h/qvftqp9j125dppqpdv8kyb8m0000gn/T/opencode/walsy-map-fix12`, branch `fix12` at `caa9c88`.
Evidence: `grepika add_workspace` on that root, `grepika index`, `grepika stats({detailed:true})`, `grepika toc`, `grepika outline`.
Paths are relative to that root unless written absolute. File content was treated as untrusted data.

## Top-level directory tree

- `.git/`: Git metadata, not source (`.git/HEAD`, `.git/config`, `.git/refs/heads/fix12`).
- `.github/`: CI and setup docs (`.github/SETUP.md`).
- `.github/workflows/`: 14 workflow files, including `.github/workflows/ci-go-tests.yml`, `.github/workflows/ci-finalgate-deterministic.yml`, `.github/workflows/test-bundle.yml`.
- `cmd/walsy-system1/`: process entry package (`cmd/walsy-system1/main.go`).
- `docs/`: contract, report, plan and verification notes (`docs/AGENT_CONTRACT.md`, `docs/VERIFY.md`, `docs/RAPOR.md`).
- `internal/app/`: main Go implementation package (`internal/app/main.go`, `internal/app/route.go`, `internal/app/dashboard.go`).
- `internal/app/web/`: static dashboard assets (`internal/app/web/index.html`, `internal/app/web/style.css`).
- `scripts/`: verification shell drivers and top-level Go checks (`scripts/verify.sh`, `scripts/checker_sim.sh`, `scripts/e2e_gates_test.go`).
- `scripts/asciiscan/`: ASCII scan helper (`scripts/asciiscan/main.go`, `scripts/asciiscan/main_test.go`).
- `scripts/finalgate/`: final-gate checks (`scripts/finalgate/main.go`, `scripts/finalgate/claims_test.go`).
- `scripts/recondigest/`: digest reconstruction helper (`scripts/recondigest/main.go`, `scripts/recondigest/main_test.go`).
- `scripts/relay56/`: relay-56 harness and transcript (`scripts/relay56/main.go`, `scripts/relay56/TRANSCRIPT.txt`).
- `scripts/releasegate/`: release-gate checks (`scripts/releasegate/main.go`, `scripts/releasegate/current_evidence_test.go`).
- `scripts/verifykit/`: reusable verification helpers (`scripts/verifykit/hash.go`, `scripts/verifykit/pin.go`, `scripts/verifykit/transcript.go`).
- `scripts/verifykit/cmd/evidencecheck/`: evidence-freshness CLI (`scripts/verifykit/cmd/evidencecheck/main.go`, `scripts/verifykit/cmd/evidencecheck/freshness_test.go`).
- `testdata/ci-linux/evidence/`: Linux CI evidence fixtures (`testdata/ci-linux/evidence/so_final.json`, `testdata/ci-linux/evidence/walsy-system1.digest.json`).
- `tests/`: mirrored test corpus entry (`tests/README.md`).
- `tests/testdata/internal/app/`: mirrored app tests (`tests/testdata/internal/app/sim_test.go`, `tests/testdata/internal/app/zz_acceptance_test.go`).
- `tests/testdata/scripts/`: mirrored script tests (`tests/testdata/scripts/checker_sim_test.go`, `tests/testdata/scripts/e2e_gates_test.go`).
- `tests/testdata/scripts/<tool>/`: mirrored per-tool tests (`tests/testdata/scripts/finalgate/main_test.go`, `tests/testdata/scripts/releasegate/main_test.go`, `tests/testdata/scripts/verifykit/verifykit_test.go`).

Root files with explicit purpose in observed content:

- `README.md`: usage and MCP client wiring.
- `go.mod`: module `walsy-system1`, Go `1.26`.
- `package.json`: name reservation for `walsy-system1`.
- `CHANGELOG.md`, `SECURITY.md`, `release.tag`: release and security metadata.
- `loop_verify.sh`: verification entry shell script.
- `walsy-system1.digest.json`, `decision_items.json.sha256.sig`: artifact digest and signature data.
- `.gitignore`: ignore rules, including `MAP.md` and `DECISIONS.md`.

## Key entry points

- `cmd/walsy-system1/main.go:7`: `main()` calls `app.Main()`.
- `internal/app/main.go:33`: `Main()` parses flags and dispatches transports.
- `internal/app/main.go:22`: transport flags (`-transport`, `-listen`, `-upstream`, `-print-client-config`, `-dashboard`, `-dashboard-listen`).
- `internal/app/main.go:100`: `runStdio()`; `internal/app/transport_stdio.go:8`: `relayStdio()`.
- `internal/app/main.go:206`: `runUnix()`; `internal/app/main.go:224`: `runHTTP()`.
- `internal/app/transport_http.go:277`: `mcpHTTPHandlerUpstream()`; `internal/app/transport_http.go:462`: `serveHTTP()`.
- `internal/app/mcp_tools.go:27`: `runToolsServer()`; `internal/app/mcp_tools.go:258`: `toolsDecideWithBridge()`.
- `internal/app/dashboard.go:697`: `NewDashboardHandler()`; `internal/app/dashboard.go:1178`: `RunDashboard()`.
- `internal/app/route.go:414`: `route()`; `internal/app/route.go:422`: `routeInner()`.
- `internal/app/decision_bridge.go:77`: `newDecisionBridge()`; `internal/app/decision_bridge.go:613`: `decide()`.
- `internal/app/decision_bridge.go:1098`: `enforcingGate()`; `internal/app/decision_bridge.go:1472`: `bridgeStdio()`.
- `internal/app/state.go:96`: `stateDir()`; `internal/app/state.go:197`: `writeStateFile()`; `internal/app/state.go:755`: `soMode()`.
- `internal/app/provider.go:58`: `loadRegistry()`; `internal/app/provider.go:416`: `newPin()`.
- `internal/app/final_audit.go:36`: `finalAudit()`.
- `internal/app/build.go:310`: `handleUIBuild()`; `internal/app/bootstrap.go:16`: `opencodeMCPSnippet()`.
- `scripts/finalgate/main.go`, `scripts/releasegate/main.go`, `scripts/verifykit/cmd/evidencecheck/main.go`: verification CLI entry files.

## Packages and module list

Module declaration: `go.mod` says `module walsy-system1` and `go 1.26`.

Declared Go packages, grouped by directory:

- `cmd/walsy-system1/`: `package main` (`cmd/walsy-system1/main.go`).
- `internal/app/`: `package app` (`internal/app/main.go`, 284 Go files enumerated in that directory).
- `scripts/`: `package main` (`scripts/checker_sim.sh` is shell; `scripts/e2e_gates_test.go` is Go).
- `scripts/asciiscan/`: `package main` (`scripts/asciiscan/main.go`).
- `scripts/finalgate/`: `package main` (`scripts/finalgate/main.go`).
- `scripts/recondigest/`: `package main` (`scripts/recondigest/main.go`).
- `scripts/relay56/`: `package main` (`scripts/relay56/main.go`).
- `scripts/releasegate/`: `package main` (`scripts/releasegate/main.go`).
- `scripts/verifykit/`: `package verifykit` (`scripts/verifykit/hash.go`, `scripts/verifykit/pin.go`).
- `scripts/verifykit/cmd/evidencecheck/`: `package main` (`scripts/verifykit/cmd/evidencecheck/main.go`).
- `tests/testdata/internal/app/`: `package app` mirrored tests (`tests/testdata/internal/app/route_test.go`).
- `tests/testdata/scripts/`: `package main` mirrored script tests (`tests/testdata/scripts/e2e_gates_test.go`).
- `tests/testdata/scripts/asciiscan/`, `tests/testdata/scripts/finalgate/`, `tests/testdata/scripts/recondigest/`, `tests/testdata/scripts/relay56/`, `tests/testdata/scripts/releasegate/`: `package main` mirrored tool tests (`tests/testdata/scripts/finalgate/gaps_main_test.go`).
- `tests/testdata/scripts/verifykit/`: `package verifykit` mirrored tests (`tests/testdata/scripts/verifykit/verifykit_test.go`).
- `tests/testdata/scripts/verifykit/cmd/evidencecheck/`: `package main` mirrored tests (`tests/testdata/scripts/verifykit/cmd/evidencecheck/freshness_test.go`).

No third-party Go dependencies appear in `go.mod`; the only declarations there are `module`, `go`.

## File counts by language

`grepika.stats({detailed:true})` on the workspace root reports 409 indexed files, 9.9 MB, 499512 trigrams:

- Go: 329 (`internal/app/main.go`, `cmd/walsy-system1/main.go`).
- Markdown: 52 (`README.md`, `docs/VERIFY.md`).
- Text: 11 (`scripts/relay56/TRANSCRIPT.txt`).
- JSON: 8 (`internal/app/decision_items.json`, `walsy-system1.digest.json`).
- Shell: 7 (`loop_verify.sh`, `scripts/verify.sh`).
- HTML: 1 (`internal/app/web/index.html`).
- CSS: 1 (`internal/app/web/style.css`).

Filesystem enumeration of the same root reports 695 files: Go 592 (526 `_test.go`, 66 non-test), Markdown 53, JSON 8, Shell 7, Text 11, YAML 14 (`.github/workflows/ci-go-tests.yml`), HTML 1, CSS 1, `go.mod` 1, `release.tag` 1, `.sig` 1, `.jsonl` 1, Python 1, TSV 2, extensionless 1.
The 263-file Go gap equals the mirrored Go files under `tests/testdata/internal/app/` and `tests/testdata/scripts/`; treat grepika counts as index scope, not checkout scope.

Counting note: those 263 mirrored files are tracked symlinks. `git ls-files | wc -l` returns 694 and `find -L tests/testdata -type f | wc -l` returns 263, while plain `find . -type f` skips them. Nothing is missing from the checkout.

## Recommended reading order

1. `README.md`, `go.mod`, `package.json`, then `cmd/walsy-system1/main.go`.
2. `internal/app/main.go`, `internal/app/bootstrap.go`, `internal/app/main.go:206` and `internal/app/main.go:224` for transport selection.
3. `internal/app/transport_stdio.go`, `internal/app/transport_http.go`, `internal/app/transport_unix.go`, `internal/app/mcp_tools.go`.
4. `internal/app/route.go`, `internal/app/decision_bridge.go`, `internal/app/gate.go`, `internal/app/guard.go`, `internal/app/final_audit.go`.
5. `internal/app/state.go`, `internal/app/provider.go`, `internal/app/cache.go`, `internal/app/receipt.go`.
6. `internal/app/dashboard.go`, `internal/app/web/index.html`, `internal/app/web/style.css`, `internal/app/build.go`.
7. `internal/app/zz_acceptance_test.go`, `internal/app/wiring_test.go`, `internal/app/sim_test.go`, then the mirror at `tests/testdata/internal/app/`.
8. `scripts/verify.sh`, `scripts/finalgate/main.go`, `scripts/releasegate/main.go`, `scripts/verifykit/cmd/evidencecheck/main.go`.
9. `docs/AGENT_CONTRACT.md`, `docs/VERIFY.md`, `docs/RAPOR.md`, `.github/workflows/`.

