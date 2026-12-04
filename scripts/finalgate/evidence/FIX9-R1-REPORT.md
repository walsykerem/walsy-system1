# fix9 R1 — fresh grepika e2e + fixes

Branch: `fix9` (`1be63102fe618c2d4464742b4c2148887b7c1e0a`). Repo: `/Users/keremurhan/walsy-system1-fresh`.

## Gates

- Audit dispatch: `51d4e400-5c6c-4f51-a77f-33508f4d9732` — delegate go `0.9528014112970695`, fresh_only `0.9938969796741304`, all `0.9756117339248189`, checkout go `0.9681872165763705`, safe `0.9877098158318296`.
- Await audit results: `3e00bf39-ee59-4980-9892-3449cbd14e32` — go `0.965646581975363`.
- Fix dispatch: `d41e44e9-052e-4bfc-87ee-2df4739b911f` — dispatch go `0.9674450781745729`, fresh_only `0.9939443299508635`, all_blocking `0.9612753951876647`, mutating go `0.9747501014368714`, disjoint `0.9784465478998399`, commit_push no `0.9923510327107257`.
- Await fixer results: `a451b72c-cf81-41c1-85bc-65507848c52a` — go `0.9577496162081036`.
- Evidence re-pin: `8c371eb7-6a09-4020-a960-67d14b8682e7` — regenerate `0.9555975421938885`, safe go `0.940704979707373`, bootstrap go `0.8392850623555859`.
- Transcript/citation sync: `8aff317a-c426-4965-9a67-52133c48acd2` — go `0.9484788817606631`, evidence_only `0.9826109311442304`.

## Fresh grepika audit lanes (read-only, no edits)

| Lane | Session | Verdict |
|---|---|---|
| local link / unix / stdio / relay / HTTP transport | `ses_dbd7b1c1effermXfbjvax1dFJS` | FINDINGS: 1 HIGH, 2 LOW |
| providers / combo / prompts / platforms / router / cache / decision | `ses_dbd7b0a23ffewWDToSdb2igZnw` | FINDINGS: 2 MEDIUM, 1 LOW |
| guards / receipt / final audit / docs / evidence / CI | `ses_dbd7af89effemdEwVUqQPs7kbV` | FINDINGS: 2 MEDIUM, 1 LOW |
| quality / speed / concurrency / previously untried objects | `ses_dbd7ae53cffedW4HhH754Nf7EP` | CLEAN |

Audit tests passed (exact commands and results retained in `/tmp/fix9-r1-findings.md`): transport unit + race + relay56; router/provider/cache/decision unit + race; guard/receipt/evidence/CI unit + scripts; concurrency/timeout/config/protocol/unit race + benchmarks. Benchmarks: `BenchmarkFix4_01DecisionWithRouteOrder` 708366 ns/op, 37685 B, 440 allocs; `BenchmarkFix402CacheHit` 325.8 ns/op; `BenchmarkSOStateBuild/state_build` 40203 ns/op; `BenchmarkFix417SOConfigRead` 40847 ns/op.

## Blocking findings fixed

| Severity | Mechanism | Fix |
|---|---|---|
| HIGH | `internal/app/transport_unix.go:184` `bridgeStdio(c, c, up, up)` never closed `up`; 20 sessions grew proxy fds 10→30 | `defer up.Close()` after successful `dial()`; new `internal/app/sim_gap_upstream_close_test.go` with real AF_UNIX socketpair; non-vacuous check fails when defer removed |
| MEDIUM | `internal/app/gate.go:285` `soAPIKey()` matched hostname only; wrong port credential selected | `soAPIKeyFor(base)` uses `sameSOEndpoint(pr.Base, base)`; `soPool()` pairs `soSelectEndpoint()` base with `soAPIKeyFor(selected)`; new `internal/app/sim_so_key_scope_test.go` |
| MEDIUM | Same refactor stopped pairing endpoint key with advisory remote base | covered by `TestSOKeyScopeAdvisoryRemoteCandidate` |
| MEDIUM | `internal/app/receipt.go:250-276` truncated a complete valid tail on head/seq mismatch | after failed chain verify, return nil without writing when `lastReceiptLineParses(raw)`; new `internal/app/sim_receipt_tail_test.go` |
| MEDIUM | `internal/app/diff_guard.go:268-272` skipped any `$`-prefixed literal, accepting bcrypt/argon2 secrets | skip only `${...}` / `$UPPER_CASE` via `diffEnvRef`; new `internal/app/sim_diff_secret_test.go` |

## Fixer verification

- fd: `CGO_ENABLED=1 go test -count=1 -timeout 10m -run 'TestServeUnix|TestUxs|TestSimGap|TestUpstreamClose' ./internal/app` → ok 5.019s; race subset → ok 2.353s; `go vet ./internal/app` clean.
- key: `CGO_ENABLED=1 go test -count=1 -timeout 10m -run 'TestFix4_24|TestSim|TestSO|TestGate|TestCredential|TestProvider|TestRoute|TestSOKeyScope' ./internal/app` → ok 65.505s; race subset → ok 1.488s; `go vet ./internal/app` clean.
- receipt: `CGO_ENABLED=1 go test -count=1 -timeout 10m -run 'TestReceipt|TestRcp|TestLoadReceipt|TestAppendReceipt|TestReceiptTail|TestZZReceiptTail' ./internal/app` → ok 13.414s; race subset → ok 1.717s.
- secret: `CGO_ENABLED=1 go test -count=1 -timeout 10m -run 'TestDiff|TestGuard|TestLiteralSecret|TestDiffSecurity' ./internal/app` → ok 0.542s; race subset → ok 1.546s.
- Integration: `git diff --check` clean; `gofmt -l internal/app/*.go` empty; `internal/app` now has `772` `func Test` functions (was 763).

## Evidence sync

- `walsy-system1.digest.json` regenerated from the current build via `/Users/keremurhan/.npm-global/bin/lrecon --json`: `file_sha256=7c311cf256a5293f95d86bb584bf8d744fb3cac2b1999e3039ff94b0efde76ab`, `size=13964066`, `hash_bytes=13964066`, `gitoid:blob:sha1:2510a2c5f252c0f4ee53aa78082eb486762b600f`, `names=pclntab:11312`.
- Two `GOFLAGS= CGO_ENABLED=0 go build -trimpath -buildvcs=false` builds both produced `7c311cf256a5293f95d86bb584bf8d744fb3cac2b1999e3039ff94b0efde76ab`.
- `scripts/finalgate/main.go:49` K12 count updated to `772`; `scripts/finalgate/main.go:50` K13 sha updated to `7c311cf256a5293f95d86bb584bf8d744fb3cac2b1999e3039ff94b0efde76ab`; `scripts/finalgate/main.go:56` K19 citations shifted to `internal/app/diff_guard.go:51`, `:189`, `:217`, `:226`.
- `scripts/relay56/TRANSCRIPT.txt` regenerated: shipped hash `7c311cf256a5293f95d86bb584bf8d744fb3cac2b1999e3039ff94b0efde76ab`, 28 PASS / 0 FAIL, `RELAY-OK`.
- `docs/VERIFY.md:30` updated to current digest, size and pclntab. `scripts/finalgate/evidence/FIX8-STABILITY-REPORT.md:20` kept historical.
- CI hashpin equivalent checked: transcript harness hashes match `scripts/relay56/main.go` and `scripts/relay56/main_test.go`; transcript shipped sha = K13 sha = manifest `file_sha256`.

## LOW (non-blocking, per m02362)

No-upstream unix hard-cut at accept+30s; HTTP serve error exits 0; combo model fallback truncates slash names; finalgate per-claim answer type; `healthFingerprintWithEndpoint` re-reads prompts per receipt (speed P2); `flight.go` no cancellation; `toolsGateFrame` force-sets flags. Tracked for later rounds, not blockers.

## Integration verify

Command: `WALSY_VERIFY_LRECON=1 LRECON=/Users/keremurhan/.npm-global/bin/lrecon LRECON_SHA256=ab31a21a3d94619eb34dbd8bb60f3013bf8ee072ef5f1ac9ce68225435281219 scripts/verify.sh`.

Result: `EXIT=0`, `PASS 9/10, skipped: 9`. Stage 9 skipped only because `RELEASE_APPROVAL` is pending. `app test functions: 772`; `lrecon digest: 7c311cf256a5293f95d86bb584bf8d744fb3cac2b1999e3039ff94b0efde76ab`, `lrecon kind: macho`, `lrecon digest matches manifest`; `ascii clean: 254 files`; `internal/app/decision_items.json: OK`. Full authentic transcript copied to `scripts/finalgate/evidence/K12.txt`.

## Round verdict

R1 PASS. All HIGH/MEDIUM findings from fresh grepika lanes fixed; LOW findings remain non-blocking. Full verify is green with honest skip 9. No commit or push at time of writing.
