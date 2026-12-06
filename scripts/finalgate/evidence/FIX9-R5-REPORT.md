# fix9 R5 round report (2026-12-05)

Baseline: `b3888a46e624787713bce15fc000d240264d9c36`, clean `fix9` tree after R4 push. User objective (m03985/m04512/m04543): fresh grepika e2e with parallel agents until two consecutive clean rounds, all MEDIUM+ fixed, unit/simulation tests, quality/speed, report before commit, push only `fix9`, System One + grepika approved. Constraints: MEDIUM+ blocking, LOW non-blocking (m02362); fresh `9router/subagent` only; subagents read code via grepika only and use shell only for tests/commands; no force/rebase/amend; round report before commit.

## Fresh audit lanes

Launched at `b3888a4`:

- provider/guard: `ses_dbc593a56ffeW01u2RPtDzpiiP` — CLEAN; full `-race` hit SIGTERM after ~3 min with no failures, targeted race green.
- transport: `ses_dbc593a55ffeA7mIeHTPgJWta7` — NOT CLEAN: 2 MEDIUM.
- quality/chain: `ses_dbc593a55ffd3Ues8MGSbfkXf5` — NOT CLEAN: 2 MEDIUM; 3 LOW non-blocking.
- evidence/CI retry: `ses_dbc4fd116ffeaOW6Ycoh0O3UMG` — CLEAN apart from expected linux fixture drift.

System One endpoint remained unavailable (`curl: (28)`, HTTP 000), so gates used AGENTS.md fallback. No System One approval verdict was obtained.

## Blocking findings and fixes

1. MEDIUM — partial frames forwarded on non-EOF errors in `internal/app/decision_bridge.go` client/server read loops (`near :1361-1362, :1389-1394, :1421-1422, :1426`). Fixed by forwarding/delivering only `len(frame) > 0 && (err == nil || err == io.EOF)`; non-EOF partial frames are discarded. Regression tests in `internal/app/sim_r5_transport_test.go`.
2. MEDIUM — dial-failure drain in `internal/app/transport_unix.go` (`near :187-196`) had no fresh deadline, so an open idle client held one of 64 slots for ~30s. Fixed with one explicit 100ms read deadline before `io.Copy`, never refreshed. Shortcut: fixed 100ms drain window; increase if a client needs a longer in-flight drain.
3. MEDIUM — audit rotation in `internal/app/router_policy.go:458-462,495-543` used only an in-process mutex, so processes sharing `~/.walsy-system1/audit.jsonl` could clobber `.1`. Fixed with an exclusive cross-process `flock` on `<audit path>.lock` spanning open+rotation, alongside the existing mutex.
4. MEDIUM — `receiptChain.frames` in `internal/app/receipt.go:701-709,743-749` retained archived FrameIDs forever in a long-lived process. Fixed by resetting the map to a fresh one on rotation; on-disk segment unchanged. Regression tests in `internal/app/sim_r5_chain_test.go`.

Non-blocking findings left unchanged: prompt snapshot same-size/same-mtime identity, hot-path `Lstat`, and documented `soAPIKey`/`soEndpoint` lock gap.

Evidence-only finding: linux fixture at `b3888a4` still pinned the R3 runner; manual CI `47457631709` failed as expected and published `ci-linux-build`. Re-pin deliberately deferred until after this source fix so the next artifact matches the final tree.

## Verification

- `CGO_ENABLED=0 go vet ./internal/app` — ok.
- `CGO_ENABLED=0 go test ./internal/app -count=1 -timeout 10m` — ok, 174.802s.
- `CGO_ENABLED=0 go test -race ./internal/app -count=1 -timeout 10m` — ok, 240.678s.
- Fresh targeted suites from both fixers — ok (non-race and race).
- Rebuild: `GOFLAGS= CGO_ENABLED=0 go build -trimpath -buildvcs=false -o walsy-system1 ./cmd/walsy-system1` + pinned `lrecon --json`: sha256 `dfc86ed4b29989baaec37c02c7b3e6af499f939b052b7da4eb3b46975ec8539d`, size `14000450`, gitoid `gitoid:blob:sha1:e87bc73bd69742fc33e93c08ac6980f29a827ad1`, `pclntab:11341`.
- `CGO_ENABLED=0 go run ./scripts/relay56 > scripts/relay56/TRANSCRIPT.txt` — 28 PASS, 0 FAIL, `RELAY-OK`; timestamp `2026-12-05T01:03:16Z`; relay56-test sha `c043ad2d4fca033c97f1b40e2719ea3cea8ec92d254fac80a7ca0d300d44d26c`.
- `WALSY_VERIFY_LRECON=1 ... scripts/verify.sh` — `EXIT=0`, `PASS 9/10, skipped: 9`, `app test functions: 802`, `lrecon digest: dfc86ed4…`, `lrecon digest matches manifest`, `ascii clean: 272 files`, `internal/app/decision_items.json: OK`. Authentic output copied to `scripts/finalgate/evidence/K12.txt`.
- `CGO_ENABLED=0 go test ./scripts/finalgate ./scripts/releasegate -count=1` — ok.

## State

R5 is NOT CLEAN for the two-consecutive-clean requirement because fresh lanes reported blocking findings and fixes were applied after them. Do not claim final approval until a fresh R6 audit at the post-fix commit is CLEAN and a subsequent fresh round is also CLEAN, CI linux fixture is re-pinned from the authoritative artifact, and System One gates approve or are explicitly recorded as unavailable with AGENTS.md fallback.
