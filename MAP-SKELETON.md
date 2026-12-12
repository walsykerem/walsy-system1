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
