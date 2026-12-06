# FIX9 R15 report

Branch `fix9` was still at R13 `6fbf804` locally and on `origin/fix9`; the R14 work existed only as uncommitted changes in this worktree. R14 and R15 are therefore committed together in this round.

## R14 carried forward

- `internal/app/gate.go`: failed System One candidates are marked bad and excluded from cheapest-known endpoint selection; `soRecordEndpoint` takes an `ok` flag and `soAskCandidate` records latency only for usable answers.
- `scripts/releasegate/main.go`: evidence freshness fails closed when a marker line exists but has trailing text; new `TestFinalgateEvidenceRejectsMalformedFreshnessLines`.
- Binary re-pinned: darwin sha `64e8e6b19c39ef141e2e151d3ab1e679b3d76c56a4eb8112377d6faecb418480`, size `14034930`, `pclntab:11352`; linux fixture sha `0da3939ef92bfba8576cb05cc6b27ffe600b41497958d1bda0592735592cbcb5`, gitoid `gitoid:blob:sha1:9a9f0fa581c689994cc78f26da57cfeec2f955c8`.

## R15 finding and fix

`scripts/verify.sh` stage 4 full race failed once under concurrent load:

```
--- FAIL: TestUxsFramingPartialReadsAndLargeFrame (0.10s)
    e2e_unix_stdio_test.go:179: forward not byte-identical: got 0 bytes want 65608
```

An independent full race in the same tree passed (`312.350s`); targeted `-race -count=5` also passed. Root cause: `bridgeStdio` (`internal/app/decision_bridge.go:1576-1589`) treats readers without `Len()` as streams and abandons them after a 100ms quiet window. `uxs_oneByteReader` (`internal/app/e2e_unix_stdio_test.go:19-34`) is finite but did not expose `Len()`, so under load its 65k one-byte reads could exceed the window before the frame was forwarded.

Fix: `uxs_oneByteReader` now exposes `Len() int`; the bridge classifies it as finite and waits for its reader to finish. Test-only change; no shipped binary, digest or evidence anchor changes.

System One gates: severity `score=0.8043276876950105`, confidence `0.38896794402684054` (<0.8, no verdict; MEDIUM probability 0.5926452960178937, normal-reasoning fallback). `fix_now` `go`, confidence `0.8678292426649026` (`go` probability 0.9339146213324513).

## Verification

- `gofmt -l internal/app/e2e_unix_stdio_test.go`: clean.
- `git diff --check`: clean.
- agent-lsp diagnostics on the changed file: empty.
- `CGO_ENABLED=1 go test -race ./internal/app -run '^TestUxsFramingPartialReadsAndLargeFrame$' -count=10`: PASS.
- Full `WALSY_VERIFY_LRECON=1 ./scripts/verify.sh` rerun: `app test functions: 815`, `lrecon digest: 64e8e6b19c39ef141e2e151d3ab1e679b3d76c56a4eb8112377d6faecb418480`, `lrecon kind: macho`, `ascii clean: 280 files`, `decision_items.json: OK`, `PASS 9/10, skipped: 9`, `EXIT=0`.

## Skipped / not verified

- GitHub Actions stage 9 (needs `RELEASE_APPROVAL`, `EVREN_API_KEY`, config `m1_approval_owner`).
- Browser click-through (browse relay token unavailable: `401: Missing or invalid browse relay token`).
- Fresh post-R15 agent round still required by the user's two-clean-round criterion.
