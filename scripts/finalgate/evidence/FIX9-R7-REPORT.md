# fix9 R7 grepika e2e report

HEAD audited: `989839bb069c6dbb737a405b3199b66ac9f71d2f` (R5 source plus linux fixture re-pin).
Round verdict: NOT CLEAN at first pass — one MEDIUM blocking finding; fixed in this commit, R8 required for the second consecutive clean round.
System One ecosystem approval remained unavailable (`curl: (28)`, HTTP 000); AGENTS fallback used.

## Fresh read-only lanes

- provider/guard: `ses_dbc25d061ffeD9k2Nli4CVtQXF`
- transport: `ses_dbc25d061ffdAalAn8Fi6PjI1V`
- quality/chain: `ses_dbc25d060ffejHrQUT9oEg9T2Q`
- evidence/CI: `ses_dbc25d05effecZr3uyp7HWTvdQ`

All lanes used grepika MCP for code reading and shell only for tests/commands. No lane committed or pushed.

## Blocking finding and fix

MEDIUM — `internal/app/route.go:281-318` `scrubText` checked `diffSecretKind` (which includes `diffSecretAssign`) but its replacement loop at `route.go:306-310` applied only `diffSecretPatterns`. Quoted/JSON credential assignments such as `{"password":"quotedpass123"}` could survive `scrubText`, unlike `scrubUntrustedField` at `route.go:312-318`. Direct callers: `route.go:405`, `:436`, `:438`, `state.go:1061`, `decision_bridge.go:950`.

Fix: `scrubText` now also applies `diffSecretAssign.ReplaceAllString(joined, credentialWithheld)`. `internal/app/sim_r7_scrub_assign_test.go` asserts the quoted secret disappears while non-secret text remains.

LOW, non-blocking, left unchanged: `state.go:1061` writes unscrubbed `p.Name` into SO-bound prompt state. R7 quality LOW carryovers were map-order tie breaks and bounded-growth shortcuts in `ranking_trace.go`, `provenance.go`, `gate.go`, `transport_unix.go`, `logs.go`, `router_policy.go`, `attempt_guard.go`.

## Lane results

Evidence/CI CLEAN: darwin sha `dfc86ed4b29989baaec37c02c7b3e6af499f939b052b7da4eb3b46975ec8539d`, size `14000450`, gitoid `gitoid:blob:sha1:e87bc73bd69742fc33e93c08ac6980f29a827ad1`, pclntab `11341`; linux fixture sha `fb23ca806ac3e72f8083e352d9f6f4b67c514aa84cd3bf7ebe070c0feaee9eac`, size `14537358`; 802 tests; full app `ok 233.942s`; scripts `ok 212.112s`; relay 28 PASS/0 FAIL; finalgate `AGGREGATE 0.8570`, `VERDICT COMPLETE 24/24`.

Transport CLEAN. Quality/chain CLEAN for MEDIUM+; full race `ok 416.781s`. Provider/guard found the MEDIUM above and otherwise checked providers, combo, prompts, router, cache, decision items, SO endpoint/key selection, credential scoping, guards, diff secrets, and receipt tails.

## Verification after fix

- `CGO_ENABLED=0 go test ./internal/app -count=1 -timeout 10m` → `ok walsy-system1/internal/app 208.920s`
- `CGO_ENABLED=0 go test -race ./internal/app -count=1 -timeout 10m` → `ok walsy-system1/internal/app 274.201s`
- rebuilt darwin artifact sha `6e3d4df04d2806d232b90ed4b2423d0c998b4f52154c8da508c734dd784b40e1`, size `14000450`, gitoid `gitoid:blob:sha1:2451f929aca89158610f7f51be5b62bd01a18f09`, pclntab `11341`
- `scripts/verify.sh` with pinned lrecon → `EXIT=0`, `PASS 9/10, skipped: 9`, 803 tests, `lrecon digest matches manifest`, `ascii clean: 273 files`, `internal/app/decision_items.json: OK`
- `scripts/relay56/TRANSCRIPT.txt` → 28 PASS, 0 FAIL, `RELAY-OK`
- `K12.txt` is the verbatim successful verify transcript

Open: R8 fresh grepika round must be CLEAN for MEDIUM+ before the final two-consecutive-clean verdict. Linux fixture must be re-pinned from the next CI artifact after this source change.
