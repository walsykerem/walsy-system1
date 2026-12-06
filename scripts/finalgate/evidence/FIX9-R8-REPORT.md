# fix9 R8 grepika e2e report

HEAD audited: `821ae0b6af4012813f2175361f931d6ba3933135` (R7 source and fixture pin).
Round verdict: NOT CLEAN at first pass — three MEDIUM blocking findings; all three fixed in this commit. R9 must be clean before the two-consecutive-clean verdict.
System One ecosystem approval stayed unavailable (`curl: (28)`, HTTP 000); AGENTS fallback used.

## Fresh read-only lanes

- provider/guard: `ses_dbbeea4b7ffe92roJBvd5J30Oc`
- transport: `ses_dbbeea4b7ffd9J32etaTv4LKUy`
- quality/chain: `ses_dbbeea4b6ffe7BdfUwPItdpwwK`
- evidence/CI: `ses_dbbeea4b5ffe07twfAXy3tVswG`

All lanes used grepika MCP for code reading and shell only for tests/commands. No lane committed or pushed.

## Blocking findings and fixes

MEDIUM 1 — `internal/app/route.go:316` gated redaction on `diffSecretKind(joined)`; `internal/app/diff_guard.go:242` checks only the first assignment and `:268` rejects values under six bytes, so `{"password":"abc"}` followed by a real token stayed intact. Fix: `scrubText` now applies `diffSecretAssign.ReplaceAllString` unconditionally plus the pattern loop. `internal/app/sim_r8_scrub_assign_test.go` pins placeholder-first, short-first, short-alone and spaced forms.

MEDIUM 2 — `internal/app/router_policy.go:494,:519-522` released the audit `flock` when `openAuditFile` returned, before `routerAudit` appended; a competing rotation could rename the live inode and lose the row. Fix: new `appendAuditLine` holds `auditFileMu` and the `flock` across open, rotate and append. `openAuditFile` keeps its signature for tests. `internal/app/sim_r8_audit_lock_test.go` proves append cannot interleave with a competing lock holder.

MEDIUM 3 — `internal/app/decision_bridge.go:170-190,:193-203,:205-207,:245-277` cached an empty prompt-set digest for an unsafe 0644 file; after restore to 0600, size/mtime/inode were unchanged, so the empty digest survived while real prompts were sent. Fix: `promptSetHash` uses strict `promptStamp()` so unsafe modes are never memoised. `internal/app/sim_r8_prompt_stamp_test.go` reproduces 0644→0600 and asserts recovery of the real digest.

LOW, non-blocking, left unchanged: evidence/CI noted `testdata/ci-linux/TODO.md:3-5` stale wording, K15 claim overstatement in `scripts/finalgate/main.go:51`, and `CHANGELOG.md:48` stale reference names; transport noted bounded writer/advisory/I/O latency tails, the intentional 30s silent-upstream cap, no SSE whole-body upstream, ~8MiB bounded per-conn buffering, synchronous audit/receipt I/O, ~9.6s worst advisory drain, and documented per-server `shortcut:`.

## Lane results

Evidence/CI CLEAN for HIGH/MEDIUM: R7 darwin pin rebuilt reproducibly to sha `6e3d4df04d2806d232b90ed4b2423d0c998b4f52154c8da508c734dd784b40e1`, size `14000450`, gitoid `gitoid:blob:sha1:2451f929aca89158610f7f51be5b62bd01a18f09`, pclntab `11341`; 803 tests at audit time; relay 28 PASS/0 FAIL; finalgate `AGGREGATE 0.8570`, `VERDICT COMPLETE 24/24`. Linux fixture was still the R5 pin until after this source change, which is expected.

Transport CLEAN for HIGH/MEDIUM: targeted race subset `ok 10.758s`, broad race `ok 264.847s`, repeat `-count=2` `ok 43.285s`, four fuzz targets all PASS. Quality/chain found the two MEDIUMs above. Provider/guard found the scrub MEDIUM and otherwise checked providers, combo, prompts, router, cache, decision items, SO endpoint/key selection, credential scoping, guards, diff secrets and receipt tails; `go test ./...` passed all packages there.

## Verification after fixes

- `CGO_ENABLED=0 go test ./internal/app -count=1` → `ok walsy-system1/internal/app` (EXIT=0)
- `CGO_ENABLED=0 go test -race ./internal/app -count=1` → `ok walsy-system1/internal/app` (EXIT=0)
- `CGO_ENABLED=0 go test ./scripts/finalgate ./scripts/recondigest ./scripts/relay56 ./scripts/asciiscan -count=1` → all ok after updating K17/K23 line citations shifted by the prompt fix
- Framing race failure under full load (`e2e_unix_stdio_test.go:179: forward not byte-identical: got 0 bytes want 65608`) did not reproduce in five isolated race runs; treated as load flake, not a source finding.
- Rebuilt darwin artifact sha `bba60e92046b34700abbf711204df29c66a35cb553fa7b2208af556424d44a15`, size `14000642`, gitoid `gitoid:blob:sha1:b33a4338beb8aca18ad772284c823d1ef33a17db`, pclntab `11344`
- `scripts/relay56/TRANSCRIPT.txt` → 28 PASS, 0 FAIL, `RELAY-OK`; harness sha `c1629ede27362090ecdd8a747df618c168907818d58e4876d861f2ab8f426da4`
- 806 `internal/app` test functions; `scripts/finalgate/evidence/K12.txt` is the verbatim successful verify transcript

Open: R9 fresh grepika round must be CLEAN for MEDIUM+ before the final two-consecutive-clean verdict. Linux fixture must be re-pinned from the CI artifact produced after this source commit.
