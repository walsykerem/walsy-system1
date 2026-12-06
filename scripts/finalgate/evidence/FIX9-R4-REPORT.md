# fix9 R4 round report — 2026-12-05

Baseline: `51f47b1a55bbc59ea6c25dfc26594c0a36d2206a` (fix9 R3, linux CI `47447950775` green).
Gate policy: MEDIUM+ blocks, LOW is non-blocking (m02362). Two consecutive clean grepika rounds required before the final verdict (m03215). Subagents fresh-only `9router/subagent`, grepika-only code reads, shell only tests/commands. No force/rebase/amend; push only `fix9`. System One endpoint unavailable (`curl: (28)`, HTTP 000), so all gates used the AGENTS fallback.

## Fresh audit lanes
- provider/guard: `ses_dbc956d9dffeYpw0mAwgGGIRnm` — no blocking finding, 2 LOW.
- transport: `ses_dbc95547bffeSeGxE3A3T7YV5Q` — NOT CLEAN: 1 HIGH + 3 MEDIUM.
- quality: `ses_dbc953acbffeNzVzIslthLZ65H` — NOT CLEAN: 2 MEDIUM.
- evidence/CI: `ses_dbc951f9cffe5cY9kCDdxjvTc5` — CLEAN except one MEDIUM stale digest wording in `CHANGELOG.md`.

## Blocking findings and fixes
- HIGH `internal/app/decision_bridge.go:1455-1466`: `waitClient` reset its timer on every ready frame, so a chatty client pinned `bridgeStdio` after upstream EOF. Fix: remove `ready`, single finite 100ms quiet window; `writeUpstreamFrame` calls `failWrite()` on timeout/error.
- MEDIUM `internal/app/decision_bridge.go:1396`: upstream writes to a `io.Pipe` had no deadline. Fix: `armWriteDeadline` for socket writers; 100ms goroutine fallback for writers without `SetWriteDeadline`.
- MEDIUM `internal/app/transport_unix.go:160`: no-upstream branch never refreshed the read deadline; active sessions died at accept+30s. Fix: `c.SetReadDeadline(time.Now().Add(httpReadTimeout))` before each `readFrame`.
- MEDIUM `internal/app/transport_unix.go:148-153`: one transient Accept error killed the listener and exited 0. Fix: retry temporary `net.Error` with 5ms backoff.
- MEDIUM `internal/app/router_policy.go:508-519`: concurrent audit rotation could rename/truncate the `.1` archive (`archive lost bytes: .1 size=0, original=8388640`). Fix: `auditFileMu sync.Mutex` locks the full open+rotate path.
- MEDIUM `internal/app/receipt.go:631-745`: cross-writer tail verify dropped `disk.frames`, chaining a duplicate decision point (`seq=4 want 3`). Fix: `if disk != c { c.frames = disk.frames }` after nil check.
- MEDIUM `CHANGELOG.md:18`, `:43`, `:45`: stale digest wording read as current. Fix: historical framing with pointer to `walsy-system1.digest.json`.

## Regression tests added
- `internal/app/sim_r4_transport_test.go`: `TestBridgeStdioChattyClientReturnsAfterUpstreamEOF`, `TestBridgeStdioUpstreamWriteTimeoutReleasesBridge`, `TestSimR4AcceptTransientErrorRetries`, `TestSimR4NoUpstreamRefreshesReadDeadline`.
- `internal/app/sim_r4_chain_test.go`: `TestSimR4AuditRotationPreservesArchive`, `TestSimR4ReceiptDedupAfterTail`.

## Verification
- `CGO_ENABLED=0 go vet ./internal/app` — ok.
- `CGO_ENABLED=0 go test ./internal/app -run 'TestBridgeStdio|TestUxs|TestServeUnix|TestSimR4|TestSimAuditHotpath|TestSimReceipt|R4' -count=1 -timeout 300s` — ok 7.275s.
- `CGO_ENABLED=0 go test -race ./internal/app -run 'TestBridgeStdio|TestUxs|TestServeUnix|TestSimR4|TestSimAuditHotpath|TestSimReceipt|R4' -count=1 -timeout 300s` — ok 16.211s.
- `CGO_ENABLED=0 go test ./internal/app -count=1 -timeout 10m` — ok 172.571s.
- `CGO_ENABLED=0 go test -race ./internal/app -count=1 -timeout 10m` — ok 242.433s.
- `GOFLAGS= CGO_ENABLED=0 go build -trimpath -buildvcs=false -o walsy-system1 ./cmd/walsy-system1` + lrecon: sha256 `4449fe54d2a7f3e7627bd3b0ba9512adba58c33522f5a2d2bcb8bde0497ed1fd`, size `14000386`, gitoid `gitoid:blob:sha1:352aa2112072f3504c938ab512a7a53b9f5f9d9e`, `pclntab:11340`.
- `CGO_ENABLED=0 go run ./scripts/relay56 > scripts/relay56/TRANSCRIPT.txt` — 28 PASS, 0 FAIL, `RELAY-OK`; shipped sha `4449fe54d2a7f3e7627bd3b0ba9512adba58c33522f5a2d2bcb8bde0497ed1fd`.
- `WALSY_VERIFY_LRECON=1 LRECON=/Users/keremurhan/.npm-global/bin/lrecon LRECON_SHA256=ab31a21a3d94619eb34dbd8bb60f3013bf8ee072ef5f1ac9ce68225435281219 scripts/verify.sh` — `EXIT=0`, `PASS 9/10, skipped: 9`, `app test functions: 797`, lrecon digest matches manifest, `ascii clean: 270 files`, `internal/app/decision_items.json: OK`. Stage 9 skipped only because `RELEASE_APPROVAL` is pending; no bare 10/10 PASS claimed.
- `CGO_ENABLED=0 go test ./scripts/finalgate ./scripts/releasegate ./scripts/relay56 -count=1` — ok.

## Round status
R4 is NOT a clean round: fresh audit found 1 HIGH + 6 MEDIUM, all fixed and regression-tested here. R4 code is not yet committed; commit/push and a fresh R5 grepika round are next. Two consecutive clean rounds (R5, R6) and System One approval remain required for the final clean verdict.
