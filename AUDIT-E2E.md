# E2E and simulation test audit

Scope: 263 unique test files, each duplicated byte-identically under `tests/testdata/`. Each section names both paths. 101 unique files carry `//go:build archive` and are excluded from `go test ./...` and `scripts/verify.sh:41`; counted IMPROVE. Static audit only; `go test` was not run. System One gate stayed below 0.8, so normal reasoning used.

### `internal/app/a01_digest_contract_test.go` + `tests/testdata/internal/app/a01_digest_contract_test.go` — KEEP
Evidence: `internal/app/a01_digest_contract_test.go:37` asserts `t.Fatalf("digest identity metadata: contract_version=%d hash_scope=%q", d.ContractVersion, d.Ta`.

### `internal/app/attempt_guard_test.go` + `tests/testdata/internal/app/attempt_guard_test.go` — KEEP
Evidence: `internal/app/attempt_guard_test.go:11` asserts `t.Fatalf("attempt %d reverted early: %v %q", i, revert, steer)`.

### `internal/app/audit_tail_test.go` + `tests/testdata/internal/app/audit_tail_test.go` — KEEP
Evidence: `internal/app/audit_tail_test.go:70` asserts `t.Fatalf("fixture %d bytes must exceed %d", len(raw), maxHTTPFrame)`.

### `internal/app/backend_frontend_test.go` + `tests/testdata/internal/app/backend_frontend_test.go` — KEEP
Evidence: `internal/app/backend_frontend_test.go:64` asserts `t.Fatal("clear created an audit file where none existed")`.

### `internal/app/bootstrap_test.go` + `tests/testdata/internal/app/bootstrap_test.go` — KEEP
Evidence: `internal/app/bootstrap_test.go:84` asserts `t.Fatalf("snippet leaked a secret or env block: %s", raw)`.

### `internal/app/bridge_idle_test.go` + `tests/testdata/internal/app/bridge_idle_test.go` — KEEP
Evidence: `internal/app/bridge_idle_test.go:62` asserts `t.Error("bridgeStdio did not return after both sides reached EOF")`.

### `internal/app/build_test.go` + `tests/testdata/internal/app/build_test.go` — IMPROVE
Evidence: `internal/app/build_test.go:334-335` skips the real-toolchain package-resolution test under `-short`.
Action: Keep a stubbed `runGoBuild` assertion that captures the requested package on every run.

### `internal/app/cache_fixes_test.go` + `tests/testdata/internal/app/cache_fixes_test.go` — KEEP
Evidence: `internal/app/cache_fixes_test.go:20` asserts `t.Fatalf("cache hit lost typed decision: %s", w28_signature(r2))`.

### `internal/app/cache_test.go` + `tests/testdata/internal/app/cache_test.go` — KEEP
Evidence: `internal/app/cache_test.go:51` asserts `t.Fatalf("cache exceeded capacity %d", c.cap)`.

### `internal/app/combo_fallback_order_test.go` + `tests/testdata/internal/app/combo_fallback_order_test.go` — KEEP
Evidence: `internal/app/combo_fallback_order_test.go:57` asserts `t.Fatalf("decision = %+v, want choice %q", d, tc.wantChoice)`.

### `internal/app/combo_http_200_test.go` + `tests/testdata/internal/app/combo_http_200_test.go` — KEEP
Evidence: `internal/app/combo_http_200_test.go:18` asserts `t.Fatalf("valid SO answer should be OK: %+v", got.Steps[0])`.

### `internal/app/combo_test.go` + `tests/testdata/internal/app/combo_test.go` — KEEP
Evidence: `internal/app/combo_test.go:22` asserts `t.Fatalf("bad outcome: %+v", got)`.

### `internal/app/credential_gate_test.go` + `tests/testdata/internal/app/credential_gate_test.go` — KEEP
Evidence: `internal/app/credential_gate_test.go:16` asserts `t.Fatal("test needs no credential, bridge reports a key set")`.

### `internal/app/dashboard_logs_e2e_test.go` + `tests/testdata/internal/app/dashboard_logs_e2e_test.go` — KEEP
Evidence: `internal/app/dashboard_logs_e2e_test.go:44` asserts `t.Fatalf("POST /ui/combo/run = %d: %s", run.code, run.body)`.

### `internal/app/dashboard_mcp_test.go` + `tests/testdata/internal/app/dashboard_mcp_test.go` — IMPROVE
Evidence: `internal/app/dashboard_mcp_test.go:17-30` claims the dashboard goes down with MCP, but only start/wait is asserted; no assertion follows `stopFirst()`.
Action: Cancel `firstCtx`, then assert the port stops answering within a deadline before starting the second owner.

### `internal/app/dashboard_nplusone_repeated_read_test.go` + `tests/testdata/internal/app/dashboard_nplusone_repeated_read_test.go` — KEEP
Evidence: `internal/app/dashboard_nplusone_repeated_read_test.go:98` asserts `t.Fatalf("POST /api/keytest = %d, want 200: %s", code, body)`.

### `internal/app/dashboard_open_e2e_test.go` + `tests/testdata/internal/app/dashboard_open_e2e_test.go` — IMPROVE
Evidence: `internal/app/dashboard_open_e2e_test.go:37` assigns package global `tiSharedBin` with no cleanup; its `t.TempDir()` binary is deleted at test end.
Action: Save old `tiSharedBin` and restore with `t.Cleanup`, or pass the binary through a local parameter.

### `internal/app/dashboard_open_test.go` + `tests/testdata/internal/app/dashboard_open_test.go` — KEEP
Evidence: `internal/app/dashboard_open_test.go:66` asserts `t.Fatal("dashboard addr was not published")`.

### `internal/app/dashboard_origin_post_test.go` + `tests/testdata/internal/app/dashboard_origin_post_test.go` — KEEP
Evidence: `internal/app/dashboard_origin_post_test.go:32` asserts `t.Fatalf("cross-origin root POST = %d, want 400", w.Code)`.

### `internal/app/dashboard_test.go` + `tests/testdata/internal/app/dashboard_test.go` — KEEP
Evidence: `internal/app/dashboard_test.go:72` asserts `t.Fatalf("status = %d", rec.Code)`.

### `internal/app/decision_bridge_fix_test.go` + `tests/testdata/internal/app/decision_bridge_fix_test.go` — KEEP
Evidence: `internal/app/decision_bridge_fix_test.go:27` asserts `t.Fatal("session A did not pin the configured key")`.

### `internal/app/decision_bridge_test.go` + `tests/testdata/internal/app/decision_bridge_test.go` — KEEP
Evidence: `internal/app/decision_bridge_test.go:119` asserts `t.Fatalf("frame %d (%s) blocked=%v want %v resp=%s",`.

### `internal/app/decision_state_e2e_test.go` + `tests/testdata/internal/app/decision_state_e2e_test.go` — KEEP
Evidence: `internal/app/decision_state_e2e_test.go:19` defines `checkDstDecisionRequires`, invoked by `internal/app/e2e_bridge_gate_test.go:167`.

### `internal/app/diff_guard_secret_assignments_test.go` + `tests/testdata/internal/app/diff_guard_secret_assignments_test.go` — KEEP
Evidence: `internal/app/diff_guard_secret_assignments_test.go:16` asserts `t.Errorf("line with a literal assignment: no refusal")`.

### `internal/app/diff_guard_test.go` + `tests/testdata/internal/app/diff_guard_test.go` — KEEP
Evidence: `internal/app/diff_guard_test.go:59` asserts `t.Errorf("%s: code=%q want %q (verdict %+v)", c.name, got.Code, c.code, got)`.

### `internal/app/e2e_audit_test.go` + `tests/testdata/internal/app/e2e_audit_test.go` — KEEP
Evidence: `internal/app/e2e_audit_test.go:46` asserts `func TestAudE2EHostileReports(t *testing.T) {`.

### `internal/app/e2e_bridge_gate_test.go` + `tests/testdata/internal/app/e2e_bridge_gate_test.go` — KEEP
Evidence: `internal/app/e2e_bridge_gate_test.go:60` asserts `t.Fatal("frames must differ")`.

### `internal/app/e2e_build_pipeline_test.go` + `tests/testdata/internal/app/e2e_build_pipeline_test.go` — KEEP
Evidence: `internal/app/e2e_build_pipeline_test.go:102` asserts `t.Fatalf("status = %d, want 200", code)`.

### `internal/app/e2e_cache_calib_test.go` + `tests/testdata/internal/app/e2e_cache_calib_test.go` — KEEP
Evidence: `internal/app/e2e_cache_calib_test.go:129` asserts `t.Fatalf("prime POSTs = %d, want 1", stub.count())`.

### `internal/app/e2e_cache_router_inject_test.go` + `tests/testdata/internal/app/e2e_cache_router_inject_test.go` — KEEP
Evidence: `internal/app/e2e_cache_router_inject_test.go:88` asserts `t.Fatalf("prime typed decision = %+v, want yes/0.95", dec1)`.

### `internal/app/e2e_combo_test.go` + `tests/testdata/internal/app/e2e_combo_test.go` — KEEP
Evidence: `internal/app/e2e_combo_test.go:132` asserts `t.Fatalf("%s must win:\n%s", tc.status, body)`.

### `internal/app/e2e_dashboard_test.go` + `tests/testdata/internal/app/e2e_dashboard_test.go` — KEEP
Evidence: `internal/app/e2e_dashboard_test.go:86` asserts `t.Errorf("totals.Calls = %d, want %d", totals.Calls, logRingSize+extra)`.

### `internal/app/e2e_guard_matrix_test.go` + `tests/testdata/internal/app/e2e_guard_matrix_test.go` — KEEP
Evidence: `internal/app/e2e_guard_matrix_test.go:104` asserts `func TestGrdWriteGuardMatrix(t *testing.T) {`.

### `internal/app/e2e_http_test.go` + `tests/testdata/internal/app/e2e_http_test.go` — IMPROVE
Evidence: `internal/app/e2e_http_test.go:662-665` waits out receipt-ledger writes with a fixed 300ms `time.Sleep`.
Action: Poll the receipt chain for the appended frame with a deadline instead of sleeping.

### `internal/app/e2e_platform_targets_test.go` + `tests/testdata/internal/app/e2e_platform_targets_test.go` — KEEP
Evidence: `internal/app/e2e_platform_targets_test.go:35` asserts `t.Errorf("home page missing target %q (input %q, button %q)", id, wantInput, wantButton)`.

### `internal/app/e2e_provider_registry_test.go` + `tests/testdata/internal/app/e2e_provider_registry_test.go` — KEEP
Evidence: `internal/app/e2e_provider_registry_test.go:69` asserts `t.Fatalf("round-trip changed bytes: in=%d out=%d\nfirst diff at %d",`.

### `internal/app/e2e_receipt_test.go` + `tests/testdata/internal/app/e2e_receipt_test.go` — IMPROVE
Evidence: `internal/app/e2e_receipt_test.go:526` skips throughput calibration in `-short`; no ceiling is asserted when it runs.
Action: Move calibration to a benchmark or assert an explicit bounded ceiling.

### `internal/app/e2e_route_state_test.go` + `tests/testdata/internal/app/e2e_route_state_test.go` — KEEP
Evidence: `internal/app/e2e_route_state_test.go:71` asserts `t.Fatalf("route did not admit through SO: %+v", r)`.

### `internal/app/e2e_router_calib_test.go` + `tests/testdata/internal/app/e2e_router_calib_test.go` — KEEP
Evidence: `internal/app/e2e_router_calib_test.go:52` asserts `t.Fatalf("defaults drifted: thr=%d cd=%v budget=%d latency=%v ring=%d",`.

### `internal/app/e2e_state_io_test.go` + `tests/testdata/internal/app/e2e_state_io_test.go` — KEEP
Evidence: `internal/app/e2e_state_io_test.go:59` asserts `t.Fatalf("state dir = %q, want %q", dir, filepath.Join(home, stateDirName))`.

### `internal/app/e2e_task_board_cross_surface_test.go` + `tests/testdata/internal/app/e2e_task_board_cross_surface_test.go` — KEEP
Evidence: `internal/app/e2e_task_board_cross_surface_test.go:45` asserts `t.Fatalf("task create POST /api/prompts/add = %d %s", created.code, created.body)`.

### `internal/app/e2e_ui_routes_test.go` + `tests/testdata/internal/app/e2e_ui_routes_test.go` — KEEP
Evidence: `internal/app/e2e_ui_routes_test.go:159` asserts `t.Fatalf("ms=%q: body missing %s", raw, got)`.

### `internal/app/e2e_unix_stdio_test.go` + `tests/testdata/internal/app/e2e_unix_stdio_test.go` — KEEP
Evidence: `internal/app/e2e_unix_stdio_test.go:65` asserts `t.Fatalf("absent key: found=%v ok=%v, want found=false ok=true", found, ok)`.

### `internal/app/enduser_naming_test.go` + `tests/testdata/internal/app/enduser_naming_test.go` — IMPROVE
Evidence: `internal/app/enduser_naming_test.go:19-28` only runs `strings.Contains` over README, HTML and Go source; no rendered surface is exercised.
Action: Assert the rendered dashboard/config output and parsed config key instead of source substrings.

### `internal/app/eternal_simulation_test.go` + `tests/testdata/internal/app/eternal_simulation_test.go` — KEEP
Evidence: `internal/app/eternal_simulation_test.go:405` asserts `func TestEternalSimulationSuite(t *testing.T) {`.

### `internal/app/final_audit_test.go` + `tests/testdata/internal/app/final_audit_test.go` — KEEP
Evidence: `internal/app/final_audit_test.go:33` asserts `t.Fatalf("OK = %v, want %v (missing %v)", v.OK, c.ok, v.Missing)`.

### `internal/app/fix3_02_audit_test.go` + `tests/testdata/internal/app/fix3_02_audit_test.go` — IMPROVE
Evidence: `internal/app/fix3_02_audit_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix3_02_frame_test.go` + `tests/testdata/internal/app/fix3_02_frame_test.go` — IMPROVE
Evidence: `internal/app/fix3_02_frame_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_01_sim_test.go` + `tests/testdata/internal/app/fix4_01_sim_test.go` — IMPROVE
Evidence: `internal/app/fix4_01_sim_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_02_sim_test.go` + `tests/testdata/internal/app/fix4_02_sim_test.go` — IMPROVE
Evidence: `internal/app/fix4_02_sim_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_03_sim_test.go` + `tests/testdata/internal/app/fix4_03_sim_test.go` — IMPROVE
Evidence: `internal/app/fix4_03_sim_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_04_sim_test.go` + `tests/testdata/internal/app/fix4_04_sim_test.go` — IMPROVE
Evidence: `internal/app/fix4_04_sim_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_05_sim_test.go` + `tests/testdata/internal/app/fix4_05_sim_test.go` — IMPROVE
Evidence: `internal/app/fix4_05_sim_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_06_sim_test.go` + `tests/testdata/internal/app/fix4_06_sim_test.go` — IMPROVE
Evidence: `internal/app/fix4_06_sim_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_07_sim_test.go` + `tests/testdata/internal/app/fix4_07_sim_test.go` — IMPROVE
Evidence: `internal/app/fix4_07_sim_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_09_perf_test.go` + `tests/testdata/internal/app/fix4_09_perf_test.go` — IMPROVE
Evidence: `internal/app/fix4_09_perf_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_10_architecture_test.go` + `tests/testdata/internal/app/fix4_10_architecture_test.go` — IMPROVE
Evidence: `internal/app/fix4_10_architecture_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_11_sotemplate_test.go` + `tests/testdata/internal/app/fix4_11_sotemplate_test.go` — IMPROVE
Evidence: `internal/app/fix4_11_sotemplate_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_12_fallback_sim_test.go` + `tests/testdata/internal/app/fix4_12_fallback_sim_test.go` — IMPROVE
Evidence: `internal/app/fix4_12_fallback_sim_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_13_provider_sdk_test.go` + `tests/testdata/internal/app/fix4_13_provider_sdk_test.go` — IMPROVE
Evidence: `internal/app/fix4_13_provider_sdk_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_15_router_mcp_smoothness_test.go` + `tests/testdata/internal/app/fix4_15_router_mcp_smoothness_test.go` — IMPROVE
Evidence: `internal/app/fix4_15_router_mcp_smoothness_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_16_receipt_multiproc_test.go` + `tests/testdata/internal/app/fix4_16_receipt_multiproc_test.go` — IMPROVE
Evidence: `internal/app/fix4_16_receipt_multiproc_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_17_config_validation_test.go` + `tests/testdata/internal/app/fix4_17_config_validation_test.go` — IMPROVE
Evidence: `internal/app/fix4_17_config_validation_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_18_lifecycle_test.go` + `tests/testdata/internal/app/fix4_18_lifecycle_test.go` — IMPROVE
Evidence: `internal/app/fix4_18_lifecycle_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_19_idempotency_test.go` + `tests/testdata/internal/app/fix4_19_idempotency_test.go` — IMPROVE
Evidence: `internal/app/fix4_19_idempotency_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_20_fuzz_test.go` + `tests/testdata/internal/app/fix4_20_fuzz_test.go` — IMPROVE
Evidence: `internal/app/fix4_20_fuzz_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_21_race_test.go` + `tests/testdata/internal/app/fix4_21_race_test.go` — IMPROVE
Evidence: `internal/app/fix4_21_race_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_22_quota_test.go` + `tests/testdata/internal/app/fix4_22_quota_test.go` — IMPROVE
Evidence: `internal/app/fix4_22_quota_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_23_encoding_test.go` + `tests/testdata/internal/app/fix4_23_encoding_test.go` — IMPROVE
Evidence: `internal/app/fix4_23_encoding_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_24_key_rotation_test.go` + `tests/testdata/internal/app/fix4_24_key_rotation_test.go` — IMPROVE
Evidence: `internal/app/fix4_24_key_rotation_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix4_25_tenant_test.go` + `tests/testdata/internal/app/fix4_25_tenant_test.go` — IMPROVE
Evidence: `internal/app/fix4_25_tenant_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix5_01_injection_wire_test.go` + `tests/testdata/internal/app/fix5_01_injection_wire_test.go` — IMPROVE
Evidence: `internal/app/fix5_01_injection_wire_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix5_04_cache_root_test.go` + `tests/testdata/internal/app/fix5_04_cache_root_test.go` — IMPROVE
Evidence: `internal/app/fix5_04_cache_root_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix5_05_test.go` + `tests/testdata/internal/app/fix5_05_test.go` — IMPROVE
Evidence: `internal/app/fix5_05_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix5_07_so_readers_test.go` + `tests/testdata/internal/app/fix5_07_so_readers_test.go` — IMPROVE
Evidence: `internal/app/fix5_07_so_readers_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix5_09_receipt_dir_fsync_test.go` + `tests/testdata/internal/app/fix5_09_receipt_dir_fsync_test.go` — IMPROVE
Evidence: `internal/app/fix5_09_receipt_dir_fsync_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix5_10_retry_after_test.go` + `tests/testdata/internal/app/fix5_10_retry_after_test.go` — IMPROVE
Evidence: `internal/app/fix5_10_retry_after_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix5_global_sim_test.go` + `tests/testdata/internal/app/fix5_global_sim_test.go` — IMPROVE
Evidence: `internal/app/fix5_global_sim_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/fix6_mcp_test.go` + `tests/testdata/internal/app/fix6_mcp_test.go` — IMPROVE
Evidence: `internal/app/fix6_mcp_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/flide_f3_test.go` + `tests/testdata/internal/app/flide_f3_test.go` — KEEP
Evidence: `internal/app/flide_f3_test.go:32` asserts `t.Fatalf("choice=%q conf=%v, want %q/0.92", d.Choice, d.Conf, tc.want)`.

### `internal/app/flide_provider_test.go` + `tests/testdata/internal/app/flide_provider_test.go` — KEEP
Evidence: `internal/app/flide_provider_test.go:23` asserts `t.Fatal("Flide Local baked slot missing")`.

### `internal/app/frontend_e2e_test.go` + `tests/testdata/internal/app/frontend_e2e_test.go` — KEEP
Evidence: `internal/app/frontend_e2e_test.go:171` asserts `t.Fatal("home has no visible topbar")`.

### `internal/app/gaps_decision_test.go` + `tests/testdata/internal/app/gaps_decision_test.go` — KEEP
Evidence: `internal/app/gaps_decision_test.go:20` asserts `t.Fatal("setHold must arm a live hold even at the 0.8 boundary")`.

### `internal/app/gaps_e2e_test.go` + `tests/testdata/internal/app/gaps_e2e_test.go` — KEEP
Evidence: `internal/app/gaps_e2e_test.go:385` asserts `t.Fatalf("wrong forwarding order: %q then %q", fwd[0], fwd[1])`.

### `internal/app/gaps_main_test.go` + `tests/testdata/internal/app/gaps_main_test.go` — KEEP
Evidence: `internal/app/gaps_main_test.go:62` asserts `t.Fatal("main did not parse -print-client-config")`.

### `internal/app/gaps_small_test.go` + `tests/testdata/internal/app/gaps_small_test.go` — KEEP
Evidence: `internal/app/gaps_small_test.go:29` asserts `t.Fatal("promotionOK() = true with no M1 owner / confidence, want fail-closed false")`.

### `internal/app/gaps_state_audit_test.go` + `tests/testdata/internal/app/gaps_state_audit_test.go` — KEEP
Evidence: `internal/app/gaps_state_audit_test.go:36` asserts `func TestGapStateSOModeStartupRefusals(t *testing.T) {`.

### `internal/app/gaps_transport_http_test.go` + `tests/testdata/internal/app/gaps_transport_http_test.go` — KEEP
Evidence: `internal/app/gaps_transport_http_test.go:35` asserts `t.Fatalf("frame past cap returned %d bytes, want nil", len(got))`.

### `internal/app/gate_fix_test.go` + `tests/testdata/internal/app/gate_fix_test.go` — KEEP
Evidence: `internal/app/gate_fix_test.go:56` asserts `t.Fatalf("first probe = %q, want %q", got, first.URL)`.

### `internal/app/gate_test.go` + `tests/testdata/internal/app/gate_test.go` — KEEP
Evidence: `internal/app/gate_test.go:48` asserts `t.Fatalf("500 should be empty decision, got %+v", d)`.

### `internal/app/guard_dashboard_e2e_test.go` + `tests/testdata/internal/app/guard_dashboard_e2e_test.go` — KEEP
Evidence: `internal/app/guard_dashboard_e2e_test.go:17` defines `checkGEWriteGuard`, invoked by `internal/app/e2e_guard_matrix_test.go:232`.

### `internal/app/http_relay_audit_test.go` + `tests/testdata/internal/app/http_relay_audit_test.go` — KEEP
Evidence: `internal/app/http_relay_audit_test.go:27` asserts `t.Fatalf("status = %d", rec.Code)`.

### `internal/app/item36_test.go` + `tests/testdata/internal/app/item36_test.go` — KEEP
Evidence: `internal/app/item36_test.go:37` asserts `t.Fatalf("GET /api/logs = %d, want 200", resp.StatusCode)`.

### `internal/app/item4_test.go` + `tests/testdata/internal/app/item4_test.go` — KEEP
Evidence: `internal/app/item4_test.go:32` asserts `t.Fatal("stdin transport never opened")`.

### `internal/app/item5_bench_test.go` + `tests/testdata/internal/app/item5_bench_test.go` — KEEP
Evidence: `internal/app/item5_bench_test.go:74` asserts `func BenchmarkSOStateBuild(b *testing.B) {`.

### `internal/app/item8_prompts_test.go` + `tests/testdata/internal/app/item8_prompts_test.go` — KEEP
Evidence: `internal/app/item8_prompts_test.go:26` asserts `t.Fatalf("prompt add status = %d", code)`.

### `internal/app/item_select_test.go` + `tests/testdata/internal/app/item_select_test.go` — KEEP
Evidence: `internal/app/item_select_test.go:28` asserts `t.Fatalf("inferItem(%q,%q,%q,%q)=%q want %q",`.

### `internal/app/js_to_go_parity_test.go` + `tests/testdata/internal/app/js_to_go_parity_test.go` — KEEP
Evidence: `internal/app/js_to_go_parity_test.go:122` asserts `t.Fatalf("add provider = %d %v", c, out)`.

### `internal/app/keytest_test.go` + `tests/testdata/internal/app/keytest_test.go` — KEEP
Evidence: `internal/app/keytest_test.go:30` asserts `t.Fatalf("keyTestResult(%d) = %q, want %q", status, got, want)`.

### `internal/app/logs_test.go` + `tests/testdata/internal/app/logs_test.go` — KEEP
Evidence: `internal/app/logs_test.go:44` asserts `t.Fatal("newest audit row missing")`.

### `internal/app/loop_e2e_transport_test.go` + `tests/testdata/internal/app/loop_e2e_transport_test.go` — KEEP
Evidence: `internal/app/loop_e2e_transport_test.go:44` asserts `t.Fatalf("replies = %d, want 2", len(replies))`.

### `internal/app/loop_guard_test.go` + `tests/testdata/internal/app/loop_guard_test.go` — KEEP
Evidence: `internal/app/loop_guard_test.go:57` asserts `t.Fatalf("priming read: reason=%q writes=%v", reason, writes)`.

### `internal/app/loop_hotpath_test.go` + `tests/testdata/internal/app/loop_hotpath_test.go` — KEEP
Evidence: `internal/app/loop_hotpath_test.go:12` asserts `t.Fatalf("prime posts=%d, want 1", stub.count())`.

### `internal/app/loop_sim_bridge_test.go` + `tests/testdata/internal/app/loop_sim_bridge_test.go` — KEEP
Evidence: `internal/app/loop_sim_bridge_test.go:18` asserts `t.Fatalf("SO POST count = %d, want 1 for two identical decisions", stub.count())`.

### `internal/app/loop_sim_helpers_test.go` + `tests/testdata/internal/app/loop_sim_helpers_test.go` — KEEP
Evidence: `internal/app/loop_sim_helpers_test.go:12` defines `loopChoiceReply`, used by `internal/app/loop_sim_bridge_test.go:11`.

### `internal/app/mcp_instance_e2e_test.go` + `tests/testdata/internal/app/mcp_instance_e2e_test.go` — KEEP
Evidence: `internal/app/mcp_instance_e2e_test.go:16` defines `checkMCPInstanceSingleOwnerAndLogClear`, invoked by `internal/app/dashboard_open_e2e_test.go:110`.

### `internal/app/mcp_relay_test.go` + `tests/testdata/internal/app/mcp_relay_test.go` — KEEP
Evidence: `internal/app/mcp_relay_test.go:22` asserts `t.Fatal("isInitializeResult = false")`.

### `internal/app/mcp_tools_test.go` + `tests/testdata/internal/app/mcp_tools_test.go` — KEEP
Evidence: `internal/app/mcp_tools_test.go:19` asserts `t.Fatalf("oversized frame produced output: %q", out.String())`.

### `internal/app/metric_test.go` + `tests/testdata/internal/app/metric_test.go` — KEEP
Evidence: `internal/app/metric_test.go:36` asserts `t.Fatalf("unexpected record: %v", got)`.

### `internal/app/n17_wire_test.go` + `tests/testdata/internal/app/n17_wire_test.go` — KEEP
Evidence: `internal/app/n17_wire_test.go:40` asserts `t.Fatal("valid state rejected by skeleton build")`.

### `internal/app/opencode_go_provider_test.go` + `tests/testdata/internal/app/opencode_go_provider_test.go` — KEEP
Evidence: `internal/app/opencode_go_provider_test.go:28` asserts `t.Fatal("OpenCode Go missing from provider list")`.

### `internal/app/provenance_test.go` + `tests/testdata/internal/app/provenance_test.go` — KEEP
Evidence: `internal/app/provenance_test.go:23` asserts `t.Fatalf("audit missing %s: %q", want, b)`.

### `internal/app/provider_test.go` + `tests/testdata/internal/app/provider_test.go` — KEEP
Evidence: `internal/app/provider_test.go:26` asserts `func TestLoadRegistryMultipleAndOverride(t *testing.T) {`.

### `internal/app/r16_hardening_test.go` + `tests/testdata/internal/app/r16_hardening_test.go` — KEEP
Evidence: `internal/app/r16_hardening_test.go:19` asserts `t.Fatalf("read priming: reason=%q writes=%v", reason, writes)`.

### `internal/app/receipt_fix9_test.go` + `tests/testdata/internal/app/receipt_fix9_test.go` — KEEP
Evidence: `internal/app/receipt_fix9_test.go:42` asserts `t.Fatal("fresh chain should load")`.

### `internal/app/receipt_test.go` + `tests/testdata/internal/app/receipt_test.go` — KEEP
Evidence: `internal/app/receipt_test.go:21` asserts `t.Fatal("fresh chain should load")`.

### `internal/app/registry_decisions_test.go` + `tests/testdata/internal/app/registry_decisions_test.go` — KEEP
Evidence: `internal/app/registry_decisions_test.go:28` asserts `t.Fatalf("intake.destructive missing or not irreversible: %+v", destructive)`.

### `internal/app/registry_sweep_test.go` + `tests/testdata/internal/app/registry_sweep_test.go` — IMPROVE
Evidence: `internal/app/registry_sweep_test.go:246-247` skips unless `WALSY_LIVE=1` and a key are set, so this claim never runs in the offline suite.
Action: Add a loopback-SO variant that runs the same label/reason/steer assertions without a live provider.

### `internal/app/relay_log_test.go` + `tests/testdata/internal/app/relay_log_test.go` — KEEP
Evidence: `internal/app/relay_log_test.go:34` asserts `t.Fatalf("lines = %d, want 3: %v", len(lines), lines)`.

### `internal/app/round9_pool_test.go` + `tests/testdata/internal/app/round9_pool_test.go` — KEEP
Evidence: `internal/app/round9_pool_test.go:36` asserts `t.Errorf("candidate key/model = %q/%q, want no loopback key/model-good", got, body.Model)`.

### `internal/app/route_test.go` + `tests/testdata/internal/app/route_test.go` — KEEP
Evidence: `internal/app/route_test.go:39` asserts `t.Fatalf("layer0 shape: %+v", r)`.

### `internal/app/router_policy_lock_test.go` + `tests/testdata/internal/app/router_policy_lock_test.go` — KEEP
Evidence: `internal/app/router_policy_lock_test.go:39` asserts `t.Fatal("appendAuditLine succeeded while a foreign flock was held")`.

### `internal/app/router_policy_test.go` + `tests/testdata/internal/app/router_policy_test.go` — KEEP
Evidence: `internal/app/router_policy_test.go:52` asserts `t.Fatal("explicitly denied tool allowed")`.

### `internal/app/security_headers_test.go` + `tests/testdata/internal/app/security_headers_test.go` — KEEP
Evidence: `internal/app/security_headers_test.go:32` asserts `t.Fatalf("content-type = %q, want application/json", got)`.

### `internal/app/sim_architecture_pipeline_test.go` + `tests/testdata/internal/app/sim_architecture_pipeline_test.go` — IMPROVE
Evidence: `internal/app/sim_architecture_pipeline_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_audit_hotpath_test.go` + `tests/testdata/internal/app/sim_audit_hotpath_test.go` — IMPROVE
Evidence: `internal/app/sim_audit_hotpath_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_breaker_latency_test.go` + `tests/testdata/internal/app/sim_breaker_latency_test.go` — IMPROVE
Evidence: `internal/app/sim_breaker_latency_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_destructive_flag_test.go` + `tests/testdata/internal/app/sim_destructive_flag_test.go` — IMPROVE
Evidence: `internal/app/sim_destructive_flag_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_diff_secret_test.go` + `tests/testdata/internal/app/sim_diff_secret_test.go` — IMPROVE
Evidence: `internal/app/sim_diff_secret_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_e1_e2_test.go` + `tests/testdata/internal/app/sim_e1_e2_test.go` — IMPROVE
Evidence: `internal/app/sim_e1_e2_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_f1_f2_test.go` + `tests/testdata/internal/app/sim_f1_f2_test.go` — KEEP
Evidence: `internal/app/sim_f1_f2_test.go:112` asserts `t.Fatalf("build command missing %q: %s", want, line)`.

### `internal/app/sim_f3_f4_test.go` + `tests/testdata/internal/app/sim_f3_f4_test.go` — IMPROVE
Evidence: `internal/app/sim_f3_f4_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_f5_f6_test.go` + `tests/testdata/internal/app/sim_f5_f6_test.go` — KEEP
Evidence: `internal/app/sim_f5_f6_test.go:382` asserts `t.Fatalf("SO POST count = %d, want 1", len(posts))`.

### `internal/app/sim_f7_n1_test.go` + `tests/testdata/internal/app/sim_f7_n1_test.go` — IMPROVE
Evidence: `internal/app/sim_f7_n1_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_fa11_fa12_test.go` + `tests/testdata/internal/app/sim_fa11_fa12_test.go` — IMPROVE
Evidence: `internal/app/sim_fa11_fa12_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_fa13_fa14_test.go` + `tests/testdata/internal/app/sim_fa13_fa14_test.go` — IMPROVE
Evidence: `internal/app/sim_fa13_fa14_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_fa15_fa16_test.go` + `tests/testdata/internal/app/sim_fa15_fa16_test.go` — IMPROVE
Evidence: `internal/app/sim_fa15_fa16_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_fa1_fa2_test.go` + `tests/testdata/internal/app/sim_fa1_fa2_test.go` — KEEP
Evidence: `internal/app/sim_fa1_fa2_test.go:186` asserts `t.Fatalf("in-scope: decision=%q reason=%q, want pin/so-admit", r.Decision, r.Reason)`.

### `internal/app/sim_fa3_fa4_test.go` + `tests/testdata/internal/app/sim_fa3_fa4_test.go` — IMPROVE
Evidence: `internal/app/sim_fa3_fa4_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_fa5_fa6_test.go` + `tests/testdata/internal/app/sim_fa5_fa6_test.go` — IMPROVE
Evidence: `internal/app/sim_fa5_fa6_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_fa7_fa8_test.go` + `tests/testdata/internal/app/sim_fa7_fa8_test.go` — KEEP
Evidence: `internal/app/sim_fa7_fa8_test.go:239` asserts `t.Fatal("waiter fn ran while leader was live")`.

### `internal/app/sim_fa9_fa10_test.go` + `tests/testdata/internal/app/sim_fa9_fa10_test.go` — KEEP
Evidence: `internal/app/sim_fa9_fa10_test.go:107` asserts `t.Errorf("FA9 BROKEN: timed-out decision=%+v, want TimedOut and empty label", d)`.

### `internal/app/sim_ff1_yc5_test.go` + `tests/testdata/internal/app/sim_ff1_yc5_test.go` — KEEP
Evidence: `internal/app/sim_ff1_yc5_test.go:401` asserts `t.Fatalf("stdio echo missing: %s", out)`.

### `internal/app/sim_fix5_06_test.go` + `tests/testdata/internal/app/sim_fix5_06_test.go` — IMPROVE
Evidence: `internal/app/sim_fix5_06_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_frontend_ux_test.go` + `tests/testdata/internal/app/sim_frontend_ux_test.go` — IMPROVE
Evidence: `internal/app/sim_frontend_ux_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_gap_cache_test.go` + `tests/testdata/internal/app/sim_gap_cache_test.go` — IMPROVE
Evidence: `internal/app/sim_gap_cache_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_gap_combo_test.go` + `tests/testdata/internal/app/sim_gap_combo_test.go` — IMPROVE
Evidence: `internal/app/sim_gap_combo_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_gap_mcp_test.go` + `tests/testdata/internal/app/sim_gap_mcp_test.go` — IMPROVE
Evidence: `internal/app/sim_gap_mcp_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_gap_pool_test.go` + `tests/testdata/internal/app/sim_gap_pool_test.go` — KEEP
Evidence: `internal/app/sim_gap_pool_test.go:80` asserts `t.Fatalf("no failover past an empty answer: %+v", d)`.

### `internal/app/sim_gap_state_test.go` + `tests/testdata/internal/app/sim_gap_state_test.go` — IMPROVE
Evidence: `internal/app/sim_gap_state_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_gap_transport_test.go` + `tests/testdata/internal/app/sim_gap_transport_test.go` — IMPROVE
Evidence: `internal/app/sim_gap_transport_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_gap_ui_test.go` + `tests/testdata/internal/app/sim_gap_ui_test.go` — IMPROVE
Evidence: `internal/app/sim_gap_ui_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_gap_upstream_close_test.go` + `tests/testdata/internal/app/sim_gap_upstream_close_test.go` — IMPROVE
Evidence: `internal/app/sim_gap_upstream_close_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_header_secret_test.go` + `tests/testdata/internal/app/sim_header_secret_test.go` — IMPROVE
Evidence: `internal/app/sim_header_secret_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_m2_m3_test.go` + `tests/testdata/internal/app/sim_m2_m3_test.go` — KEEP
Evidence: `internal/app/sim_m2_m3_test.go:100` asserts `t.Fatalf("SO POST count = %d, want 1 (scope is method-bound)", got)`.

### `internal/app/sim_m4_m5_test.go` + `tests/testdata/internal/app/sim_m4_m5_test.go` — IMPROVE
Evidence: `internal/app/sim_m4_m5_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_n10_n11_test.go` + `tests/testdata/internal/app/sim_n10_n11_test.go` — IMPROVE
Evidence: `internal/app/sim_n10_n11_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_n12_n15_test.go` + `tests/testdata/internal/app/sim_n12_n15_test.go` — IMPROVE
Evidence: `internal/app/sim_n12_n15_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_n16_n17_test.go` + `tests/testdata/internal/app/sim_n16_n17_test.go` — IMPROVE
Evidence: `internal/app/sim_n16_n17_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_n18_n19_test.go` + `tests/testdata/internal/app/sim_n18_n19_test.go` — IMPROVE
Evidence: `internal/app/sim_n18_n19_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_n21_n23_test.go` + `tests/testdata/internal/app/sim_n21_n23_test.go` — IMPROVE
Evidence: `internal/app/sim_n21_n23_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_n24_n25_test.go` + `tests/testdata/internal/app/sim_n24_n25_test.go` — IMPROVE
Evidence: `internal/app/sim_n24_n25_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_n26_n27_test.go` + `tests/testdata/internal/app/sim_n26_n27_test.go` — IMPROVE
Evidence: `internal/app/sim_n26_n27_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_n28_n29_test.go` + `tests/testdata/internal/app/sim_n28_n29_test.go` — IMPROVE
Evidence: `internal/app/sim_n28_n29_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_n2_n3_test.go` + `tests/testdata/internal/app/sim_n2_n3_test.go` — IMPROVE
Evidence: `internal/app/sim_n2_n3_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_n4_n5_test.go` + `tests/testdata/internal/app/sim_n4_n5_test.go` — IMPROVE
Evidence: `internal/app/sim_n4_n5_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_n6_n7_test.go` + `tests/testdata/internal/app/sim_n6_n7_test.go` — IMPROVE
Evidence: `internal/app/sim_n6_n7_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_n8_n9_test.go` + `tests/testdata/internal/app/sim_n8_n9_test.go` — IMPROVE
Evidence: `internal/app/sim_n8_n9_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_prompt_cache_test.go` + `tests/testdata/internal/app/sim_prompt_cache_test.go` — IMPROVE
Evidence: `internal/app/sim_prompt_cache_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_q1_q2_test.go` + `tests/testdata/internal/app/sim_q1_q2_test.go` — KEEP
Evidence: `internal/app/sim_q1_q2_test.go:181` asserts `t.Fatalf("Q1 heading missing: first line = %.160q, want substring %q", head, w21_Heading)`.

### `internal/app/sim_q3_q4_test.go` + `tests/testdata/internal/app/sim_q3_q4_test.go` — IMPROVE
Evidence: `internal/app/sim_q3_q4_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_q5_q6_test.go` + `tests/testdata/internal/app/sim_q5_q6_test.go` — IMPROVE
Evidence: `internal/app/sim_q5_q6_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_r10_stdio_test.go` + `tests/testdata/internal/app/sim_r10_stdio_test.go` — IMPROVE
Evidence: `internal/app/sim_r10_stdio_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_r10_transport_test.go` + `tests/testdata/internal/app/sim_r10_transport_test.go` — IMPROVE
Evidence: `internal/app/sim_r10_transport_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_r4_chain_test.go` + `tests/testdata/internal/app/sim_r4_chain_test.go` — IMPROVE
Evidence: `internal/app/sim_r4_chain_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_r4_transport_test.go` + `tests/testdata/internal/app/sim_r4_transport_test.go` — IMPROVE
Evidence: `internal/app/sim_r4_transport_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_r5_chain_test.go` + `tests/testdata/internal/app/sim_r5_chain_test.go` — IMPROVE
Evidence: `internal/app/sim_r5_chain_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_r5_transport_test.go` + `tests/testdata/internal/app/sim_r5_transport_test.go` — IMPROVE
Evidence: `internal/app/sim_r5_transport_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_r7_scrub_assign_test.go` + `tests/testdata/internal/app/sim_r7_scrub_assign_test.go` — IMPROVE
Evidence: `internal/app/sim_r7_scrub_assign_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_r8_audit_lock_test.go` + `tests/testdata/internal/app/sim_r8_audit_lock_test.go` — IMPROVE
Evidence: `internal/app/sim_r8_audit_lock_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_r8_prompt_stamp_test.go` + `tests/testdata/internal/app/sim_r8_prompt_stamp_test.go` — IMPROVE
Evidence: `internal/app/sim_r8_prompt_stamp_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_r8_scrub_assign_test.go` + `tests/testdata/internal/app/sim_r8_scrub_assign_test.go` — IMPROVE
Evidence: `internal/app/sim_r8_scrub_assign_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_r9_dial_timeout_test.go` + `tests/testdata/internal/app/sim_r9_dial_timeout_test.go` — IMPROVE
Evidence: `internal/app/sim_r9_dial_timeout_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_r9_provider_guard_test.go` + `tests/testdata/internal/app/sim_r9_provider_guard_test.go` — IMPROVE
Evidence: `internal/app/sim_r9_provider_guard_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_receipt_rotation_test.go` + `tests/testdata/internal/app/sim_receipt_rotation_test.go` — KEEP
Evidence: `internal/app/sim_receipt_rotation_test.go:28` asserts `t.Fatal("fresh chain should load")`.

### `internal/app/sim_receipt_tail_cache_test.go` + `tests/testdata/internal/app/sim_receipt_tail_cache_test.go` — IMPROVE
Evidence: `internal/app/sim_receipt_tail_cache_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_receipt_tail_test.go` + `tests/testdata/internal/app/sim_receipt_tail_test.go` — IMPROVE
Evidence: `internal/app/sim_receipt_tail_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_redirect_refusal_test.go` + `tests/testdata/internal/app/sim_redirect_refusal_test.go` — IMPROVE
Evidence: `internal/app/sim_redirect_refusal_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_reply_before_receipt_test.go` + `tests/testdata/internal/app/sim_reply_before_receipt_test.go` — IMPROVE
Evidence: `internal/app/sim_reply_before_receipt_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_router_breaker_test.go` + `tests/testdata/internal/app/sim_router_breaker_test.go` — IMPROVE
Evidence: `internal/app/sim_router_breaker_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_s07_latency_breaker_test.go` + `tests/testdata/internal/app/sim_s07_latency_breaker_test.go` — IMPROVE
Evidence: `internal/app/sim_s07_latency_breaker_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_slice03_gate_test.go` + `tests/testdata/internal/app/sim_slice03_gate_test.go` — IMPROVE
Evidence: `internal/app/sim_slice03_gate_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_so_endpoint_path_test.go` + `tests/testdata/internal/app/sim_so_endpoint_path_test.go` — IMPROVE
Evidence: `internal/app/sim_so_endpoint_path_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_so_key_scope_test.go` + `tests/testdata/internal/app/sim_so_key_scope_test.go` — IMPROVE
Evidence: `internal/app/sim_so_key_scope_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_so_mode_cache_test.go` + `tests/testdata/internal/app/sim_so_mode_cache_test.go` — IMPROVE
Evidence: `internal/app/sim_so_mode_cache_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_state_prompt_concurrency_test.go` + `tests/testdata/internal/app/sim_state_prompt_concurrency_test.go` — IMPROVE
Evidence: `internal/app/sim_state_prompt_concurrency_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_t1_t2_test.go` + `tests/testdata/internal/app/sim_t1_t2_test.go` — IMPROVE
Evidence: `internal/app/sim_t1_t2_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_t3_m1_test.go` + `tests/testdata/internal/app/sim_t3_m1_test.go` — IMPROVE
Evidence: `internal/app/sim_t3_m1_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_test.go` + `tests/testdata/internal/app/sim_test.go` — KEEP
Evidence: `internal/app/sim_test.go:75` asserts `t.Fatalf("GET / = %d", status)`.

### `internal/app/sim_tool_output_cache_test.go` + `tests/testdata/internal/app/sim_tool_output_cache_test.go` — IMPROVE
Evidence: `internal/app/sim_tool_output_cache_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_write_deadline_test.go` + `tests/testdata/internal/app/sim_write_deadline_test.go` — IMPROVE
Evidence: `internal/app/sim_write_deadline_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_write_failed_teardown_test.go` + `tests/testdata/internal/app/sim_write_failed_teardown_test.go` — KEEP
Evidence: `internal/app/sim_write_failed_teardown_test.go:40` asserts `t.Fatal("bridgeStdio pinned by streaming client after client write failed")`.

### `internal/app/sim_yc7_yc8_test.go` + `tests/testdata/internal/app/sim_yc7_yc8_test.go` — IMPROVE
Evidence: `internal/app/sim_yc7_yc8_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/sim_yd2_yd8_test.go` + `tests/testdata/internal/app/sim_yd2_yd8_test.go` — IMPROVE
Evidence: `internal/app/sim_yd2_yd8_test.go:1` carries `//go:build archive`, so `go test ./...` never compiles it.
Action: Drop the archive tag or add a CI job that runs `go test -tags=archive ./...` and gate it on PASS.

### `internal/app/so_round_fix_test.go` + `tests/testdata/internal/app/so_round_fix_test.go` — KEEP
Evidence: `internal/app/so_round_fix_test.go:51` asserts `t.Fatal("read-only deadline client was not armed")`.

### `internal/app/state_config_cache_stamp_test.go` + `tests/testdata/internal/app/state_config_cache_stamp_test.go` — KEEP
Evidence: `internal/app/state_config_cache_stamp_test.go:56` asserts `t.Fatal("want mode rejection")`.

### `internal/app/state_skeleton_test.go` + `tests/testdata/internal/app/state_skeleton_test.go` — KEEP
Evidence: `internal/app/state_skeleton_test.go:22` asserts `t.Fatalf("state = %q", s.State)`.

### `internal/app/state_test.go` + `tests/testdata/internal/app/state_test.go` — IMPROVE
Evidence: `internal/app/state_test.go:410,419` skips the failed-rename case off Darwin, leaving that path unverified on Linux CI.
Action: Simulate the failed rename with a portable injected wrapper instead of `chflags`.

### `internal/app/steer_test.go` + `tests/testdata/internal/app/steer_test.go` — KEEP
Evidence: `internal/app/steer_test.go:93` asserts `t.Fatalf("derived only %d reasons, source scan broke: %v", len(reasons), reasons)`.

### `internal/app/task_tracking_e2e_test.go` + `tests/testdata/internal/app/task_tracking_e2e_test.go` — KEEP
Evidence: `internal/app/task_tracking_e2e_test.go:73` asserts `t.Fatalf("GET / = %d (body %q)", home.Code, home.Body.String())`.

### `internal/app/testhome_test.go` + `tests/testdata/internal/app/testhome_test.go` — KEEP
Evidence: `internal/app/testhome_test.go:11` asserts `func TestMain(m *testing.M) {`.

### `internal/app/textnorm_test.go` + `tests/testdata/internal/app/textnorm_test.go` — KEEP
Evidence: `internal/app/textnorm_test.go:26` asserts `t.Errorf("validKey(%q) = %v, want %v", tc.in, got, tc.want)`.

### `internal/app/todo_ledger_test.go` + `tests/testdata/internal/app/todo_ledger_test.go` — KEEP
Evidence: `internal/app/todo_ledger_test.go:74` asserts `t.Fatalf("choice = %q, want %q (ledger %+v)", got.Verdict.Choice, c.choice, got)`.

### `internal/app/transport_http_notify_test.go` + `tests/testdata/internal/app/transport_http_notify_test.go` — KEEP
Evidence: `internal/app/transport_http_notify_test.go:34` asserts `t.Fatalf("notification status = %d, want 202; body %q", rec.Code, rec.Body.String())`.

### `internal/app/transport_http_test.go` + `tests/testdata/internal/app/transport_http_test.go` — KEEP
Evidence: `internal/app/transport_http_test.go:32` asserts `t.Fatalf("listen host %q not loopback", host)`.

### `internal/app/transport_instance_e2e_test.go` + `tests/testdata/internal/app/transport_instance_e2e_test.go` — KEEP
Evidence: `internal/app/transport_instance_e2e_test.go:61` defines `tiBinary`; `internal/app/dashboard_open_e2e_test.go:111-116` drives its `checkTI*` functions.

### `internal/app/transport_stdio_test.go` + `tests/testdata/internal/app/transport_stdio_test.go` — KEEP
Evidence: `internal/app/transport_stdio_test.go:31` asserts `t.Fatal("upstream write side never closed")`.

### `internal/app/transport_unix_guard_test.go` + `tests/testdata/internal/app/transport_unix_guard_test.go` — KEEP
Evidence: `internal/app/transport_unix_guard_test.go:19` asserts `t.Fatal("listenUnix succeeded on a regular file")`.

### `internal/app/transport_unix_shutdown_test.go` + `tests/testdata/internal/app/transport_unix_shutdown_test.go` — KEEP
Evidence: `internal/app/transport_unix_shutdown_test.go:88` asserts `t.Fatalf("serveUnix did not admit connection %d", i+1)`.

### `internal/app/transport_unix_test.go` + `tests/testdata/internal/app/transport_unix_test.go` — KEEP
Evidence: `internal/app/transport_unix_test.go:54` asserts `t.Fatalf("got %q, want verbatim %q", got, frame)`.

### `internal/app/ui_form_test.go` + `tests/testdata/internal/app/ui_form_test.go` — KEEP
Evidence: `internal/app/ui_form_test.go:41` asserts `t.Fatalf("location = %q, want %q", rec.Header().Get("Location"), wantLoc)`.

### `internal/app/ui_refresh_test.go` + `tests/testdata/internal/app/ui_refresh_test.go` — KEEP
Evidence: `internal/app/ui_refresh_test.go:32` asserts `t.Fatalf("status = %d", rec.Code)`.

### `internal/app/verify_test.go` + `tests/testdata/internal/app/verify_test.go` — KEEP
Evidence: `internal/app/verify_test.go:24` asserts `t.Errorf("classifyFailure(%q)=%q want %q", c.text, got, c.bucket)`.

### `internal/app/version_upgrade_test.go` + `tests/testdata/internal/app/version_upgrade_test.go` — KEEP
Evidence: `internal/app/version_upgrade_test.go:63` asserts `t.Fatalf("parse %q/%q: %v/%v", tc.older, tc.newer, okA, okB)`.

### `internal/app/wave_c_test.go` + `tests/testdata/internal/app/wave_c_test.go` — KEEP
Evidence: `internal/app/wave_c_test.go:36` asserts `t.Fatalf("receipt dir perm = %o, want 700", di.Mode().Perm())`.

### `internal/app/wave_e_test.go` + `tests/testdata/internal/app/wave_e_test.go` — KEEP
Evidence: `internal/app/wave_e_test.go:31` asserts `t.Fatalf("choice=%q want %q", d.Choice, tc.want)`.

### `internal/app/wave_router_e2e_test.go` + `tests/testdata/internal/app/wave_router_e2e_test.go` — KEEP
Evidence: `internal/app/wave_router_e2e_test.go:36` asserts `t.Fatalf("override rejected by URL validation: %s", reason)`.

### `internal/app/web_align_test.go` + `tests/testdata/internal/app/web_align_test.go` — IMPROVE
Evidence: `internal/app/web_align_test.go:32,69` reads CSS/HTML from disk and checks substrings; served responses are never parsed.
Action: Fetch `/style.css` and `/` from the real handler and assert the same selectors/values on the served bytes.

### `internal/app/wiring_test.go` + `tests/testdata/internal/app/wiring_test.go` — KEEP
Evidence: `internal/app/wiring_test.go:30` asserts `t.Fatalf("passthrough failed: toServer=%q toClient=%q", toServer.Bytes(), toClient.Bytes())`.

### `internal/app/write_guard_ambiguous_test.go` + `tests/testdata/internal/app/write_guard_ambiguous_test.go` — KEEP
Evidence: `internal/app/write_guard_ambiguous_test.go:26` asserts `t.Fatalf("ambiguousWriteArgs(%s) = %v, want %v", tc.args, got, tc.want)`.

### `internal/app/write_guard_test.go` + `tests/testdata/internal/app/write_guard_test.go` — KEEP
Evidence: `internal/app/write_guard_test.go:95` asserts `t.Fatalf("read blocked: %s", out)`.

### `internal/app/zz_acceptance_test.go` + `tests/testdata/internal/app/zz_acceptance_test.go` — KEEP
Evidence: `internal/app/zz_acceptance_test.go:32` asserts `t.Fatalf("bad %s accepted with 200", tc.name)`.

### `scripts/asciiscan/gaps_main_test.go` + `tests/testdata/scripts/asciiscan/gaps_main_test.go` — KEEP
Evidence: `scripts/asciiscan/gaps_main_test.go:25` asserts `t.Fatalf("child output = %q, want ascii clean line", out)`.

### `scripts/asciiscan/gaps_test.go` + `tests/testdata/scripts/asciiscan/gaps_test.go` — KEEP
Evidence: `scripts/asciiscan/gaps_test.go:33` asserts `t.Fatalf("exit = %d, want %d; stderr = %q", code, tc.code, errOut.String())`.

### `scripts/asciiscan/main_test.go` + `tests/testdata/scripts/asciiscan/main_test.go` — KEEP
Evidence: `scripts/asciiscan/main_test.go:25` asserts `t.Fatalf("path %q: exit = %d, want 1", bad, code)`.

### `scripts/checker_audit_test.go` + `tests/testdata/scripts/checker_audit_test.go` — IMPROVE
Evidence: `scripts/checker_audit_test.go:14-35` checks only mode bit and script text; the checker is never executed.
Action: Run `checker_audit.sh` under a temp HOME and assert real PASS rows plus absence of real audit state.

### `scripts/checker_sim_test.go` + `tests/testdata/scripts/checker_sim_test.go` — IMPROVE
Evidence: `scripts/checker_sim_test.go:105-106` skips the verdict assertion whenever no live dashboard answers, so the core exit-code claim can vanish.
Action: Point the checker at a loopback dashboard stub so live rows always exist and the verdict assertion runs.

### `scripts/e2e_gates_test.go` + `tests/testdata/scripts/e2e_gates_test.go` — KEEP
Evidence: `scripts/e2e_gates_test.go:167` asserts `t.Fatalf("758-test replica exited %d:\n%s", code, out)`.

### `scripts/finalgate/claims_test.go` + `tests/testdata/scripts/finalgate/claims_test.go` — KEEP
Evidence: `scripts/finalgate/claims_test.go:71` asserts `t.Fatalf("claims named only %d tests; the scan is wrong", len(named))`.

### `scripts/finalgate/fix5_10_latent_test.go` + `tests/testdata/scripts/finalgate/fix5_10_latent_test.go` — KEEP
Evidence: `scripts/finalgate/fix5_10_latent_test.go:41` asserts `t.Fatalf("malformed reply accepted as done: %s", tc.raw[:min(len(tc.raw), 160)])`.

### `scripts/finalgate/gaps_main_test.go` + `tests/testdata/scripts/finalgate/gaps_main_test.go` — KEEP
Evidence: `scripts/finalgate/gaps_main_test.go:97` asserts `t.Fatalf("COMPLETE exit code = %d, want 0", code)`.

### `scripts/finalgate/gaps_test.go` + `tests/testdata/scripts/finalgate/gaps_test.go` — KEEP
Evidence: `scripts/finalgate/gaps_test.go:78` asserts `t.Fatalf("ask = (%q, %v), want (%q, %v)", choice, conf, tc.want, tc.conf)`.

### `scripts/finalgate/main_test.go` + `tests/testdata/scripts/finalgate/main_test.go` — KEEP
Evidence: `scripts/finalgate/main_test.go:31` asserts `t.Fatal(internal/app/decision_bridge.go: no line contains "decide: ")`.

### `scripts/finalgate/metadata_test.go` + `tests/testdata/scripts/finalgate/metadata_test.go` — KEEP
Evidence: `scripts/finalgate/metadata_test.go:17` asserts `t.Fatal("claim set changed unexpectedly")`.

### `scripts/finalgate/so_shape_test.go` + `tests/testdata/scripts/finalgate/so_shape_test.go` — KEEP
Evidence: `scripts/finalgate/so_shape_test.go:48` asserts `t.Fatalf("ask = %q %v, want %q with confidence >= 0.9", choice, conf, tc.wantChoice)`.

### `scripts/recondigest/gaps_main_test.go` + `tests/testdata/scripts/recondigest/gaps_main_test.go` — KEEP
Evidence: `scripts/recondigest/gaps_main_test.go:26` asserts `t.Fatalf("child output = %q, want %q", out, want)`.

### `scripts/recondigest/gaps_test.go` + `tests/testdata/scripts/recondigest/gaps_test.go` — KEEP
Evidence: `scripts/recondigest/gaps_test.go:29` asserts `t.Fatalf("exit = %d, stderr = %q", code, errOut.String())`.

### `scripts/recondigest/main_test.go` + `tests/testdata/scripts/recondigest/main_test.go` — KEEP
Evidence: `scripts/recondigest/main_test.go:28` asserts `t.Fatal("exit = 0, want non-zero")`.

### `scripts/relay56/gaps_main_test.go` + `tests/testdata/scripts/relay56/gaps_main_test.go` — KEEP
Evidence: `scripts/relay56/gaps_main_test.go:34` asserts `t.Fatalf("handshake frame = %q, want an initialize frame with id 4", got)`.

### `scripts/relay56/gaps_test.go` + `tests/testdata/scripts/relay56/gaps_test.go` — KEEP
Evidence: `scripts/relay56/gaps_test.go:21` asserts `t.Fatalf("empty queue = %+v, want %+v", got, def)`.

### `scripts/relay56/main_test.go` + `tests/testdata/scripts/relay56/main_test.go` — KEEP
Evidence: `scripts/relay56/main_test.go:31` asserts `t.Fatalf("%s: fail=%d want %d", c.name, fail, c.want)`.

### `scripts/releasegate/config_value_test.go` + `tests/testdata/scripts/releasegate/config_value_test.go` — KEEP
Evidence: `scripts/releasegate/config_value_test.go:23` asserts `t.Fatalf("m1_approval_owner = %q, want %q", got, "alice")`.

### `scripts/releasegate/current_evidence_test.go` + `tests/testdata/scripts/releasegate/current_evidence_test.go` — KEEP
Evidence: `scripts/releasegate/current_evidence_test.go:92` asserts `t.Fatalf("fresh finalgate output omits %q:\n%s", want, body)`.

### `scripts/releasegate/fix4_26_release_gating_test.go` + `tests/testdata/scripts/releasegate/fix4_26_release_gating_test.go` — KEEP
Evidence: `scripts/releasegate/fix4_26_release_gating_test.go:74` asserts `t.Fatalf("exit code = %d, want %d\n%s", code, tc.wantCode, out)`.

### `scripts/releasegate/fix5_10_latent_test.go` + `tests/testdata/scripts/releasegate/fix5_10_latent_test.go` — KEEP
Evidence: `scripts/releasegate/fix5_10_latent_test.go:26` asserts `t.Fatalf("malformed reply accepted as PASS: %s", tc.raw[:min(len(tc.raw), 160)])`.

### `scripts/releasegate/gaps_main_test.go` + `tests/testdata/scripts/releasegate/gaps_main_test.go` — KEEP
Evidence: `scripts/releasegate/gaps_main_test.go:71` asserts `t.Fatalf("main output = %q, want PASS", out)`.

### `scripts/releasegate/gaps_test.go` + `tests/testdata/scripts/releasegate/gaps_test.go` — KEEP
Evidence: `scripts/releasegate/gaps_test.go:17` asserts `func TestGapScriptDecodeResponseUnknownFields(t *testing.T) {`.

### `scripts/releasegate/main_test.go` + `tests/testdata/scripts/releasegate/main_test.go` — KEEP
Evidence: `scripts/releasegate/main_test.go:18` asserts `func TestVerdict(t *testing.T) {`.

### `scripts/releasegate/tag_empty_test.go` + `tests/testdata/scripts/releasegate/tag_empty_test.go` — KEEP
Evidence: `scripts/releasegate/tag_empty_test.go:15` asserts `func TestRunRejectsEmptyReleaseTag(t *testing.T) {`.

### `scripts/verifykit/cmd/evidencecheck/freshness_test.go` + `tests/testdata/scripts/verifykit/cmd/evidencecheck/freshness_test.go` — KEEP
Evidence: `scripts/verifykit/cmd/evidencecheck/freshness_test.go:25` asserts `t.Fatalf("claim fingerprint = %q", fp)`.

### `scripts/verifykit/cmd/evidencecheck/main_test.go` + `tests/testdata/scripts/verifykit/cmd/evidencecheck/main_test.go` — KEEP
Evidence: `scripts/verifykit/cmd/evidencecheck/main_test.go:13` asserts `func TestCheckCurrentRejectsStalePin(t *testing.T) {`.

### `scripts/verifykit/hashpin_redirect_test.go` + `tests/testdata/scripts/verifykit/hashpin_redirect_test.go` — KEEP
Evidence: `scripts/verifykit/hashpin_redirect_test.go:14` asserts `t.Fatalf("SHA256Hex = %q, want %q", got, want)`.

### `scripts/verifykit/verifykit_test.go` + `tests/testdata/scripts/verifykit/verifykit_test.go` — KEEP
Evidence: `scripts/verifykit/verifykit_test.go:9` asserts `t.Fatalf("fingerprint = %s, want %s", got, want)`.
