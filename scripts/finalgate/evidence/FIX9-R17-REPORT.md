# FIX9 R17 report

Live duplicate MCP processes exposed an availability gap: only the process that won the bind served `127.0.0.1:8787`, and when it exited the surviving MCP had already given up on the port.

## Finding and verification

`internal/app/dashboard.go` (old code) listened once and returned on failure:

```go
ln, err := net.Listen("tcp", "127.0.0.1:"+port)
if err != nil {
	fmt.Fprintln(os.Stderr, "dashboard: not started:", err)
	return
}
```

With two live MCP processes on `-dashboard-listen 8787`, the loser printed `dashboard: not started: listen tcp 127.0.0.1:8787: bind: address already in use` and never served. Killing the owner closed the dashboard while a healthy MCP was still running, so the dashboard was not available for as long as MCP was.

System One gate (`/tmp/systemone_dashboard_takeover.json`): severity score `0.9849973716066684`, confidence `0.8954891323331519` (MEDIUM probability `0.9303260882221013`); the `fix` choice returned no verdict at `0.5758623912857894`, so normal reasoning applied against the explicit requirement that the dashboard stay up while MCP is up.

agent-lsp `find_references` for `startDashboardWithMCP`: `internal/app/dashboard.go`, `internal/app/dashboard_mcp_test.go`, `internal/app/main.go:59`, `internal/app/sim_gap_ui_test.go` — no production caller outside `main.go`; `get_diagnostics` on both changed files is empty.

## Fix

`startDashboardWithMCP` now keeps its synchronous first listen and, only when an explicit port is busy with `syscall.EADDRINUSE`, retries every `dashboardRetryInterval = 100 * time.Millisecond` in a goroutine until the caller's context is done or the listen succeeds; the successful listener is served by the same `serve` closure. Port `0` and every other error keep the previous immediate-failure behavior, and a non-loopback spec stays refused.

Added `TestMCPDashboardTakesOverBusyPort` in `internal/app/dashboard_mcp_test.go`: it holds a loopback port, starts the dashboard, proves nothing answers while the port is held, releases it, and waits for takeover. The probe uses `http.Client{Timeout: 100 * time.Millisecond}` because a plain `http.Get` against the held listener blocked until the test timeout.

## Verification

- `gofmt -w` on both changed Go files; `git diff --check` clean; `CGO_ENABLED=0 go vet ./internal/app` PASS; agent-lsp `get_diagnostics` empty for both files.
- Targeted: `CGO_ENABLED=0 go test ./internal/app -run 'TestMCPDashboard|TestSimGapUIDashboardBindsLoopbackOnly|TestMCPDashboardDiesWithItsProcess' -count=1 -timeout 2m -v` PASS.
- `CGO_ENABLED=0 go test ./... -count=1` PASS (`internal/app` 197.945s, `scripts` 114.319s, `scripts/asciiscan` 1.020s, `scripts/finalgate` 2.371s, `scripts/recondigest` 1.346s, `scripts/relay56` 9.095s, `scripts/releasegate` 3.057s).
- `CGO_ENABLED=1 go test -race ./internal/app -count=1` PASS (237.105s).
- The first full run failed `TestSimQ3` (`sim_q3_q4_test.go:133 report mislabels aes_sbox`): `docs/RAPOR.md` still pinned `0x8c94a0` while the rebuilt binary places the S-box at `0x8cd4a0`. The row was re-pinned and `go test ./internal/app -run TestSimQ -count=1` returned `ok 0.503s` before the full rerun above.
- Live takeover with two real binaries on port 8797 (`-transport tools -dashboard-listen 8797`): owner `health=200`; the loser logged `dashboard: port busy, waiting: ... address already in use` once and never `dashboard: not started`; after `SIGTERM` to the owner the listener PID was the loser's and `/api/health` returned `200`; after `SIGTERM` to the loser `/api/health` returned `000`.
- Rebuilt darwin artifact: sha `472c0247d4fc3d0ea4033eee40693d106be8193bb72ddcc2b100ee2da723aee2`, size `14051826`, `pclntab:11357`, gitoid `gitoid:blob:sha1:52efeb60270678d17725164a2e56b58ff6865813`; a second build to a different path produced the same sha.
- Linux fixture re-pinned: sha `fee7dc5ed702bf0183485147b9bcc53999e12b7c920a338a931bcf4e6be34696`, size `14563982`, gitoid `gitoid:blob:sha1:ced49197db24b2feef638e0cee12f83acc91def8`.
- `internal/app` test-function count is now 816; `K12.txt`, `FINALGATE-R9.txt`, `scripts/finalgate/main.go` K13 digest, CLAIMTEXT and `scripts/relay56/TRANSCRIPT.txt` were regenerated for the new artifact.

- Live install on the real port: installed binary sha `472c0247d4fc3d0ea4033eee40693d106be8193bb72ddcc2b100ee2da723aee2` (previous `64e8e6b1...` kept as `walsy-system1.pre-r17-20261205-235611`, config kept as `opencode.json.pre-r17-20261205-235611`). With the live MCP holding `127.0.0.1:8787`, a second R17 instance logged `dashboard: port busy, waiting` and, after `SIGTERM` to the live MCP, became the listener with `/api/health` `200`; OpenCode then respawned its MCP, which waited behind the standby and took over `8787` when the standby was stopped (`listener=77623`, `/api/health` `200`, `/` `200`). `system1_status` answers through the respawned MCP (providers OpenRouter / Evren System One / Nace Drex keyed, combo `clef` → `typesafe/jev-1.14` → `nace-ai/drex-v2.0`).

## Skipped / not verified

- Stage 9 (`scripts/releasegate`) stays opt-in and was not run: it needs approval metadata and a provider key.
- Browser click-through remains unavailable (`relay answered 401: Missing or invalid browse relay token`).
