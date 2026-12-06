# fix9 — round 3 report

Status at write time: all MEDIUM+ source findings from R3 are fixed and the evidence chain matches the tree. No R3 commit yet. Two consecutive clean grepika rounds (R4 and R5) and the linux CI fixture re-pin are still required before a final clean verdict.

## Audit inputs

Four fresh grepika-only `9router/subagent` lanes audited provider+guard, transport, quality and evidence/CI at `ee2ecaf`.

| Lane | Severity | Finding |
| --- | --- | --- |
| provider+guard | MEDIUM | enforcing `WALSY_SO_ENDPOINT` equivalent spelling returned raw value; `soPool` exact comparison emptied the pool and denied every tool call (`internal/app/gate.go:65-68`, `:523`, `:596-600`, `internal/app/route.go:698-701`) |
| provider+guard | MEDIUM | destructive-command regex excluded backtick delimiter; `` `rm -rf /` `` bypassed `diff-dangerous-command` (`internal/app/diff_guard.go:53`, `:219-220`) |
| transport | HIGH | `bridgeStdio` teardown hung on a failed client writer; `readLoop` ignored `writeFailed` and `waitClient`'s timer reset on every `ready` frame, pinning 64 unix slots/fds and blocking shutdown (`internal/app/decision_bridge.go:1353-1354`, `:1396-1399`, `:1459`) |
| quality | MEDIUM | `loadPrompts()` reread `prompts.json` per decision (`internal/app/state.go:876-905`) |
| quality | MEDIUM | receipt store used unbounded `io.ReadAll` and never rotated (`internal/app/receipt.go:296`) |
| quality | MEDIUM | `routerAudit` did 7–8 syscalls per frame (`internal/app/router_policy.go:406-487`) |
| quality | MEDIUM | prompt save/add/remove were unsynchronised read-modify-write (`internal/app/state.go:855-871`, `:938-953`, `:956-970`) |
| evidence/CI | HIGH | checked-in `scripts/relay56/TRANSCRIPT.txt:5` still recorded the R1 shipped sha while K13 and the manifest recorded the R2 sha; hashpin workflow deterministically failed (`scripts/finalgate/main.go:50`, `walsy-system1.digest.json`, `.github/workflows/relay-transcript-hashpin.yml:53-60`) |

LOW findings (non-blocking by m02362): raw endpoint candidates, false-positive header-secret match, oversized-frame drain, dedupe normalisation, stale report lines, in-place stamp bypass, cross-process prompt invalidation, frame-dedup not carried across receipt archives, health fingerprint allocs, audit rotation race.

## Fixes applied

- `internal/app/gate.go`: enforcing branch canonicalises any `sameSOEndpoint`-equivalent spelling to `soEndpointDefaultBase`; advisory returns raw `v`.
- `internal/app/diff_guard.go`: destructive-command delimiter class now includes backtick (`\x60`) and the comment explains raw/shell substitution wrapping.
- `internal/app/decision_bridge.go`: `readLoop` checks `<-writeFailed`, upstream write failure calls `failWrite()` and breaks, and `waitClient` breaks on `<-writeFailed`.
- `internal/app/state.go`: `promptSnapshot` caches `prompts.json` by path + `os.FileInfo`; `promptsMu` serialises full save/add/remove read-modify-write; corrupt JSON is never cached.
- `internal/app/receipt.go`: 8 MiB store cap with bounded reads and in-place rotation to `receipt.chain.<baseSeq>.archive`; chain continuity resumes from the rotated header. `shortcut:` notes the frame-dedup set is not carried across archives.
- `internal/app/router_policy.go`: audit directory cached per HOME with one `ENOENT` retry; pre-open `Lstat` and unconditional `Chmod` removed; `O_NOFOLLOW|O_NONBLOCK` + regular-file proof retained.
- `internal/app/e2e_unix_stdio_test.go`: `TestUxsServeUnixConcurrentClientsAndFreedSlot` closes a channel when the listener goroutine exits, removing a TempDir-cleanup flake.
- New simulation tests: `internal/app/sim_so_endpoint_path_test.go`, `internal/app/sim_destructive_flag_test.go`, `internal/app/sim_write_failed_teardown_test.go`, `internal/app/sim_state_prompt_concurrency_test.go`, `internal/app/sim_receipt_rotation_test.go`, `internal/app/sim_audit_hotpath_test.go`.
- Evidence refresh: `scripts/finalgate/main.go` K12 count `791`, K13 sha `8f1fe06b4df2c7f7590191f884735eb199e673c1793a6ccf5e5abe63ef4e3ac3`; `docs/VERIFY.md`, `walsy-system1.digest.json`, `scripts/relay56/TRANSCRIPT.txt` and `scripts/finalgate/evidence/K12.txt` regenerated. `scripts/finalgate/evidence/FIX9-R2-REPORT.md` now marks its R2 evidence numbers as historical and records the green linux CI run `47438103998`.

## Verification

- `gofmt -l internal/app/*.go` — no output.
- `CGO_ENABLED=0 go vet ./internal/app` — no output.
- `CGO_ENABLED=0 go test ./internal/app -count=1` — ok 143.601s.
- `CGO_ENABLED=0 go test -race ./internal/app -count=1` — ok 179.357s.
- Focused `-race` sim runs — all PASS, including failed-writer teardown, write deadline, redirect refusal, receipt tail, endpoint canonicalisation and destructive flags.
- `CGO_ENABLED=0 go test ./internal/app -run 'TestUxsServeUnixConcurrentClientsAndFreedSlot' -count=5` — ok 1.708s.
- `CGO_ENABLED=0 go run ./scripts/relay56 scripts/relay56/TRANSCRIPT.txt` — 28 PASS, 0 FAIL, `RELAY-OK`; shipped sha `8f1fe06b4df2c7f7590191f884735eb199e673c1793a6ccf5e5abe63ef4e3ac3`.
- `WALSY_VERIFY_LRECON=1 LRECON=/Users/keremurhan/.npm-global/bin/lrecon LRECON_SHA256=ab31a21a3d94619eb34dbd8bb60f3013bf8ee072ef5f1ac9ce68225435281219 scripts/verify.sh` — `EXIT=0`, `PASS 9/10, skipped: 9`; `app test functions: 791`; `lrecon digest: 8f1fe06b4df2c7f7590191f884735eb199e673c1793a6ccf5e5abe63ef4e3ac3`; `lrecon kind: macho`; `lrecon digest matches manifest`; `ascii clean: 268 files`; `internal/app/decision_items.json: OK`; `scripts/releasegate` ok. Stage 9 skipped only because `RELEASE_APPROVAL` is pending. Authentic transcript saved as `scripts/finalgate/evidence/K12.txt`.
- `CGO_ENABLED=0 go test ./scripts/finalgate ./scripts/releasegate -count=1` — both ok.

## Gates

System One endpoint was unavailable across R3 (`curl: (28)`, HTTP `000` for the fix gate and all retries), so R3 fix dispatch and final evidence used the AGENTS.md fallback: preserve exact state and do not claim a model verdict. Earlier passing gate ids remain in `FIX9-R1-REPORT.md`.

No force, rebase or amend. Push target only `fix9`.

## Remaining

- Commit R3 source and evidence in a normal commit, then push `fix9`.
- Re-pin the linux CI fixture from the authoritative runner artifact and push a second normal commit.
- Run R4 and R5 fresh grepika lanes and require two consecutive clean rounds before a final clean verdict (m03215).
