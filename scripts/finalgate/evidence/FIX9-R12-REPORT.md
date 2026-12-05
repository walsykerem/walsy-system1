# FIX9 R12 report

Scope: branch `fix9`, tree at `07a7c605c968bbab1f83e8611bed8f751687bec8`.
R12 is an evidence-only repair round. No source or binary changed. This tree is
not a final verdict: a fresh R12 rerun and R13 must both be fully clean.

## R12 HIGH — fixed

- Initial evidence lane rejected `scripts/finalgate/evidence/K12.txt`:
  `last lines are "EXIT=0\nEXIT=0", want a PASS n/10 verdict then EXIT=0`.
  The capture wrapper appended `EXIT=0` although `scripts/verify.sh` already
  emits it in its trap.
- Fix: regenerated K12 with a staging file and no wrapper-appended `EXIT`.
  Fresh authentic `bash scripts/verify.sh` transcript now ends once with
  `EXIT=0`; `TestShippedEvidenceSatisfiesGate` passes.
- `git diff --check` is clean. No Go files were edited in this round.

## Lane results

All four lanes are CLEAN for MEDIUM+ after the evidence fix. No HIGH or MEDIUM
source findings remain in scope. LOW observations below are non-blocking and
were left unchanged.

### Evidence

- `scripts/finalgate/evidence/K12.txt`: `app test functions: 813`,
  `lrecon digest: 2f5982da21ef58e1443ba07a664edbc8bb6da38e119d0ffa0328146c1c12c3b1`,
  `ascii clean: 280 files`, stage 9 `SKIP 9/10`, stage 10
  `PASS 9/10, skipped: 9`, single terminal `EXIT=0`.
- `go test ./scripts/releasegate -run '^TestShippedEvidenceSatisfiesGate$' -count=1 -v`: PASS.
- Parallel full-suite attempts briefly saw a dirty K12 file from the other
  lanes; serialized reruns passed. The tree now carries the regenerated K12.

### Transport

- CLEAN for MEDIUM+. Tests: `go test ./internal/app` 34.268s, full
  `go test ./internal/app` 277.388s, `go test ./scripts/relay56` 8.987s,
  targeted `-race` 110.028s — all ok.
- LOW: enforcing pin-drift check reads `soMode()/soAPIKey()/soOracleIdentity()` without
  `soConfigMu.RLock` at `internal/app/decision_bridge.go:1032`; `enforcingGate` called
  unlocked at `internal/app/transport_http.go:342`; `advisoryHooks` lacks ctx at
  `internal/app/transport_http.go:254-260`; non-deadline writer fallback leaves a
  goroutine at `internal/app/decision_bridge.go:1634-1643`; `scripts/relay56/main.go:178`
  uses unbounded `ReadString('\n')` and `:235` unbounded `cmd.Wait()`.

### Provider/guard

- CLEAN for MEDIUM+; no in-scope findings, including LOW.
- `CGO_ENABLED=0 go test ./...` failed only in `scripts/releasegate` because of the
  transient K12 mutation; `CGO_ENABLED=0 go test ./... -p 1 -count=1` passed all
  packages. Targeted guard tests and targeted race tests passed (2.856s / 4.293s).

### Quality/chain

- No HIGH/MEDIUM. Tests: `go test ./internal/app` 299.623s,
  `go test -race ./internal/app` 244.364s, targeted race 6.078s,
  `scripts/finalgate` 0.594s, `scripts/releasegate` 1.261s,
  `scripts/relay56` 4.950s, targeted registry/guard 1.282s — all ok. First full-race
  attempt hit the 120s harness timeout; rerun with a 600s deadline passed.
- LOW: lock discipline at `internal/app/decision_bridge.go:1032`; perm-blind
  `samePromptStamp` at `internal/app/decision_bridge.go:208-210` and
  `sameReceiptStamp` at `internal/app/receipt.go:97`; unbounded receipt archives at
  `internal/app/receipt.go:353`; FrameID reuse after rotation at
  `internal/app/receipt.go:714`; audit rename/truncate/append without `fsync` at
  `internal/app/router_policy.go:503-515`, `:565-595`; spurious dropped receipt at
  `internal/app/decision_bridge.go:907`; raw magic number at
  `internal/app/transport_unix.go:90`; half-open cap overshoot at
  `internal/app/router_policy.go:215-250`; doc drift between `docs/VERIFY.md:10` and
  `internal/app/decision_bridge.go:940-954`.

## CI fixture re-pin

- `Go tests` run `47536907717` and `Test bundle` run `47536907621` passed.
- `CI linux fixture freshness` run `47536907695` failed only because the R11
  source fix landed after the previous linux fixture pin:
  `linux fixture digest drift: build a98efcb6bcf7f732bd1b0c150207b9b5bcd9bc367e22db6b0e095d2f7b8e9807 vs pinned a17091ce1bea71171f67524da649cfb0ef9526d498eab72fc846f12d2c542303`.
- Re-pinned from that run's uploaded build across all three lockstep files:
  `testdata/ci-linux/walsy-system1.digest.json`,
  `testdata/ci-linux/evidence/build/walsy-system1.digest.json`, and
  `testdata/ci-linux/RAPOR.md`. Values: sha
  `a98efcb6bcf7f732bd1b0c150207b9b5bcd9bc367e22db6b0e095d2f7b8e9807`,
  size `14553412`, gitoid
  `gitoid:blob:sha1:6b8f7fc4eed51d847a492088e75c8af3f5f11373`.
- Local parity: `GOENV=off CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false`
  reproduces the same sha, size and gitoid. The default local `GOFLAGS`
  (`-tags=sqlite_fts5,sqlite_vec`) is not used by CI.
- No source or darwin binary changed; the K12 digest remains
  `2f5982da21ef58e1443ba07a664edbc8bb6da38e119d0ffa0328146c1c12c3b1`.

## Gate status

System One remained unavailable: correct shape
`{model:"clef",state:...,questions:...}` returned
`curl: (28) Operation timed out after 12011 milliseconds with 0 bytes received`,
HTTP 000. No System One approval verdict exists. Status is fallback-only; final
verdict remains blocked until System One approval or explicit acceptance of
fallback-only status.

## Required follow-up

Commit this report plus the regenerated K12, push only `fix9`, wait for CI, then
run two consecutive fresh grepika rounds (R12 rerun and R13). Both must be fully
clean for MEDIUM+ before any final verdict.
