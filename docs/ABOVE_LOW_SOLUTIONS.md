# Above-Low Findings Solutions

Source findings: `docs/ABOVE_LOW_FINDINGS.md` (75 findings). Each solution is grepika-mapped to the current tree and gated by System One (`Cloudflare/clef`) with choice `go` and confidence >= 0.8.

- Findings covered: 75/75
- System One approved: 75/75
- Gate model: `Cloudflare/clef` via `/v1/systemone`

## Approval summary

| ID | Batch | System One | Confidence |
| --- | --- | --- | --- |
| N1 | b2 | go | 0.8298 |
| N2 | b8 | go | 0.9553 |
| N3 | b8 | go | 0.8594 |
| R1-1 | b7 | go | 0.8217 |
| R1-2 | b7 | go | 0.9248 |
| R1-3 | b7 | go | 0.9069 |
| R1-6 | b7 | go | 0.8531 |
| R15-1 | b2 | go | 0.9259 |
| R15-2 | b2 | go | 0.9512 |
| R21-1 | b3 | go | 0.8025 |
| R21-2 | b3 | go | 0.8526 |
| R22-1 | b2 | go | 0.8052 |
| R27-1 | b5 | go | 0.8798 |
| R3-H1 | b1 | go | 0.8505 |
| R3-H2 | b1 | go | 0.8375 |
| R5-1 | b7 | go | 0.8816 |
| R8-1 | b5 | go | 0.8798 |
| N10 | b5 | go | 0.9323 |
| N4 | b1 | go | 0.8604 |
| N6 | b1 | go | 0.9294 |
| N7 | b5 | go | 0.8688 |
| N9 | b1 | go | 0.8649 |
| R1-4 | b4 | go | 0.9360 |
| R1-5 | b4 | go | 0.8982 |
| R10-1 | b2 | go | 0.9521 |
| R10-2 | b3 | go | 0.8579 |
| R11-1 | b5 | go | 0.8599 |
| R12-1 | b7 | go | 0.8494 |
| R13-1 | b4 | go | 0.9251 |
| R13-2 | b4 | go | 0.8018 |
| R14-1 | b5 | go | 0.8205 |
| R15-3 | b2 | go | 0.8986 |
| R15-4 | b2 | go | 0.9784 |
| R16-1 | b2 | go | 0.9016 |
| R17-1 | b2 | go | 0.9414 |
| R18-1 | b3 | go | 0.8854 |
| R19-1 | b4 | go | 0.8982 |
| R19-2 | b4 | go | 0.9396 |
| R19-3 | b4 | go | 0.9155 |
| R2-E1 | b6 | go | 0.9372 |
| R2-E2 | b6 | go | 0.8079 |
| R2-F1 | b6 | go | 0.8025 |
| R2-F2 | b6 | go | 0.8450 |
| R2-F3 | b6 | go | 0.9242 |
| R2-F4 | b6 | go | 0.9174 |
| R21-3 | b3 | go | 0.9041 |
| R22-2 | b2 | go | 0.8762 |
| R23-1 | b5 | go | 0.8120 |
| R23-2 | b1 | go | 0.9302 |
| R23-3 | b6 | go | 0.8798 |
| R25-1 | b4 | go | 0.9521 |
| R25-2 | b4 | go | 0.8634 |
| R26-1 | b5 | go | 0.8803 |
| R27-2 | b5 | go | 0.8850 |
| R27-3 | b5 | go | 0.8381 |
| R27-4 | b5 | go | 0.8393 |
| R27-5 | b5 | go | 0.9236 |
| R28-1 | b3 | go | 0.8211 |
| R3-H3 | b1 | go | 0.8375 |
| R3-H4 | b1 | go | 0.8816 |
| R3-H5 | b1 | go | 0.8629 |
| R3-H6 | b1 | go | 0.9142 |
| R3-J1 | b1 | go | 0.9348 |
| R5-2 | b7 | go | 0.8749 |
| R5-3 | b7 | go | 0.9126 |
| R5-4 | b7 | go | 0.9133 |
| R7-1 | b4 | go | 0.9429 |
| R7-2 | b4 | go | 0.9603 |
| R8-2 | b1 | go | 0.9110 |
| R9-1 | b8 | go | 0.8494 |
| R9-2 | b8 | go | 0.8735 |
| R9-3 | b8 | go | 0.9517 |
| N8 | b2 | go | 0.8634 |
| R10-3 | b2 | go | 0.9667 |
| R15-5 | b2 | go | 0.9351 |

## Solutions

## N1

### Finding

Router V2 ignores the live policy and treats an empty rollout mode as enabled.

### Grepika map

`internal/app/route.go` route path; `internal/app/router_v2_policy.go` DefaultRouterPolicy, SelectRollout, ValidateRouterPolicy, UnmarshalJSON; `internal/app/router_v2_runtime.go` LiveRouterPolicy.

### Current state

At HEAD, `route.go:627` already calls `LiveRouterPolicy()`, so the live policy is wired. Remaining defect: `SelectRollout` treats `r.Mode == ""` as enabled, `ValidateRouterPolicy` accepts `""` beside `off`, and `DefaultRouterPolicy` has an empty rollout mode. A missing rollout mode silently enables V2.

### Solution

In `internal/app/router_v2_policy.go`, make `DefaultRouterPolicy()` return `RouterRollout{Mode: "percent", Percent: 100}`. In `SelectRollout`, remove `""` from the enabling switch so only `"shadow"` and `"percent"` enable V2. In `ValidateRouterPolicy`, accept only `off`, `shadow`, `percent`. Add `(*RouterPolicy).UnmarshalJSON` using `json.Decoder` with `DisallowUnknownFields`, treating absent or `null` rollout as `Mode="percent"`, `Percent=100`. Keep `route.go:627` calling `LiveRouterPolicy()`.

### Test

`TestEmptyRolloutModeIsOff` in `internal/app/sub14_r17_r18_r22_test.go`. Assert `SelectRollout(p.Rollout, "req") == false` after setting `p.Rollout.Mode = ""`; assert `ValidateRouterPolicy(p) != nil`; unmarshal `{"version":2}` and assert `legacy.Rollout.Mode == "percent"` and `legacy.Rollout.Percent == 100`.

### Verify

`go test ./internal/app -run 'TestEmptyRolloutModeIsOff|TestRouter' -count=1`

**System One approval.** choice=`go` confidence=`0.8298` approved=`yes`

## N2

### Finding
V1 route.go ran `_ = askSO(state)` as a Layer 1 probe and discarded the answer, then asked SO again for the real decision, doubling latency and cost on every admitted request.

### Grepika map
- grepika search `route.go askSO discarded Layer 1` -> `internal/app/gate.go`, `internal/app/decision_bridge.go`, `docs/SO_ROUTER_MUST_HAVES.md`.
- grepika search `routeV2Guarded` -> `internal/app/route.go:627`, `internal/app/router_v2_guards.go:7`.
- Code check: `grep -n 'askSO' internal/app/route.go` -> only `internal/app/route.go:642` (`d = askSO(state)`), and the result is passed to `routeDecision` at line 649.

### Current state
Fixed. The discarded `_ = askSO(state)` at route.go Layer 1 is gone. `route` calls V2 once, then calls the shared memoized ask for a registry item or `askSOWith` for a free-form state, and passes the single returned `soDecision` to `routeDecision`. Regression test `TestAboveLowN2RouteUsesSOAnswer` in `tests/testdata/internal/app/fix14_test.go` asserts one SO POST and a covered `yes` decision.

### Solution
No production change. Keep the single Layer 1 SO call and the `d = askSO(state)` result used by `routeDecision`. Add regression test `TestAboveLowN2RouteUsesSOAnswer` in `tests/testdata/internal/app/fix14_test.go`: set `WALSY_ROUTER_V2=off`, start an httptest SO stub that counts POSTs and returns a valid `yes` choice, set `WALSY_SO_MODE=advisory`, call `route` on a label-shaped state `{"prompt":"hello","need_label":true}`, and assert stub count is 1 and the returned result has `Label == "yes"` with covered decision rather than pass-through.

### Test
`TestAboveLowN2RouteUsesSOAnswer` in `tests/testdata/internal/app/fix14_test.go`, asserting one SO POST and result Label `yes`.

### Verify
`go test ./internal/app -run '^TestAboveLowN2RouteUsesSOAnswer$' -count=1`

**System One approval.** choice=`go` confidence=`0.9553` approved=`yes`

## N3

### Finding
Shadow mode asks SO up to three times: once in `routeV2Select`, once again in `observeShadow` when a shadow policy is set, and once more in V1 `route.go` after `routeV2Guarded` returns `false` for shadow.

### Grepika map
- grepika search `memoizeRouterAsk` -> `internal/app/router_v2_wire.go:125-144` (`memoizeRouterAsk`) and `tests/testdata/internal/app/router_v2_types_test.go:522`.
- grepika search `routeV2Select observeShadow` -> `internal/app/router_v2_wire.go:249` (`routeV2Select`), `:302` (`observeShadow`), `:374` (`routerSOScore`).
- grepika search `routeV2Guarded` -> `internal/app/route.go:627`, `internal/app/router_v2_guards.go:7`.
- Code check: `internal/app/gate.go:441` (`askSO`), `:509` (`askSOQ`), `:812` (`askSOQOnce`).

### Current state
Fixed. `route` builds one memoized ask per request before the V2 block and shares it across V2 real, V2 shadow and V1 fallthrough (`askSOWith` routes the V1 generic question through the same cache). `TestAboveLowN3ShadowMemoizesSOAsk` in `tests/testdata/internal/app/fix14_test.go` asserts one SO POST in shadow mode.

### Solution
Create one memoized ask per request in `route` and share it across V2 real, V2 shadow and V1 fallthrough. In `internal/app/gate.go` add `askSOWith(state string, ask func(string, soQuestion) soDecision) soDecision` containing the current `askSO` body after the `need_label` check, using `ask(state, q)` instead of `askSOQ(state, q)`; keep `askSO(state)` as `askSOWith(state, askSOQ)`. In `internal/app/route.go` in `route`, before the V2 block create `ask := memoizeRouterAsk(askSOQ)`, pass `ask` to `routeV2Guarded` replacing `askSOQ`, replace `d = askSOQ(state, q)` with `d = ask(state, q)`, and replace `d = askSO(state)` with `d = askSOWith(state, ask)`. This makes `memoizeRouterAsk` cover real V2 selection, `observeShadow`, and V1 with one shared cache keyed by state and question. Add test `TestAboveLowN3ShadowMemoizesSOAsk` in `tests/testdata/internal/app/fix14_test.go`: with `withGoroutineHome(t)`, set `WALSY_ROUTER_V2=on`, write a temp policy JSON with `rollout.mode=shadow` and set `WALSY_ROUTER_POLICY`, start a counting SO httptest stub returning a valid choice, set `WALSY_SO_MODE=advisory`, call `route` once with `{"prompt":"hello","need_label":true}`, and assert stub POST count is 1.

### Test
`TestAboveLowN3ShadowMemoizesSOAsk` in `tests/testdata/internal/app/fix14_test.go`, asserting SO POST count `1` in shadow mode.

### Verify
`go test ./internal/app -run '^TestAboveLowN3ShadowMemoizesSOAsk$' -count=1`

**System One approval.** choice=`go` confidence=`0.8594` approved=`yes`

## R1-1

### Finding
Evidence K12 was stale against the live tree: old transcript recorded 956 app test functions, 232 ASCII files, and an old inputs digest while the tree had 1064, 256, and a different inputs digest. `TestK12ClaimQuotesLiveTestCount` and `TestShippedEvidencePresentAndCurrent` failed.

### Grepika map
- `scripts/finalgate/evidence/K12.txt` is the recorded `scripts/verify.sh` transcript.
- `scripts/verifykit/facts.go:249` `ValidateK12Freshness` reads the manifest digest, counts app tests, and computes `AppInputDigest`.
- `scripts/verifykit/cmd/evidencecheck/main.go:52` `checkTranscript` validates K12.
- `scripts/releasegate/main_test.go` `TestShippedEvidencePresentAndCurrent` calls `checkEvidence(root)` on shipped evidence.

### Current state
Fixed. `scripts/finalgate/evidence/K12.txt:17` records `app test functions: 1064`, `:18` records `inputs sha256: 664479b904920f057a33a62a2170b34e782726e9a117d135cbc287942b43765f`, `:20` records `artifact digest: 3a457f68fce064154aeae05b6178d490cccc4f3494f9ea3a8e75094f7aea2cdc`, and `:23` records `ascii clean: 256 files`. `ValidateK12Freshness` at `scripts/verifykit/facts.go:249-296` verifies digest, test count, and inputs digest against the current tree. `go run ./scripts/verifykit/cmd/evidencecheck` exits 0 with `evidence pins: OK (24 claims, fingerprint e9804c91555ad9bd70ea56a00dc8697ee2f5ec777708dce525a9b0bb662012e7)`.

### Solution
No production code change. Preserve the existing guard. Refresh K12 only after a complete `scripts/verify.sh` run on the changed tree; do not hand-edit its counts or digest.

### Test
Guard: `tests/testdata/scripts/verifykit/cmd/evidencecheck/main_test.go:107` `TestCheckTranscriptRejectsStaleK12Freshness`. It asserts `checkTranscript(root, path)` succeeds on current evidence, and asserts stale digest returns error containing `evidence stale: K12.txt digest`, stale count returns `evidence stale: K12.txt records 2 app test functions`, and stale inputs returns `evidence stale: K12.txt inputs sha256`. Also `tests/testdata/scripts/releasegate/main_test.go:839` `TestShippedEvidencePresentAndCurrent` asserts `checkEvidence(root) == nil` and `FINALGATE-R9.txt` is unchanged.

### Verify
`go test ./scripts/verifykit/cmd/evidencecheck -run TestCheckTranscriptRejectsStaleK12Freshness -count=1 && go test ./scripts/releasegate -run TestShippedEvidencePresentAndCurrent -count=1 && go run ./scripts/verifykit/cmd/evidencecheck`. Observed evidencecheck exit 0 with `evidence pins: OK (24 claims, fingerprint e9804c91555ad9bd70ea56a00dc8697ee2f5ec777708dce525a9b0bb662012e7)`.

**System One approval.** choice=`go` confidence=`0.8217` approved=`yes`

## R1-2

### Finding
`FINALGATE-CURRENT.txt` recorded a `cited sha256` that no longer matched the cited tree, so evidence checking reported a stale pin.

### Grepika map
- `scripts/finalgate/main.go:595` `runMetadata` calls `verifykit.CitedDigest` and prints `cited sha256` at `:602`.
- `scripts/verifykit/cited.go:18-56` `CitedDigest` hashes every cited file.
- `scripts/verifykit/cmd/evidencecheck/main.go:44` `checkCurrent` verifies the current transcript.
- `scripts/finalgate/evidence/FINALGATE-CURRENT.txt:4` stores the current cited hash.

### Current state
Fixed. `scripts/finalgate/evidence/FINALGATE-CURRENT.txt:4` records `cited sha256: dd2575b59c36c294e7b2e212da01511d21e94e685646a13a59e2d881c83317d2`, matching the current `CitedDigest` computation over current claims. `evidencecheck` passes.

### Solution
No production code change. Preserve the existing guard. Regenerate `FINALGATE-CURRENT.txt` with a real finalgate run after any cited file changes.

### Test
Guard: `tests/testdata/scripts/verifykit/cmd/evidencecheck/freshness_test.go:50` `TestGECurrentEvidenceRejectsStaleCitedDigest`. It asserts `checkCurrent(path, claims, fp, root)` succeeds while cited `internal/app/app.go` contains `// one`, then after rewriting it to `// two` asserts error contains `cited sha256`. Also `tests/testdata/scripts/releasegate/main_test.go:839` `TestShippedEvidencePresentAndCurrent` asserts shipped current evidence passes `checkEvidence(root)`.

### Verify
`go test ./scripts/verifykit/cmd/evidencecheck -run TestGECurrentEvidenceRejectsStaleCitedDigest -count=1 && go test ./scripts/releasegate -run TestShippedEvidencePresentAndCurrent -count=1 && go run ./scripts/verifykit/cmd/evidencecheck`. Observed evidencecheck exit 0.

**System One approval.** choice=`go` confidence=`0.9248` approved=`yes`

## R1-3

### Finding
The evidence chain is self-referential and cannot regenerate itself on a changed tree. A stale K12 makes a fresh `scripts/verify.sh` fail stage 8, while K12 is also hashed by `CitedDigest` for `FINALGATE-CURRENT.txt`.

### Grepika map
- `scripts/verify.sh:118` stage 8 runs `./scripts/evidence-refresh.sh`.
- `scripts/evidence-refresh.sh:4` only runs `go run ./scripts/verifykit/cmd/evidencecheck`; it writes no evidence.
- `scripts/verifykit/cmd/evidencecheck/main.go:44` calls `checkCurrent`; `:52` calls `checkTranscript` on `scripts/finalgate/evidence/K12.txt`.
- `scripts/verifykit/facts.go:249-296` `ValidateK12Freshness` rejects stale manifest digest, test count, or inputs digest.
- `scripts/finalgate/main.go:65` claim K12 cites `scripts/finalgate/evidence/K12.txt`.
- `scripts/verifykit/cited.go:18-56` `CitedDigest` hashes every cited file, including K12.
- `scripts/repin-evidence.sh:10-20` rewrites only `FINALGATE-CURRENT.txt`, not K12.

### Current state
Open and structural. Current evidence happens to match, but a source change makes K12 stale. Then `scripts/verify.sh:118` exits 1 before verify can produce a passing transcript. Manually editing K12 invalidates `FINALGATE-CURRENT.txt:4` because K12 is in `CitedDigest`. `repin-evidence.sh` regenerates `FINALGATE-CURRENT.txt` only, so it cannot produce the K12 it needs first.

### Solution
Remove the evidence-pin check from the producer run. In `scripts/verify.sh`, delete the `./scripts/evidence-refresh.sh` invocation at line 118 and its lines 116-117 comment; keep stage 8 as `sha256sum -c decision_items.json.sha256.sig` only. Keep `scripts/evidence-refresh.sh` as the standalone post-run pin check. Update `docs/VERIFY.md:24` and `:41` to state that stage 8 is only the decision-items checksum and that evidence pins are checked after evidence regeneration. Regeneration path becomes: run `scripts/verify.sh`, save its stdout as `scripts/finalgate/evidence/K12.txt`, run `go run ./scripts/finalgate` and save stdout as `scripts/finalgate/evidence/FINALGATE-CURRENT.txt`, then run `./scripts/evidence-refresh.sh`. No K12 or CitedDigest exception is needed because K12 is written before finalgate hashes it.

### Test
Add `TestVerifyDoesNotGateOnRecordedEvidence` to `tests/testdata/scripts/releasegate/main_test.go`. It reads `scripts/verify.sh` and asserts it does not contain `evidence-refresh.sh` or `scripts/verifykit/cmd/evidencecheck`, while still containing `decision_items.json.sha256.sig`. Add `TestStaleK12StillFailsEvidencecheck` in `tests/testdata/scripts/verifykit/cmd/evidencecheck/main_test.go` or reuse `TestCheckTranscriptRejectsStaleK12Freshness` to assert `checkTranscript` still returns `evidence stale: K12.txt` after a source/test count change. The pair proves verify can produce new evidence while the standalone check still rejects stale evidence.

### Verify
Not implemented; current state remains open. After change, run `go test ./scripts/releasegate -run TestVerifyDoesNotGateOnRecordedEvidence -count=1 && go test ./scripts/verifykit/cmd/evidencecheck -run TestCheckTranscriptRejectsStaleK12Freshness -count=1 && go run ./scripts/verifykit/cmd/evidencecheck`.

**System One approval.** choice=`go` confidence=`0.9069` approved=`yes`

## R1-6

### Finding
`walsy-system1.digest.json` pinned a binary identity that no build of the tree produced, so the recorded digest and deterministic rebuild disagreed and `TestA01DigestGitoidMatchesBinary` failed.

### Grepika map
- `internal/app/state.go` is the application state path whose source inputs and build are covered by the digest contract.
- `walsy-system1.digest.json` stores `target.file_sha256`, `target.size`, and `target.gitoid`.
- `scripts/verify.sh` stage 5 rebuilds `walsy-system1` with `-trimpath -buildvcs=false` and compares its digest with the manifest.
- `tests/testdata/internal/app/a01_digest_contract_test.go:16` `TestA01DigestGitoidMatchesBinary` checks the computed Git object ID against `target.gitoid`.

### Current state
Fixed in `internal/app/state.go` and the pinned digest artifacts. Current tree rebuild is deterministic and matches `walsy-system1.digest.json`: SHA-256 `3a457f68fce064154aeae05b6178d490cccc4f3494f9ea3a8e75094f7aea2cdc`, size `15099362`, and the recorded gitoid contract. Shipped binary and deterministic rebuild agree.

### Solution
No further production code change. Preserve the landed `internal/app/state.go` behavior and deterministic build flags. Regenerate manifest and evidence together after any intentional source or binary change.

### Test
Guard: `tests/testdata/internal/app/a01_digest_contract_test.go:16` `TestA01DigestGitoidMatchesBinary` asserts manifest `target.hash_bytes == len(raw)` and computed `gitoid:blob:sha1:<hex>` equals manifest `target.gitoid`. `tests/testdata/scripts/releasegate/main_test.go:839` `TestShippedEvidencePresentAndCurrent` asserts `checkEvidence(root) == nil`, which includes the recorded binary digest in K12.

### Verify
`go test ./internal/app -run TestA01DigestGitoidMatchesBinary -count=1 && go test ./scripts/releasegate -run TestShippedEvidencePresentAndCurrent -count=1`. Observed rebuild hash equals shipped binary hash `3a457f68fce064154aeae05b6178d490cccc4f3494f9ea3a8e75094f7aea2cdc` and the digest contract test passes.

**System One approval.** choice=`go` confidence=`0.8531` approved=`yes`

## R15-1

### Finding

The production state-skeleton rebuild drops permissions, signals, and request overrides, so V2 decisions run without the request's real authority context.

### Grepika map

`internal/app/state_skeleton.go` StateSkeleton, soStateFromEnvelope, setForEnvelope; `internal/app/route.go` route; `internal/app/router_v2_wire.go` routeV2Select, applyRequestOverride.

### Current state

At HEAD, `soStateFromEnvelope` constructs the skeleton without copying `Permissions`, `Signals`, `Scope`, or the request override fields from the envelope. `route` builds the skeleton but does not populate those fields from `stateEnvelope`, and `routeV2Select` does not call `applyRequestOverride` or pass `e.Permissions` and signals into selection. V2 therefore evaluates a weaker candidate set than the caller supplied.

### Solution

In `internal/app/state_skeleton.go`, extend `StateSkeleton` with `Permissions`, `Signals`, `Scope`, `ScopeHash`, and `Override`, and in `soStateFromEnvelope` copy each from the input envelope. In `internal/app/route.go`, populate the skeleton from `e` when building the route state. In `internal/app/router_v2_wire.go`, call `applyRequestOverride` on the request state before selection and pass `e.Permissions` and `e.Signals` into `routeV2Select`.

### Test

`TestR15StateSkeletonRoundTripPermissionsSignalsOverride` in `internal/app/sub14_r15_test.go`. Build an envelope with permissions `["mcp:read_file"]`, a non-empty signal, and an override; round-trip through `soStateFromEnvelope`; assert the skeleton fields equal the envelope literals and `setForEnvelope(skel)` contains the same candidate IDs.

### Verify

`go test ./internal/app -run 'TestR15StateSkeletonRoundTripPermissionsSignalsOverride' -count=1`

**System One approval.** choice=`go` confidence=`0.9259` approved=`yes`

## R15-2

### Finding

V2 cache stores no-decision and local-only outcomes, so later requests reuse a non-answer instead of re-evaluating.

### Grepika map

`internal/app/router_v2_wire.go` routeV2Select, cache store path; `internal/app/router_v2_runtime.go` cache lookup/store.

### Current state

At HEAD, `routeV2Select` writes every returned decision into the router cache, including decisions with `Stage == "local"` and decisions whose reason is `"no-decision"`. A cache hit then replays that non-decision without calling the oracle.

### Solution

In `internal/app/router_v2_wire.go`, guard the cache store with `dec.Stage != "local" && dec.Reason != "no-decision"`. Keep cache hits for real terminal decisions unchanged. No cache key format change is needed.

### Test

`TestR15NoDecisionNotCached` in `internal/app/sub14_r15_test.go`. Use a stub oracle returning a no-decision result; call `routeV2Select` twice with the same state; assert both calls return `Reason == "no-decision"` and stub call count equals `2`. Repeat with a local-stage decision and assert call count equals `2`.

### Verify

`go test ./internal/app -run 'TestR15NoDecisionNotCached' -count=1`

**System One approval.** choice=`go` confidence=`0.9512` approved=`yes`

## R21-1 — HIGH — FIXED

### Finding
Receipt HMAC input was not injective: fields were joined with a NUL separator and no length prefix, and empty optional fields were skipped. `{TraceID:"abc123"}` and `{SpanID:"abc123"}`, or `{PolicyVersion:"xyz"}` and `{TraceID:"xyz"}`, hashed equal. Trace/span/item/gate fields could be moved without breaking the signature. Original refs: `internal/app/decision_bridge.go:1311-1329`, `:1270-1279`.

### Grepika map
- `grepika.search("receiptSignatureWithPin verifyReceiptChain loadReceiptChainLocked ExpiresAt")` -> `internal/app/receipt.go`, `internal/app/decision_bridge.go`.
- `grepika.outline("internal/app/decision_bridge.go")` -> `receiptSignatureWithPin` fn lines 1330-1348, `receiptSignatureValidWithPin` fn lines 1357-1363, `emitReceiptDetailed` method lines 1263-1324.
- Callers/consumers: `receiptVerifier.addLine` calls `receiptSignatureWithPin` at `internal/app/receipt.go:635`; `emitReceiptDetailed` signs at `decision_bridge.go:1301` and re-verifies at `:1304`; `receiptSignatureValid` delegates at `:1354`.

### Current state
FIXED. `receiptSignatureWithPin` now length-prefixes every field before HMAC input (`internal/app/decision_bridge.go:1330-1348`):

- Every field is written through the local `write(part)` helper as `<decimal length>:<part>`.
- Empty optional fields are still written instead of skipped.
- The signed list includes `Event`, `Decision`, `Reason`, `Method`, `Tool`, `Bucket`, `FrameID`, `TS`, `AdmitDeny`, `Outcome`, `Item`, `GateKey`, `LatencyMS`, `ExpiresAt`, `PolicyVersion`, `TraceID`, `SpanID`.
- The previous NUL-separator and skip-empty behavior is gone.

No dedicated collision regression test exists. R24-3 remains a test gap: the signature tests tamper fields but do not assert two boundary-shifted receipts produce different signatures.

### Solution
No production change needed for R21-1. Add a focused collision regression test so the field-boundary guarantee cannot regress.

### Test
Add/confirm a test using the real `receiptSignatureWithPin` that asserts:

- `{TraceID:"abc123"}` and `{SpanID:"abc123"}` produce different signatures.
- `{PolicyVersion:"xyz"}` and `{TraceID:"xyz"}` produce different signatures.
- A receipt with empty optional fields differs from one where an optional field contains bytes that would have crossed the old NUL boundary.
- Existing test `loop14_r21_receipt_verify_test.go` only covers R21-2 pin verification; it is not an R21-1 collision test.

### Verify
Run targeted receipt/signature tests after adding the collision test, then the app package suite:

```sh
go test ./internal/app -run 'Receipt|Signature|R21'
go test ./...
```

Current tree: code inspection confirms length-prefix fix; collision test not present, so R24-3 remains open.

---

**System One approval.** choice=`go` confidence=`0.8025` approved=`yes`

## R21-2 — HIGH — PARTIALLY FIXED, STILL OPEN

### Finding
Receipt signature was never verified on read and the HMAC key was never persisted. `verifyReceiptChain` and `loadReceiptChainLocked` checked only the unkeyed SHA-256 chain, and the HMAC key was the in-RAM pin, so no later verifier could validate a signature and anyone with write access could edit a line and recompute the chain. Ledger tamper-evidence was only that of an unkeyed chain. Original refs: `internal/app/receipt.go:351,586-593,735`, `internal/app/decision_bridge.go:68,226-229`.

### Grepika map
- `grepika.search("receiptSignatureWithPin verifyReceiptChain loadReceiptChainLocked ExpiresAt")` -> `internal/app/receipt.go`, `internal/app/decision_bridge.go`.
- `grepika.outline("internal/app/decision_bridge.go")` -> `newDecisionBridge` fn lines 81-98, `appendChainReceipt` method lines 247-262, `emitReceiptDetailed` method lines 1263-1324, `receiptSignatureWithPin` fn lines 1330-1348.
- `internal/app/receipt.go` relevant symbols: `loadReceiptChain` lines 336+, `loadReceiptChainLocked` lines 365+, `receiptVerifier` lines 573-588, `newReceiptVerifier` lines 592-595, `addLine` lines 597+, `verifyReceiptChain` lines 762-781.
- Pin sources: `decision_bridge.go:68` (`oraclePin` RAM-only comment), `:87` (`cfg.oracleIdentity()`), `:95` (`loadReceiptChain(oraclePin)`), `:1291-1301` (`pinIdentity` / degraded signature), `gate.go:60` `oracleIdentity`.

### Current state
PARTIALLY FIXED; core gap remains open.

Implemented:
- `receiptVerifier.addLine` now verifies a signed record's HMAC when `v.pin != nil` and `r.Signature != ""` (`internal/app/receipt.go:631-638`). Wrong pin makes the chain fail verification.
- `newDecisionBridge` passes `oraclePin` into `loadReceiptChain` (`decision_bridge.go:95`).
- Regression test `internal/app/loop14_r21_receipt_verify_test.go:10-33` proves:
  - correct pin verifies signed chain (`:24-26`),
  - wrong pin rejects it (`:27-29`),
  - no-pin verification still succeeds (`:30-32`).

Still open:
- The signing key is still RAM-only: `oraclePin` is derived from endpoint + key and lives only in process memory (`decision_bridge.go:68,87`). It is never persisted or stored under an operator-controlled trust anchor.
- Without a pin, signed records are accepted without HMAC verification: the guard is `if v.pin != nil && r.Signature != ""` (`receipt.go:634`). The test explicitly asserts that the unkeyed chain still verifies when no pin is supplied (`:30-32`).
- Only advisory `so-degraded` records receive a signature (`decision_bridge.go:1299-1301`). Ordinary receipts remain unsigned, so an attacker can still edit an unsigned row and recompute the unkeyed SHA-256 chain.
- Therefore a later process that lacks the original endpoint/key material cannot validate signatures, and the ledger as a whole still has only unkeyed tamper-evidence.

### Solution
1. Persist a ledger HMAC key at `~/.walsy-system1/receipt.chain.key` using a new `receiptLedgerKeyPath()` in `internal/app/receipt.go`. Create it on first `loadReceiptChainLocked`/`appendReceipt` only when no store, head sidecar, archive, or rotation marker exists. Generate 32 bytes with `crypto/rand`, write through a `0600` temp file with `Sync` and `Rename`, then `syncReceiptDir`. Read with `noFollowFlag|syscall.O_NONBLOCK`, require a regular file, and accept exactly 32 bytes. Reject symlink, FIFO, wrong length, or unreadable key; never log key bytes.
2. Load the key inside `withReceiptLock` in `loadReceiptChainLocked` and `appendReceipt`; store it in `receiptVerifier.pin` and `receiptChain.pin`, and stop using `cfg.oracleIdentity()` as the ledger verification key. A populated ledger with missing `receipt.chain.key` returns nil from `loadReceiptChain` (fail closed) and never auto-creates a replacement key.
3. Sign every receipt in `appendReceipt` after `Seq`, `Nonce`, `Prev`, `ResponseID`, `Choice`, fingerprint fields, and `ExpiresAt` are assigned and before `canonicalJSON(r)`. Set `r.Signature = receiptSignatureWithPin(r, ledgerKey)` for every reason. Extend `receiptSignatureWithPin` to length-prefix every stored field, including `Seq`, `Nonce`, `Prev`, `ResponseID`, `Choice`, `ItemsSHA256`, `ReceiptSHA256`, `BuildSHA`, and `ExpiresAt`. In `appendChainReceipt`, validate the freshly signed row with `receiptSignatureValidWithPin(r, ledgerKey)` before writing; mismatch returns an error and appends no row. `receiptVerifier.addLine` requires `r.Signature != ""` and `hmac.Equal` for every line whenever a key is loaded. Remove the `so-degraded`-only signing block in `emitReceiptDetailed`; expiry still applies to degraded rows, while every row carries a ledger-key signature.
4. Compatibility: an existing unsigned ledger is incompatible. `loadReceiptChain` returns nil and leaves every byte untouched. Explicit operator migration is required: move `receipt.chain`, `receipt.chain.*.archive`, and `receipt.chain.head` into `~/.walsy-system1/receipt.legacy/`; the next bridge start creates `receipt.chain.key` and starts a fresh signed sequence at seq 1. No old row is rewritten or silently accepted.

### Test
Update `internal/app/loop14_r21_receipt_verify_test.go` and add tests in the same package:
- `TestR21_2LedgerKeyPersistedAndFreshLoadVerifies`: set `HOME` to a temp dir, call `newDecisionBridge()`, emit a receipt, assert `receipt.chain.key` exists, has mode `0600`, and is exactly 32 bytes; read the store, assert `verifyReceiptChain(raw, true, key) != nil`, construct a fresh bridge, and assert `loadReceiptChain() != nil` with the expected `seq`.
- `TestR21_2TamperedSignedFieldRejected`: mutate `Reason` in the stored JSON and assert `verifyReceiptChain(raw, true, key) == nil`; separately mutate `Prev` and assert the same.
- `TestR21_2UnsignedLedgerAndMissingKeyFailClosed`: write an unsigned chain line into a fresh `HOME`, assert `loadReceiptChain() == nil` and `receipt.chain.key` was not created; remove `receipt.chain.key` from a signed ledger and assert `loadReceiptChain() == nil`.
- Invert the old `loop14_r21_receipt_verify_test.go:30-32` assertion: verification without the persisted key must fail, not succeed.

### Verify
```sh
go test ./internal/app ./tests/testdata/internal/app -run 'TestR21_2|TestLoop14R21|TestReceipt'
go test ./...
```

Current tree: partial implementation verified by source and existing test; full R21-2 fix not complete.

---

**System One approval.** choice=`go` confidence=`0.8526` approved=`yes`

## R22-1

### Finding

A bare MCP tool call name bypasses the MCP allowlist because `mcpCallTarget` reports `ok=false` when no server prefix is present.

### Grepika map

`internal/app/decision_bridge.go` mcpCallTarget callers; `internal/app/router_v2_policy.go` MCPAllowed; `internal/app/mcp_tools.go` mcpCallTarget.

### Current state

At HEAD, `mcpCallTarget` returns `server, tool, false` for `{"name":"delete_repo"}`. The caller treats `ok=false` as "not an MCP call", so `MCPAllowed` is never consulted and any bare tool name reaches the MCP path despite `allowed_tools: ["read_file"]`.

### Solution

In `internal/app/mcp_tools.go`, change `mcpCallTarget` so a bare tool name returns `"", toolName, true`. In `internal/app/router_v2_policy.go`, keep `MCPAllowed("", tool)` checking the configured `MCPServers` map and returning allowed only if at least one configured server permits that tool; return false when no server permits it. Do not skip the policy check when the server prefix is empty.

### Test

`TestBareMCPToolNameEnforcesAllowlist` in `internal/app/sub14_r17_r18_r22_test.go`. Configure `github` with `AllowedTools: ["read_file"]`; assert `mcpCallTarget({"name":"delete_repo"})` returns `server == ""`, `tool == "delete_repo"`, `ok == true`; assert `MCPAllowed("", "delete_repo")` returns false and `MCPAllowed("", "read_file")` returns true.

### Verify

`go test ./internal/app -run 'TestBareMCPToolNameEnforcesAllowlist' -count=1`

**System One approval.** choice=`go` confidence=`0.8052` approved=`yes`

## R27-1

### Finding
HIGH. `LoadRouterScopeConfig` swallowed load, validation and version errors and returned a permissive default. Original refs: `internal/app/router_v2_guards.go:64-74`, `internal/app/router_v2_scope_config.go:53-55,67,117-118,129-138`.

### Grepika map
Symbols: `LoadRouterScopeConfig`, `loadRouterScopeConfigLocked`, `validateRouterScopeConfigFile`, `defaultRouterScopeConfigFile`, `routerV2Guarded`, `routerScopeConfigFor`. Call path: `routeInner` -> `routeV2Guarded` -> `routerScopeConfigFor` -> config load and validation. Files: `internal/app/router_v2_scope_config.go`, `internal/app/router_v2_guards.go`, `tests/testdata/internal/app/router_v2_limits_scope_test.go`.

### Current state
**Partially fixed. Confidence 0.98.** Malformed JSON, validation failures and unsupported config versions now return errors, and `routeV2Guarded` fails closed with `routerReasonScopeConfig` (`internal/app/router_v2_scope_config.go:120-138`, `internal/app/router_v2_guards.go:15-18`). `TestRouterScopeConfigErrorFailsClosed` covers malformed JSON. Missing file and zero-byte file still silently return `defaultRouterScopeConfigFile()` (`internal/app/router_v2_scope_config.go:114-119,129-131`).

### Solution
In `internal/app/router_v2_scope_config.go`, change `LoadRouterScopeConfig` path-empty branch to return `RouterScopeConfigFile{}, errors.New("scope config: empty path")`. Change `loadRouterScopeConfigLocked` `os.ErrNotExist` branch to return `RouterScopeConfigFile{}, fmt.Errorf("scope config: missing: %w", os.ErrNotExist)` and `len(b)==0` branch to return `RouterScopeConfigFile{}, errors.New("scope config: empty")`. Keep `errors.Is(err, os.ErrNotExist)` handling in `SaveRouterScopeConfig` and `RollbackRouterScopeConfig` unchanged. Keep `defaultRouterScopeConfigFile` as the zero-value helper used by tests. `routerV2Guarded` then denies missing config and empty config through existing `routerReasonScopeConfig` path.

### Test
Add `TestRouterScopeConfigMissingAndEmptyFailClosed` in `tests/testdata/internal/app/router_v2_limits_scope_test.go`. For missing file: set `HOME` to `t.TempDir()`, call `LoadRouterScopeConfig(filepath.Join(home, stateDirName, "router-v2-scopes.json"))`, assert `errors.Is(err, os.ErrNotExist) == true`; call `routeV2Guarded("x", stateEnvelope{Scope:"public", State:"x"}, CandidateSet{Items: []Candidate{{ID:"c", Kind:CandidateModel, Available:true, Verified:true, Risk:"low"}}}, DefaultRouterPolicy(), nil)`, assert `ok == true`, `r.Router != nil`, `r.Router.Reason == routerReasonScopeConfig`. For empty file: write zero bytes at that path, call `LoadRouterScopeConfig(path)`, assert `err != nil`, `err.Error() == "scope config: empty"`; call `routeV2Guarded`, assert `ok == true`, `r.Router != nil`, `r.Router.Reason == routerReasonScopeConfig`.

### Verify
`go test ./internal/app -run '^TestRouterScopeConfigMissingAndEmptyFailClosed$' -count=1`

**System One approval.** choice=`go` confidence=`0.8798` approved=`yes`

## R3-H1 — MED

- **Finding:** A combo step answers first with another key/model, yet the receipt still names the pinned identity.
- **Grepika map:** `grepika.outline("internal/app/decision_bridge.go")`, `grepika.outline("internal/app/gate.go")`, `grepika.outline("internal/app/route.go")`, `grepika.search("Identity|LastDecision.Identity|candidateIdentity")`. Symbols: `candidateIdentity` (`gate.go:70-73`), `askSOQOnceWith` (`gate.go:855`), `routeDecision` (`route.go:651-665`), `decideFrameDetailedInner` (`decision_bridge.go:950-1008`), `emitReceiptDetailed` (`decision_bridge.go:1290-1320`), `receiptDetails` (`decision_bridge.go:1012-1020`).
- **Current state:** Still present; the attempted fix is incomplete. `soDecision.Identity` is set by `askSOQOnceWith` at `gate.go:855` via `candidateIdentity(cand)`, and `routeDecision` copies `d.Identity` into `routeResult.LastDecision.Identity` through `withRaw` (`route.go:664-665`). But `decideFrameDetailedInner` builds `det := receiptDetails{..., Identity: &ident}` at `decision_bridge.go:991`, where `ident` is the pinned decision-call identity. `emitReceiptDetailed` prefers `det.Identity` whenever non-nil (`decision_bridge.go:1308-1311`), so `r.LastDecision.Identity` is only a fallback that production never reaches. The skip receipt at `decision_bridge.go:737` intentionally uses `&ident`.
- **Solution:** Single path in `internal/app/decision_bridge.go` around line 991: before constructing `det`, compute `receiptIdentity := &ident; if r.LastDecision.Identity != nil { receiptIdentity = r.LastDecision.Identity }` and set `det.Identity = receiptIdentity`. Leave `emitReceiptDetailed` precedence unchanged and leave the skip receipt at line 737 on `&ident`. Keep all pin/equality checks using the pinned `ident`; only the emitted decision receipt identity changes.
- **Test:** Add `TestAboveLowR3H1ReceiptUsesComboCandidateIdentity` to `tests/testdata/internal/app/decision_bridge_test.go`. Build pinned identity from `pin` and a combo candidate `cand := soCandidate{Base: comboBase, Key: comboKey}`; set `first := routeResult{Decision: decPin, Reason: "so-admit", LastDecision: soDecision{Choice: "yes", Identity: candidateIdentity(cand)}}`; invoke the receipt construction path used by `decideFrameDetailedInner` (or call the extracted helper with `ident` and `first`) and assert `det.Identity.pin` equals `candidateIdentity(cand).pin`, `det.Identity.endpoint == comboBase`, and `!bytes.Equal(det.Identity.pin, pinnedIdent.pin)`. Assert the skip receipt still has `Identity.pin` equal to `pinnedIdent.pin`.
- **Verify:** `go test ./internal/app -run '^TestAboveLowR3H1ReceiptUsesComboCandidateIdentity$' -count=1`. Current-state evidence run: `sed -n '960,1008p' internal/app/decision_bridge.go | nl -ba -v960` and `sed -n '1290,1320p' internal/app/decision_bridge.go | nl -ba -v1290`.

---

**System One approval.** choice=`go` confidence=`0.8505` approved=`yes`

## R3-H2 — MED

- **Finding:** Pool dedupe ignores key and only keys[0] is used.
- **Grepika map:** `grepika.outline("internal/app/gate.go")`, `grepika.outline("internal/app/state.go")`, `grepika.search("soPoolWith|loadKeys|target{")`. Symbols: `soPoolWith` (`gate.go:739-806`), `loadKeys` (`state.go:645-662`).
- **Current state:** Already fixed. `loadKeys` returns all keys for the provider (`state.go:645-662`). `soPoolWith` loops over every key (`gate.go:766-794`), dedupes with `target{base, model, key}` including the key (`768-773`), appends every keyed candidate (`779-787`), and the backstop dedupe also includes key (`797-805`). Only dead check at `757-760` uses a keyless target before the key loop; it does not drop keyed candidates except if a keyless loopback candidate with the same base/model was already seen (unlikely edge, not the reported defect).
- **Solution:** No code change required for the reported defect. Optional cleanup: remove the dead keyless `seen[id]` check at `gate.go:757-760` or insert keyed IDs consistently. Lock behavior with a regression test.
- **Test:** Add `TestAboveLowR3H2PoolUsesEveryProviderKey`. Provider with keys `k1`, `k2`; assert pool contains both `(base, model, k1)` and `(base, model, k2)`; revoke/fail `k1` and assert failover uses `k2`; duplicate entries with same base/model/key dedupe to one.
- **Verify:** `go test ./internal/app -run '^TestAboveLowR3H2PoolUsesEveryProviderKey$' -count=1`. Current-state evidence run: `nl -ba internal/app/gate.go | sed -n '766,805p'` and `nl -ba internal/app/state.go | sed -n '645,662p'`.

---

**System One approval.** choice=`go` confidence=`0.8375` approved=`yes`

## R5-1

### Finding
Shipped binary, manifest digest, and deterministic rebuild disagreed; K12 recorded 956 app tests against 1023 and stale inputs digest.

### Grepika map
- `walsy-system1` shipped binary.
- `walsy-system1.digest.json` manifest digest, target size, and gitoid.
- `scripts/finalgate/evidence/K12.txt:17-23` records tests, inputs, digest, ASCII count.
- `scripts/verify.sh` stage 5 rebuild comparison and stage 6 ASCII scan.

### Current state
Fixed. Shipped `walsy-system1`, manifest, and deterministic rebuild all match `3a457f68fce064154aeae05b6178d490cccc4f3494f9ea3a8e75094f7aea2cdc` with size `15099362`. K12 records current `app test functions: 1064`, current inputs hash `664479b904920f057a33a62a2170b34e782726e9a117d135cbc287942b43765f`, and `ascii clean: 256 files`.

### Solution
No production code change. Preserve the existing guards. Rebuild and repin manifest and evidence together after any intentional binary or source change.

### Test
Guards: `tests/testdata/internal/app/a01_digest_contract_test.go:16` `TestA01DigestGitoidMatchesBinary` asserts manifest `target.hash_bytes == len(raw)` and computed `gitoid:blob:sha1:<hex>` equals manifest `target.gitoid`. `tests/testdata/scripts/releasegate/main_test.go:839` `TestShippedEvidencePresentAndCurrent` asserts `checkEvidence(root) == nil`. `tests/testdata/scripts/releasegate/main_test.go:416` `TestCheckEvidenceRejectsStaleTranscript` subtest `digest drift` asserts stale K12 digest returns error containing `evidence stale`.

### Verify
`go test ./internal/app -run TestA01DigestGitoidMatchesBinary -count=1 && go test ./scripts/releasegate -run 'TestShippedEvidencePresentAndCurrent|TestCheckEvidenceRejectsStaleTranscript' -count=1 && go run ./scripts/verifykit/cmd/evidencecheck`. Observed rebuild hash equals shipped binary hash `3a457...`; tests and evidencecheck exit 0.

**System One approval.** choice=`go` confidence=`0.8816` approved=`yes`

## R8-1

### Finding
HIGH. Strict JSON recursion lacked depth cap, allowing hostile nesting to recurse deeply before auth/origin decision. S1 earlier marked not-real based on max depth cap, but current tree was to be verified.

### Grepika map
Symbols: `strictObject`, `strictNested`, `maxStrictJSONDepth`, `foldAlias`. Call path: transport/body decode -> `strictObject` -> `strictNested`. Files: `internal/app/so_decode.go`, `tests/testdata/internal/app/loop14_r1_a_strict_phase_test.go`.

### Current state
**Fixed. Confidence 0.99.** `strictNested` now checks `if depth > maxStrictJSONDepth` and returns `json nesting too deep` (`internal/app/so_decode.go:95-104`). `maxStrictJSONDepth` is 64. Regression test builds input with nesting above cap and expects error (`tests/testdata/internal/app/loop14_r1_a_strict_phase_test.go:85-93`). Legitimate shallow nesting test also included.

### Solution
No change required. Keep depth cap and regression test; ensure any new recursive JSON parser uses same cap.

### Test
`TestLoop14AStrictObjectDepthCap` in `tests/testdata/internal/app/loop14_r1_a_strict_phase_test.go:85-93`.

### Verify
Focused test run passed: `go test ./internal/app -run 'TestRouterScopeConfigErrorFailsClosed|TestLoop14AStrictObjectDepthCap' -count=1` -> `ok walsy-system1/internal/app 0.388s`. Full test suite not run.

**System One approval.** choice=`go` confidence=`0.8798` approved=`yes`

## N10

### Finding
MEDIUM. `GuardrailCheck` has no production caller (`router_v2_policy.go:437`). Original finding from slice A noted combined check unused.

### Grepika map
Symbols: `RouterPolicy.GuardrailCheck`, `GuardrailInjection`, `GuardrailModeration`, `guardrailSecretHit`, `mcpHTTPHandler`, `enforcingGateScoped`. Call path in production: HTTP and bridge -> `GuardrailInjection` and `GuardrailModeration` directly; tests -> `GuardrailCheck`. Files: `internal/app/router_v2_policy.go`, `internal/app/transport_http.go`, `internal/app/decision_bridge.go`, `tests/testdata/internal/app/router_v2_types_test.go`.

### Current state
**Still exists literally. Confidence 0.95 on fact, lower on practical severity.** Only references to `GuardrailCheck` are its definition (`internal/app/router_v2_policy.go:454-464`) and test calls (`tests/testdata/internal/app/router_v2_types_test.go:370-402`). Production calls `GuardrailInjection` and `GuardrailModeration` directly at `internal/app/transport_http.go:506-508` and `internal/app/decision_bridge.go:1500-1504`. The inbound redaction arm inside `GuardrailCheck` is not used on those production paths. Source comment at `internal/app/router_v2_policy.go:466-468` documents the split.

### Solution
In `internal/app/transport_http.go` `mcpHTTPHandlerUpstream`, replace the direct `policy.GuardrailInjection(...)` call with `policy.GuardrailCheck(...)` and keep the existing `policy.GuardrailModeration(...)` follow-up unchanged. In `internal/app/decision_bridge.go` `enforcingGateScoped`, replace the direct `policy.GuardrailInjection(...)` call with `policy.GuardrailCheck(...)` and keep its `GuardrailModeration` follow-up unchanged. Delete the stale split comment at `internal/app/router_v2_policy.go:466-468` and replace it with `GuardrailCheck runs on the HTTP and bridge production paths.` Keep `GuardrailInjection` as the internal helper called by `GuardrailCheck`.

### Test
Add `TestHTTPGuardrailRefusesSecret` in `tests/testdata/internal/app/e2e_http_test.go`. Set `HOME` to `t.TempDir()` and `WALSY_SO_MODE=enforcing`; create `h := mcpHTTPHandler()`. Send `POST` with body `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"x","arguments":{"text":"password = hunter2hunter2"}}}`. Assert `rec.Code == http.StatusOK`, `strings.Contains(rec.Body.String(), "credential-shaped literal") == true`, `strings.Contains(rec.Body.String(), "hunter2hunter2") == false`. Add `TestBridgeGuardrailRefusesSecret` in `tests/testdata/internal/app/e2e_bridge_gate_test.go`: set `HOME` to `t.TempDir()`, `WALSY_SO_MODE=enforcing`, `WALSY_ROUTER_V2=on`; call the existing bridge harness with explicit capabilities and text `"password = hunter2hunter2"`; assert the response steer contains `"credential-shaped literal"` and no request reaches upstream server (`calls == 0`).

### Verify
`go test ./internal/app -run '^(TestHTTPGuardrailRefusesSecret|TestBridgeGuardrailRefusesSecret)$' -count=1`

**System One approval.** choice=`go` confidence=`0.9323` approved=`yes`

## N4 — MED

- **Finding:** Malformed answers get opposite enforcing outcomes. Empty gate answer denies while unparseable body passes as `so-degraded`.
- **Grepika map:** `grepika.outline("internal/app/gate.go")`, `grepika.outline("internal/app/route.go")`, `grepika.search("so-degraded|invalid-response|invalid_probabilities|so-guard")`, `grepika.get` on `gate.go` and `route.go`. Symbols: `askSOQ` (`internal/app/gate.go:509-557`), `askSOQOnceWith` (`gate.go:816-881`), `soAskCandidateWith` (`gate.go:883-1022`), `routeDecision` (`internal/app/route.go:651-742`), `enforcingUnavailable` (`route.go:427-431`).
- **Current state:** Still present. `soAskCandidateWith` returns zero `soDecision{}` on non-200 (`gate.go:957-960`), read error (`948-953`), or missing gate key (`1000-1004`). `askSOQOnceWith` returns that zero decision (`836-875`). `routeDecision` sees `d.Choice == ""` and returns `enforcingUnavailable()` in enforcing (`route.go:688-691`), producing `Decision: decDeny`, `Reason: "so-degraded"`, `Covered: true`, `Abstained: true`, `Steer: withSteer("blocked", "SO unavailable in enforcing mode")` (`route.go:427-431`). Unparseable JSON returns `soDecision{Reason: "so-degraded"}` (`gate.go:981-985`). `routeDecision` enters `case d.Reason != ""` (`route.go:667`), checks only `guardReason`, `malformed_response`, `invalid_probabilities`, and `input_truncated` (`route.go:673-676`), then returns `passResult(d.Reason, true)` (`route.go:678`). `steerFailOpen["so-degraded"] == true` (`decision_bridge.go:1685-1687`), so the bridge also forwards it. Existing `TestSimYC5WholeAnswerNoReArgmax` subtest `"enforcing malformed response"` (`tests/testdata/internal/app/e2e_unix_stdio_test.go:1999-2004`) pins the fail-open bad-JSON enforcing behavior.
- **Solution:** Single path in `internal/app/route.go:673-676`: add `|| d.Reason == "so-degraded"` to the enforcing condition inside `case d.Reason != ""`, and return `withRaw(enforcingUnavailable())`. Do not touch the advisory branch at `route.go:678` (`return withRaw(passResult("so-degraded", true))`). This makes non-200, read-error, missing-gate, and bad-JSON all return the exact same `enforcingUnavailable()` result. Update `TestSimYC5WholeAnswerNoReArgmax` subtest `"enforcing malformed response"` at `tests/testdata/internal/app/e2e_unix_stdio_test.go:2002`: replace the pass assertion with `if r.Decision != decDeny || r.Reason != "so-degraded" || !r.Abstained || !strings.Contains(r.Steer, "blocked") { t.Fatalf("got=%+v", r) }`.
- **Test:** Add `TestAboveLowN4MalformedSOAnswersEnforcingDeny` to `tests/testdata/internal/app/route_test.go`. Set `t.Setenv("WALSY_SO_MODE", "enforcing")`. Call `routeDecision(soDecision{}, nil, 0.8, nil)` and `routeDecision(soDecision{Reason: "so-degraded"}, nil, 0.8, nil)`; assert both have `Decision == decDeny`, `Reason == "so-degraded"`, `Covered == true`, `Abstained == true`, and `strings.Contains(Steer, "blocked")`. Then set `t.Setenv("WALSY_SO_MODE", "advisory")` and assert `routeDecision(soDecision{Reason: "so-degraded"}, nil, 0.8, nil)` has `Decision == decPass` and `Reason == "so-degraded"`.
- **Verify:** `go test ./internal/app -run '^TestAboveLowN4MalformedSOAnswersEnforcingDeny$' -count=1` and `go test ./internal/app -run '^TestSimYC5WholeAnswerNoReArgmax$' -count=1`. Current-state evidence run: `sed -n '667,693p' internal/app/route.go | nl -ba -v667`.

---

**System One approval.** choice=`go` confidence=`0.8604` approved=`yes`

## N6 — MED

- **Finding:** Low margin is reported as `invalid_probabilities`, which hard-denies in enforcing.
- **Grepika map:** `grepika.outline("internal/app/route.go")`, `grepika.outline("internal/app/gate.go")`, `grepika.outline("internal/app/strict_so_export.go")`, `grepika.outline("internal/app/mcp_tools.go")`, `grepika.search("lowMargin|invalid_probabilities|low_margin")`. Symbols: `routeDecision` (`internal/app/route.go:651-742`), `lowMargin` / `lowMarginProb` (`gate.go:1250-1257`), `ValidateSOChoiceAnswer` (`strict_so_export.go:86-120`), MCP gate check (`mcp_tools.go:505-511`), `steerFailOpen` (`decision_bridge.go:1685-1696`), `SteerText` (`steer.go:8-32`).
- **Current state:** Still present. `routeDecision` has `case lowMargin(d)` at `route.go:724`; in enforcing it returns `Decision: decDeny`, `Reason: "invalid_probabilities"`, `Covered: true`, `Abstained: true`, `Steer: withSteer("blocked", SteerText("invalid_probabilities", ""))` (`route.go:725-728`); in advisory it returns `passResult("invalid_probabilities", true)` (`route.go:730`). `ValidateSOChoiceAnswer` returns `false, "invalid_probabilities"` when `lowMarginProb(p)` is true (`strict_so_export.go:111-113`). `mcp_tools.go:508-510` returns `{"error":"invalid_probabilities"}` when `lowMargin(d)` is true. Existing tests pin the wrong label/block: `TestLowMarginValidatorAndToolsReject` (`tests/testdata/internal/app/gate_test.go:320-350`), `TestEdgeSecurityRouteRejectsLowMarginHighConfidence` (`edge_security_fix_test.go:88-100`), `TestRouteLowMarginEnforcingBlocksBridgeFrame` (`route_test.go:436-447`), and `TestSimYC5WholeAnswerNoReArgmax` low-margin subtests (`e2e_unix_stdio_test.go:2020-2038`).
- **Solution:** Use one new reason code, `low_margin`, everywhere and make it an advice/abstain, not malformed probabilities.
  1. `internal/app/route.go:724-730`: replace the enforcing deny branch with a single pass/abstain branch for both modes: `r := passResult("low_margin", true); r.Label = d.Choice; if item != nil { r.Steer = item.Action[d.Choice] }; return withRaw(r)`.
  2. `internal/app/strict_so_export.go:111-113`: return `false, "low_margin"` instead of `"invalid_probabilities"`.
  3. `internal/app/mcp_tools.go:508-510`: return `map[string]any{"error": "low_margin"}` instead of `"invalid_probabilities"`.
  4. `internal/app/steer.go:8-32`: add a `low_margin` entry in the steer text table, for example `"low_margin": "the label probabilities are too close to call: name the missing evidence and decide locally."`.
  5. `internal/app/decision_bridge.go:1685-1696`: add `"low_margin": true` to `steerFailOpen` next to `"so-low-conf": true`.
  6. Update existing tests: `TestLowMarginValidatorAndToolsReject` expects `reason == "low_margin"` and `map[string]any{"error": "low_margin"}`; `TestEdgeSecurityRouteRejectsLowMarginHighConfidence` expects `Reason == "low_margin"` and `Decision != decPin`; `TestRouteLowMarginEnforcingBlocksBridgeFrame` expects `!blocked` and `strings.Contains(out, "low_margin")`; `TestSimYC5WholeAnswerNoReArgmax` low-margin cases expect `Reason == "low_margin"` and `Decision == decPass`.
- **Test:** Add `TestAboveLowN6LowMarginPassesWithDistinctReason` to `tests/testdata/internal/app/route_test.go`. Set `t.Setenv("WALSY_SO_MODE", "enforcing")`; call `routeDecision(soDecision{Choice: "yes", Conf: 0.95, Probabilities: map[string]float64{"yes": 0.46, "no": 0.40, "other": 0.14}, Margin: 0.06, MarginKnown: true}, nil, 0.8, nil)`; assert `Decision == decPass`, `Reason == "low_margin"`, `Label == "yes"`, `Abstained == true`, and `Reason != "invalid_probabilities"`.
- **Verify:** `go test ./internal/app -run '^(TestAboveLowN6LowMarginPassesWithDistinctReason|TestLowMarginValidatorAndToolsReject|TestEdgeSecurityRouteRejectsLowMarginHighConfidence|TestRouteLowMarginEnforcingBlocksBridgeFrame)$' -count=1`. Current-state evidence run: `sed -n '694,731p' internal/app/route.go | nl -ba -v694` and `sed -n '105,120p' internal/app/strict_so_export.go | nl -ba -v105`.

---

**System One approval.** choice=`go` confidence=`0.9294` approved=`yes`

## N7

### Finding
MEDIUM. Loopback HTTP listener has no authentication (`transport_http.go:110-181`). Unix socket uses `0600`. Severity depends on multi-user host.

### Grepika map
Symbols: `listenHTTP`, `originAllowed`, `mcpHTTPHandler`, `serveHTTP`, `newTransportServer`, `mcpHTTPHandlerUpstream`. Call path: HTTP listener -> handler -> `originAllowed` -> request processing. Files: `internal/app/transport_http.go`, `internal/app/transport_boundary.go`.

### Current state
**Still exists as described. Confidence high on code, 0.90 on severity context.** Listener restricts bind to loopback (`internal/app/transport_http.go:96-112`). `originAllowed` returns true when `Origin` header is absent (`internal/app/transport_http.go:171-175`). No authentication token, peer credential and client identity check exists. Any local process able to connect to loopback port can call the endpoint.

### Solution
In `internal/app/transport_http.go`, add `func httpAuthToken() string { return os.Getenv("MCP_PROXY_HTTP_TOKEN") }`. In `listenHTTP`, read `token := httpAuthToken()`; when `token == ""`, return `nil, errors.New("MCP_PROXY_HTTP_TOKEN is required")` before binding. In the returned `mcpHTTPHandlerUpstream` handler, after `originAllowed`, require header `Authorization` equal to `"Bearer " + token` using `subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1`; on mismatch call `writeHTTPJSONError(w, http.StatusUnauthorized, "unauthorized")` and return. Read `httpAuthToken()` per request so `httptest` can set the environment. Update every HTTP test request helper to send `Authorization: Bearer test-token` with `t.Setenv("MCP_PROXY_HTTP_TOKEN", "test-token")`.

### Test
Add `TestHTTPRequiresConfiguredBearerToken` in `tests/testdata/internal/app/e2e_http_test.go`. Set `MCP_PROXY_HTTP_TOKEN=test-token`; create `h := mcpHTTPHandler()`. Send `POST` initialize body without `Authorization`, assert `rec.Code == http.StatusUnauthorized`, `rec.Body.String() == "{\"error\":\"unauthorized\"}\n"`. Send same body with `Authorization: Bearer test-token`, assert `rec.Code != http.StatusUnauthorized`. Add `TestListenHTTPRequiresToken`: unset `MCP_PROXY_HTTP_TOKEN`, call `ln, err := listenHTTP("127.0.0.1:0")`, assert `ln == nil`, `err != nil`, `err.Error() == "MCP_PROXY_HTTP_TOKEN is required"`.

### Verify
`go test ./internal/app -run '^(TestHTTPRequiresConfiguredBearerToken|TestListenHTTPRequiresToken)$' -count=1`

**System One approval.** choice=`go` confidence=`0.8688` approved=`yes`

## N9 — MED

- **Finding:** V2 treats no-answer and timeout as non-terminal (`router_v2_wire.go:344-352` in the old tree).
- **Grepika map:** `grepika.outline("internal/app/router_v2_wire.go")`, `grepika.outline("internal/app/router_v2_runtime.go")`, `grepika.outline("internal/app/router_v2_types.go")`, `grepika.search("routerSOScore|SelectWithFallback|local_fallback|RouterNoDecision|so-timeout|so-noul")`. Symbols: `routeV2Guarded` (`internal/app/router_v2_wire.go:213-245`), `routeV2Select` (`router_v2_wire.go:249-297`), `routerSOScore` (`router_v2_wire.go:374-396`), `TwoStageSelect` (`router_v2_runtime.go:420-470`), `SelectWithFallback` (`router_v2_runtime.go:592-626`), `RouterDecision` (`router_v2_types.go:220-245`).
- **Current state:** Still present. `routerSOScore` returns `nil` for `d.Reason != ""` (`router_v2_wire.go:385-387`), empty probabilities (`388-390`), and `d.Choice == ""` (`391-393`). Both timeout (`d.TimedOut == true`) and explicit no-answer (`d.AnswerType == "noul"`, `d.Choice == ""`) therefore become `nil` scores. `SelectWithFallback` treats empty scores as permission to run `LocalCandidateScore` (`router_v2_runtime.go:603-615`) and promotes the local pick to `RouterSelected` when its confidence passes (`622-625`). `routeV2Select` then returns that selected local decision (`router_v2_wire.go:290-297`). `routeV2Guarded` pins it at `router_v2_wire.go:236-240`.
- **Solution:** Make timeout and explicit no-answer terminal before local fallback.
  1. In `internal/app/router_v2_wire.go:374-396`, change `routerSOScore` to return a small struct `routerSOScoreRun` with fields `score func([]Candidate) map[string]float64` and `terminal *RouterDecision`. Inside the score closure, after `d := ask(...)`, set `out.terminal = &RouterDecision{Status: RouterNoDecision, Reason: "so-timeout", Stage: "so"}` when `d.TimedOut`, and `out.terminal = &RouterDecision{Status: RouterNeedsConfirmation, Reason: "so-noul", Stage: "so"}` when `d.AnswerType == "noul"`; return `nil` from the closure in both terminal cases. Keep the existing `d.Reason != ""` and empty-choice `nil` behavior for non-terminal failures so existing empty-answer/local-fallback tests remain valid.
  2. In `routeV2Select` (`router_v2_wire.go:290-297`), call `run := routerSOScore(...)`, pass `run.score` to `SelectWithFallback`, and after the call override `dec` with `*run.terminal` when `run.terminal != nil`; copy metadata fields `SnapshotHash = set.SnapshotHash`, `ManifestHash = manifestHash`, `PolicyHash = policy.Hash()`, `Candidates = set.IDs()` onto the terminal decision. Keep the existing `err != nil` branch only when `run.terminal == nil`.
  3. Update the direct caller in `internal/app/dashboard.go:1587`: use the same `run := routerSOScore(...)`, pass `run.score` to `TwoStageSelect`, and if `run.terminal != nil` replace `dec` with `*run.terminal` plus the same metadata copy.
  4. Do not add `so-timeout`/`so-noul` to `steerFailOpen`. `routeV2Guarded` at `router_v2_wire.go:242-244` already returns the non-selected `passResult("router-v2-"+dec.Reason, true)` with `Router: &dec`; after this change `dec.Status` is terminal and `dec.Selected == ""`, so no local pin is created. The existing `router-v2-so-noul` reason remains non-fail-open and enforcing blocks explicit no-answer; timeout remains routed through the existing non-selected path.
- **Test:** Add `TestAboveLowN9V2NoAnswerAndTimeoutTerminal` to `tests/testdata/internal/app/router_v2_advanced_test.go`. Build a `CandidateSet` with one candidate and call `routeV2Select(state, envelope, set, policy, ask)` with `ask` returning `soDecision{TimedOut: true}`. Assert `dec.Status == RouterNoDecision`, `dec.Reason == "so-timeout"`, `dec.Selected == ""`, `dec.Candidates` non-empty, and `calls == 1`. Repeat with `ask` returning `soDecision{AnswerType: "noul"}`; assert `dec.Status == RouterNeedsConfirmation`, `dec.Reason == "so-noul"`, `dec.Selected == ""`, and `calls == 1`. Also assert the existing local-fallback test `TestHtpLocalFallbackOnEmptySO` stays unchanged because an empty non-timeout/non-noul answer still returns `nil` scores.
- **Verify:** `go test ./internal/app -run '^(TestAboveLowN9V2NoAnswerAndTimeoutTerminal|TestHtpLocalFallbackOnEmptySO|TestHtpLocalFallbackOnSOError)$' -count=1`. Current-state evidence run: `sed -n '279,297p' internal/app/router_v2_wire.go | nl -ba -v279` and `sed -n '592,626p' internal/app/router_v2_runtime.go | nl -ba -v592`.

---

**System One approval.** choice=`go` confidence=`0.8649` approved=`yes`

## R1-4

**Finding.** UI read failures on combo/registry paths were reported as `STATE WRITE FAILED` instead of `STATE UNAVAILABLE`.

**Grepika map.**
- Query `STATE UNAVAILABLE|STATE WRITE FAILED|loadCombo|uiProvider` (grep): `internal/app/ui.go:281` and `:287` (`uiHomePage` read failures -> `STATE UNAVAILABLE`), `:354`, `:402`, `:428`, `:438`, `:472`, `:508`, `:551`, `:569`, `:593`, `:682`, `:687`, `:793`, `:808`, `:871`, `:929`, `:944`, `:959`; write-failure branches at `:475`, `:511`, `:599`, `:606`, `:708`, `:714`, `:750`, `:875`, `:933`; dashboard route-test read error at `internal/app/dashboard.go:1104` (`STATE UNAVAILABLE`).
- Test hits: `tests/testdata/internal/app/e2e_ui_routes_test.go:1127` (`TestUirCorruptStateDegradesLoudly`), `:1168` (`TestUirCorruptComboDegradesLoudly`), `:1198` (`TestUirWriteFailuresAreReported`).

**Current state.** Fixed. UI home maps provider/combo read failures to `STATE UNAVAILABLE` (`ui.go:279-289`); provider/key paths probe reads and use `STATE UNAVAILABLE` for read failures (`ui.go:354`, `:426-447`, `:504-512`); dashboard route-test maps read error to `STATE UNAVAILABLE` (`dashboard.go:1103-1105`). Updated e2e assertions pass.

**Solution.** No production change. Keep read-probe classification separate from write failures. Regression guards: `TestUirCorruptStateDegradesLoudly`, `TestUirCorruptComboDegradesLoudly`, `TestUirWriteFailuresAreReported`.

**Test.** Existing: the three e2e tests above. Needed: none.

**Verify.**
```text
go test ./internal/app -run '^(TestUirCorruptStateDegradesLoudly|TestUirCorruptComboDegradesLoudly|TestUirWriteFailuresAreReported)$' -count=1 -v
```

**System One approval.** choice=`go` confidence=`0.9360` approved=`yes`

## R1-5

**Finding.** Improvement-map doc pinned `readBoundedRegular` at line 446 while tree had it at 453; docfact drift.

**Grepika map.**
- Query `readBoundedRegular` (fts/grep): `internal/app/textnorm.go:453` (`func readBoundedRegular`), `internal/app/diff_guard.go:72`, `tests/testdata/internal/app/textnorm_test.go:79`, `docs/IMPROVEMENT_MAP.md:136` (pinned `textnorm.go:453`), `tests/testdata/scripts/docfacts_test.go:190` (`{"readBoundedRegular", 453}`).
- Query `readBoundedRegular IMPROVEMENT_MAP textnorm.go` (fts): `tests/testdata/scripts/docfacts_test.go:180`, `docs/IMPROVEMENT_MAP.md:136`.

**Current state.** Fixed. `readBoundedRegular` is at `internal/app/textnorm.go:453`; `docs/IMPROVEMENT_MAP.md:136` cites `textnorm.go:453`; docfact test asserts line 453. `TestImprovementMapF10HelpersResolve` passes.

**Solution.** No production change. Keep doc pin synchronized with source. Regression guard: `TestImprovementMapF10HelpersResolve` and docfact pin at `tests/testdata/scripts/docfacts_test.go:190`.

**Test.** Existing: `TestImprovementMapF10HelpersResolve`. Needed: none.

**Verify.**
```text
go test ./scripts -run '^TestImprovementMapF10HelpersResolve$' -count=1
```

**System One approval.** choice=`go` confidence=`0.8982` approved=`yes`

## R10-1

### Finding

Provider health breaker keys are not scoped to the provider, so one provider's failures open the breaker for other providers and `FilterHealthy` drops unrelated candidates.

### Grepika map

`internal/app/router_policy.go` providerBreakerKey, routerBreakerOpenReadOnly, FilterHealthy; `internal/app/router_v2_runtime.go` outcome recording.

### Current state

At HEAD, the breaker key used by `FilterHealthy` omits the provider identity and uses only a shared router-level key. A failure recorded for one provider marks the shared breaker open, so healthy candidates from another provider are filtered out and the router degrades across providers.

### Solution

In `internal/app/router_policy.go`, make `providerBreakerKey(providerID, model)` include the provider identity (provider ID plus normalized base URL when provider ID is empty). Use that key consistently in outcome recording and in `FilterHealthy` when checking `routerBreakerOpenReadOnly`. Do not change breaker thresholds or TTL.

### Test

`TestR10ProviderBreakerKeyedByProvider` in `internal/app/sub14_r10_1_health_test.go`. Record failures for provider `alpha` until its breaker opens; assert `FilterHealthy` still keeps a candidate for provider `beta`, and assert `providerBreakerKey("alpha", "m") != providerBreakerKey("beta", "m")`.

### Verify

`go test ./internal/app -run 'TestR10ProviderBreakerKeyedByProvider' -count=1`

**System One approval.** choice=`go` confidence=`0.9521` approved=`yes`

## R10-2 — MEDIUM — STILL OPEN

### Finding
Dashboard combo run has no overall deadline and ignores cancellation. `/ui/combo/run` calls `RunCombo(..., 0)` with `context.Background()`; 50 steps times three rounds times 1.2 s per hanging probe is about 180 s inside one synchronous handler, and `r.Context()` is never used. Breaker failures are written under provider/model keys, which then suppress later combo runs and the health display. Original refs: `internal/app/dashboard.go:741`, `internal/app/combo.go:61-76`, `internal/app/state.go:28`.

### Grepika map
- `grepika.search("RunCombo context timeout dashboard")` -> `internal/app/dashboard.go`, docs.
- `grepika.search("Rename Truncate rotation audit log")` unrelated; combo symbols mapped from source.
- `internal/app/dashboard.go`: `handleComboRun` lines 762-782; direct call `RunCombo(..., 0)` line 781; `runComboSteps` lines 876-898, call line 897; route wiring line 1380.
- `internal/app/combo.go`: `comboDefaultTimeout = 1200 * time.Millisecond` line 16; `comboMaxRounds = 3` line 52; `RunCombo` lines 61-79; `probeComboStep` lines 82+, `context.WithTimeout(context.Background(), timeout)` line 99; breaker check `routerBreakerOpen(s.Name)` line 94 and record `routerRecord(s.Name, ...)` on failures.
- `comboMaxSteps` / `maxComboSteps` limits used by dashboard validation (`dashboard.go:768-774`); 50 steps cap yields 50 × 3 × 1.2 s worst case.

### Current state
STILL OPEN.

- `handleComboRun` calls `writeJSON(w, http.StatusOK, RunCombo(toComboStepsWithKeys(view, steps, keys), 0))` (`internal/app/dashboard.go:781`).
- `runComboSteps` has the same hardcoded `0` timeout call (`internal/app/dashboard.go:897`).
- `RunCombo` substitutes `comboDefaultTimeout` per probe when timeout <= 0 (`combo.go:61-64`), but has no overall deadline, no context parameter, and no cancellation path.
- Each probe creates `context.WithTimeout(context.Background(), timeout)` (`combo.go:99`), so request cancellation is impossible.
- Handler never uses `r.Context()` for the outbound combo calls.
- Breaker state uses `s.Name` on both check and record (`combo.go:94`, `:110`, `:118`, `:131`), so consecutive dashboard combo runs can be suppressed by breaker failures and reflected in health.
- Existing tests exercise `/ui/combo/run` and `/api/combo/run`, but grep found no regression test for deadline/cancellation or the 180 s synchronous path.

### Solution
Add a bounded, cancellable combo path and wire both dashboard routes to the request context.

1. In `internal/app/combo.go`:
   - Add `var comboDashboardDeadline = 10 * time.Second` and `Canceled bool json:"canceled,omitempty"` on `ComboOutcome`.
   - Add `func RunComboContext(ctx context.Context, steps []ComboStep, timeout time.Duration) ComboOutcome`. Keep `RunCombo(steps, timeout)` as a wrapper calling `RunComboContext(context.Background(), steps, timeout)` so existing callers and tests keep compiling.
   - Before each probe in `RunComboContext`, if `ctx.Err() != nil`, set `out.Canceled = true` and return the partial outcome. After appending a probe result whose `Status == "canceled"`, set `out.Canceled = true` and return immediately instead of starting the next step or round.
   - Change `probeComboStep(ctx context.Context, s ComboStep, timeout time.Duration) ComboResult`. Return `Status: "canceled"` with `Detail: ctx.Err().Error()` before any request when parent `ctx` is done. Create `probeCtx, cancel := context.WithTimeout(ctx, timeout)` and use `probeCtx` for the request. When a request/read error occurs and parent `ctx.Err() != nil`, return `Status: "canceled"` and do not call `routerRecord`. Keep `Status: "timeout"` plus `routerRecord` when only `probeCtx` expired. On a completed upstream response, call `routerRecord` only if parent `ctx.Err() == nil`.
2. In `internal/app/dashboard.go`:
   - `handleComboRun` creates `ctx, cancel := context.WithTimeout(r.Context(), comboDashboardDeadline)` and calls `RunComboContext(ctx, toComboStepsWithKeys(view, steps, keys), comboDefaultTimeout)`; return HTTP 200 with that partial `ComboOutcome`.
   - Change `runComboSteps` to `runComboSteps(ctx context.Context)` and replace its hardcoded `RunCombo(..., 0)` call with `RunComboContext(ctx, ..., comboDefaultTimeout)`.
   - Change `uiComboRun` to `uiComboRun(w http.ResponseWriter, r *http.Request)`, create the same `comboDashboardDeadline` context from `r.Context()`, call `runComboSteps(ctx)`, and render `CANCELED` as the winner when `out.Canceled` is true.

### Test
Add in `tests/testdata/internal/app/combo_test.go` and `tests/testdata/internal/app/dashboard_test.go`:
- `TestR10_2RunComboContextCancelStopsAndKeepsBreakerClosed`: reset breaker state, occupy an `httptest.Server` handler that blocks on `<-r.Context().Done()`, start `RunComboContext(ctx, []ComboStep{{Name: "hang", Base: srv.URL}}, time.Second)` in a goroutine, cancel `ctx` after 30 ms, and assert it returns within 300 ms with `out.Canceled == true`, `len(out.Steps) == 1`, `out.Steps[0].Status == "canceled"`, `out.Winner == ""`, and `routerBreakerOpen("hang") == false`.
- `TestR10_2DashboardComboDeadline`: save, set, and restore `comboDashboardDeadline = time.Second`; start a blocking combo provider server; `POST /api/combo/run`; assert response arrives within 2 s, status is 200, decoded `ComboOutcome` has `Canceled == true`, `Winner == ""`, and `Steps[0].Status == "canceled"`, and the provider/model breaker remains closed.
- Keep existing `TestComboCircuitBreakerSkipsRecentFailure` passing: completed upstream failures still update breaker state; only parent cancellation/deadline skips `routerRecord`.

### Verify
```sh
go test ./internal/app ./tests/testdata/internal/app -run 'TestR10_2|TestCombo|TestDashboard.*Combo'
go test ./...
```

Current tree: source confirms still open; no targeted R10-2 test found.

---

**System One approval.** choice=`go` confidence=`0.8579` approved=`yes`

## R11-1

### Finding
MEDIUM. HTTP write deadline is one shared 30-second budget, armed once headers finish. Body read, each enforcing SO call and upstream call fit their own limits, but total can exceed 30 seconds. Handler ignores write error, so client gets empty reply instead of result and `-32000` frame, with no log. Original refs: `internal/app/transport_http.go:51,720`.

### Grepika map
Symbols: `httpWriteTimeout`, `newTransportServer`, `serveHTTP`, `mcpHTTPHandler`, `proxyHTTP`, `writeHTTPJSONError`. Call path: `serveHTTP` -> `newTransportServer` -> `http.Server` -> handler writes response. Files: `internal/app/transport_http.go`, `internal/app/transport_boundary.go`.

### Current state
**Still exists. Confidence 0.98.** `httpWriteTimeout` is 30 seconds (`internal/app/transport_http.go:59`) and passed to `newTransportServer` (`internal/app/transport_http.go:720`, `internal/app/transport_boundary.go:74-82`). Net/http sets write deadline once after headers, so deadline covers body read and all calls plus response write. Handler discards write errors at `internal/app/transport_http.go:560,576,674` with `_, _ = w.Write(...)` and no logging. If aggregate work reaches 30 seconds, client receives empty reply with no diagnostic frame and no log.

### Solution
In `internal/app/transport_boundary.go`, add `type httpDeadlineWriter struct { http.ResponseWriter; armed bool }` with `Unwrap() http.ResponseWriter`, `arm()` calling `http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(httpWriteTimeout))`, `WriteHeader` calling `arm()` then underlying `WriteHeader`, and `Write` calling `arm()`, underlying `Write(p)`, then `routerAudit("http", "reason", "write-failed", "err", err.Error())` on nonnil error. Keep `newTransportServer` signature unchanged and change `serveHTTP` line 720 to `newTransportServer("", handler, 0)` so the MCP HTTP server has `WriteTimeout: 0`; leave `dashboard.go:1684` unchanged. In `internal/app/transport_http.go`, at the top of the returned `mcpHTTPHandlerUpstream` handler set `w = &httpDeadlineWriter{ResponseWriter: w}`. Every response write now arms a fresh 30-second deadline at first write and logs write errors. `httpWriteTimeout` remains 30 seconds.

### Test
Add `TestHTTPDeadlineWriterArmsOnFirstWrite` in `tests/testdata/internal/app/e2e_http_test.go`. Define `deadlineRecorder` implementing `http.Header`, `WriteHeader`, `Write`, `SetWriteDeadline`; record `deadline time.Time`, `setDeadlineCalls int`, `body []byte`. Create `w := &httpDeadlineWriter{ResponseWriter: rec}`; sleep 40ms; call `n, err := w.Write([]byte("ok"))`; assert `n == 2`, `err == nil`, `rec.setDeadlineCalls == 1`, `time.Until(rec.deadline) > 29*time.Second`, `string(rec.body) == "ok"`. Call `w.Write([]byte("!"))`; assert `rec.setDeadlineCalls == 1`. Call `srv := newTransportServer("127.0.0.1:0", mcpHTTPHandler(), 0)`; assert `srv.WriteTimeout == 0`.

### Verify
`go test ./internal/app -run '^TestHTTPDeadlineWriterArmsOnFirstWrite$' -count=1`

**System One approval.** choice=`go` confidence=`0.8599` approved=`yes`

## R12-1

### Finding
Reported raw non-ASCII bytes in `internal/app/router_v2_runtime.go` and its test fixture were claimed to break the ASCII scan used by evidence verification.

### Grepika map
- `internal/app/router_v2_runtime.go` uses Go Unicode escapes instead of raw non-ASCII bytes.
- `tests/testdata/internal/app/router_v2_types_test.go` uses `\u...` escapes for its fixture markers.
- `scripts/asciiscan/main.go` rejects bytes `>= 0x80`, empty file lists, and missing or non-regular paths.
- `tests/testdata/scripts/releasegate/main_test.go` carries the releasegate evidence guards that bind K12 `ascii clean: 256 files` to the scanned tree.
- `scripts/verify.sh` stage 6 runs the ASCII scan before stage 8 evidence checks.

### Current state
Fixed and verified in `tests/testdata/scripts/releasegate/main_test.go`. Current tree has no raw non-ASCII bytes in the scanned source set; `scripts/asciiscan` reports `ascii clean: 256 files` with exit 0. K12 records the same count and no stale transcript claim remains.

### Solution
No further production code change. Preserve the escaped source text and the releasegate evidence guard that rejects stale ASCII counts. Keep ASCII scanning byte-accurate for future source changes.

### Test
Guard: `tests/testdata/scripts/releasegate/main_test.go:416` `TestCheckEvidenceRejectsStaleTranscript` includes the stale ASCII evidence rejection path, and `:839` `TestShippedEvidencePresentAndCurrent` asserts `checkEvidence(root) == nil` with K12’s clean `256 files` count. `tests/testdata/scripts/asciiscan/main_test.go:37` `TestRunCleanOutputUnchanged` asserts clean output is exactly `ascii clean: N files`.

### Verify
`go run ./scripts/asciiscan internal/app/*.go internal/app/web/* cmd/*/*.go $(find -L scripts -type f -name '*.go' | sort) && go test ./scripts/releasegate -run 'TestCheckEvidenceRejectsStaleTranscript|TestShippedEvidencePresentAndCurrent' -count=1`. Observed `ascii clean: 256 files` with exit 0 and releasegate tests pass on the pinned tree.

**System One approval.** choice=`go` confidence=`0.8494` approved=`yes`

## R13-1

**Finding.** Key removal used a stale list index from a previous tab render, so a concurrent add/remove could delete the wrong key.

**Grepika map.**
- Query `removeKeyByIDLocked keySlotID` (fts): `internal/app/state.go:739` (`keySlotID` comment), `internal/app/ui.go:341` (`uiKeySlot{Index: i + 1, ID: keySlotID(key)}`).
- Query `KEY LIST CHANGED|uiKeySlot|removeKeyByIDLocked` (grep): `internal/app/ui.go:37` (`uiKeySlot`), `internal/app/state.go:749` (`removeKeyByIDLocked`), `internal/app/ui.go:488-503` (remove branch).
- Source symbols: `keySlotID` (`internal/app/state.go:742`), `errKeySlotStale` (`:747`), `removeKeyByIDLocked` (`:749`), `uiKeySlots` (`internal/app/ui.go:334`).

**Current state.** Fixed. Rows carry display index plus a stable hashed id (`state.go:742-745`, `ui.go:341`; rendered at `internal/app/web/index.html:667-674`). Remove reads `id` and deletes by `removeKeyByIDLocked` (`ui.go:488-503`). Stale id returns `KEY LIST CHANGED` (`ui.go:500-502`). The `test` action still uses display index, but it is a read-only probe and deletes nothing.

**Solution.** No production change. Keep the existing stable-id removal path. Regression guard: `TestUIKeyRemoveUsesStableIdentity` (`internal/app/ui_form_test.go:282-309`) plus state slot tests `TestGapStateKeyListRefusalsAndSlots` (`tests/testdata/internal/app/e2e_state_io_test.go:1149`).

**Test.** Existing: `TestUIKeyRemoveUsesStableIdentity`, `TestGapStateKeyListRefusalsAndSlots`. Needed: none.

**Verify.**
```text
go test ./internal/app -run '^TestUIKeyRemoveUsesStableIdentity$' -count=1 -v
go test ./internal/app -run '^TestGapStateKeyListRefusalsAndSlots$' -count=1 -v
```

**System One approval.** choice=`go` confidence=`0.9251` approved=`yes`

## R13-2

**Finding.** Two-file prompt save writes `prompts.json` then `system_prompt.txt`; a crash can split them, and rollback error was discarded.

**Grepika map.**
- Query `loadSystemPrompt loadPrompts prompts.json` (fts): `internal/app/state.go:1142` (`loadSystemPrompt` single-authority comment), `internal/app/dashboard.go:372` (`promptStateProblem`), `tests/testdata/internal/app/e2e_state_io_test.go:1308` (rollback test comment).
- Query `savePromptsFileLocked|rollback|saveSystemPrompt` (grep): `internal/app/state.go:1158` (`saveSystemPrompt`), `internal/app/state.go:1296` (`savePromptsFileLocked`), `internal/app/dashboard.go:538` (`rollbackSnapshots`).
- Direct source hits for discarded rollback: `internal/app/state.go:1199`, `:1362`, `:1366`, `:1408`, `:1412`.
- Source symbols: `loadSystemPrompt` (`state.go:1146`), `saveSystemPrompt` (`:1162`), `savePromptsFileLocked` (`:1296`), `addPromptLocked` (`:1332`), `removePromptLocked` (`:1379`).

**Current state.** Partially fixed. `prompts.json` is the single authority: `loadSystemPrompt` reads only `loadPrompts()` (`state.go:1142-1156`), so a crash split does not make dashboard and SO read different prompts. The residual defect is five discarded rollback errors: `_ = savePromptsFileLocked(old)` at `state.go:1199`, `:1362`, `:1366`, `:1408`, and `:1412`. `TestGapRemoveDefaultPromptRollbackKeepsOriginalSet` (`tests/testdata/internal/app/e2e_state_io_test.go:1311-1340`) covers successful rollback and passes.

**Solution.** Production change in `internal/app/state.go`: add `func promptRollbackError(cause, rollbackErr error) error` next to `savePromptsFileLocked`; return `cause` when `rollbackErr == nil`, otherwise return `errors.Join(cause, fmt.Errorf("prompt rollback failed: %w", rollbackErr))`. In `saveSystemPrompt` (`state.go:1199`), `addPromptLocked` (`state.go:1362`, `:1366`), and `removePromptLocked` (`state.go:1408`, `:1412`), replace `_ = savePromptsFileLocked(old)` plus `return err` with `return promptRollbackError(err, savePromptsFileLocked(old))`. `old` is `[]Prompt`; `Prompt` fields are `Name string` (`json:"name"`) and `Text string` (`json:"text"`). Successful rollback returns the original cause; failed rollback returns an error containing both the original cause and `prompt rollback failed: <rollback error>`. Test change in `tests/testdata/internal/app/e2e_state_io_test.go` (symlink `internal/app/e2e_state_io_test.go`): add `TestPromptRollbackErrorReportsFailure`; set `cause := errors.New("legacy write failed")` and `rollback := errors.New("prompts.json restore failed")`; assert `promptRollbackError(cause, nil) == cause` with literal message `"nil rollback error = %v, want original cause"`; assert `promptRollbackError(cause, rollback)` is non-nil, contains `"legacy write failed"`, and contains `"prompt rollback failed: prompts.json restore failed"` with literal message `"joined error = %v, want cause and rollback failure"`. Keep `TestGapRemoveDefaultPromptRollbackKeepsOriginalSet`.

**Test.** Existing: `TestGapRemoveDefaultPromptRollbackKeepsOriginalSet` asserts `removePrompt("default")` returns an error and `loadPrompts()` equals the pre-call `before` slice. Existing: `TestLoadSystemPromptUsesPromptsJSONOverLegacy` asserts `loadSystemPrompt() == "json newer"`. Existing: `TestPromptAPIReportsCorruptState` asserts status `500` and body contains `"prompt state corrupt"`. Needed: `TestPromptRollbackErrorReportsFailure` asserts `promptRollbackError(cause, nil) == cause`, and joined error contains `"legacy write failed"` and `"prompt rollback failed: prompts.json restore failed"`.

**Verify.**
```text
go test ./internal/app -run '^(TestGapRemoveDefaultPromptRollbackKeepsOriginalSet|TestLoadSystemPromptUsesPromptsJSONOverLegacy|TestPromptAPIReportsCorruptState|TestPromptRollbackErrorReportsFailure)$' -count=1 -v
```

**System One approval.** choice=`go` confidence=`0.8018` approved=`yes`

## R14-1

### Finding
MEDIUM. Post-check pending map is keyed by bare JSON-RPC id, unique per connection only. One bridge serves every HTTP session, so two concurrent requests with id `1` overwrite each other, and first response records outcome for second request's candidate and envelope. In stdio server-to-client frame matching id can swallow client request's entry. Original refs: `internal/app/decision_bridge.go:1133,1155,1409`, `internal/app/transport_http.go:535`.

### Grepika map
Symbols: `decisionBridge`, `observeRouterDecision`, `rememberPending`, `takePending`, `routerPostCheck`, `rpcIDKey`, `responseIDKey`, `mcpHTTPHandler`. Call path: router decision -> `observeRouterDecision` -> `rememberPending(rpcIDKey(...))`; response -> `routerPostCheck` -> `takePending(responseIDKey(...))`. Files: `internal/app/decision_bridge.go`, `internal/app/transport_http.go`.

### Current state
**Still exists. Confidence 0.97.** `observeRouterDecision` stores pending entry under `rpcIDKey(f.ID)` (`internal/app/decision_bridge.go:1133-1134`). `routerPostCheck` retrieves by response id (`internal/app/decision_bridge.go:1195-1200`). One `decisionBridge` is created for shared HTTP handler (`internal/app/transport_http.go:407`). `rememberPending` overwrites same map key (`internal/app/decision_bridge.go:1154`), and `takePending` deletes it (`internal/app/decision_bridge.go:1178-1182`). TTL and max-size pruning exist but do not add connection and session identity.

### Solution
In `internal/app/decision_bridge.go`, add `func routerPendingKey(transport, direction, id string) string { return transport + "\x00" + direction + "\x00" + id }`. Add `transportKey string` and `scope string` to `sessionIdentity`; set `transportKey: sid` and `scope` at identity construction. Change `observeRouterDecision` to accept `transportKey string` and store under `routerPendingKey(transportKey, "client-request", rpcIDKey(f.ID))`; pass `identity.transportKey` from `decideFrameDetailedInner` line 1004, using `"stdio"` when empty. Replace `routerPostCheck` with `routerPostCheck(transportKey string, response []byte, elapsed time.Duration)` that decodes the response frame, returns immediately when `f.Method != ""`, then takes `routerPendingKey(transportKey, "client-request", rpcIDKey(f.ID))`. Update HTTP line 708 to `d.routerPostCheck(identity.transportKey, out.body, elapsed)` and stdio `inspectServerResponse` to `d.routerPostCheck("stdio", frame, 0)`. Retain TTL and max-size pruning.

### Test
Add `TestRouterPendingKeysSeparateHTTPSessions` in `tests/testdata/internal/app/e2e_http_test.go`. Create `d := newDecisionBridge()`. Call `d.rememberPending(routerPendingKey("s1", "client-request", "n:1"), RouterDecision{}, stateEnvelope{Scope:"work"})` and `d.rememberPending(routerPendingKey("s2", "client-request", "n:1"), RouterDecision{}, stateEnvelope{Scope:"home"})`. Call `p1, ok1 := d.takePending(routerPendingKey("s1", "client-request", "n:1"))` and `p2, ok2 := d.takePending(routerPendingKey("s2", "client-request", "n:1"))`; assert `ok1 == true`, `ok2 == true`, `p1.envelope.Scope == "work"`, `p2.envelope.Scope == "home"`, `len(d.pending) == 0`. Add `TestRouterPendingStdioServerRequestSkipsPostCheck`: remember `routerPendingKey("stdio", "client-request", "n:1")`; call `d.routerPostCheck("stdio", []byte(`{"jsonrpc":"2.0","id":1,"method":"sampling/createMessage","params":{}}`), 0)`; assert `_, ok := d.takePending(routerPendingKey("stdio", "client-request", "n:1"))` has `ok == true`.

### Verify
`go test ./internal/app -run '^(TestRouterPendingKeysSeparateHTTPSessions|TestRouterPendingStdioServerRequestSkipsPostCheck)$' -count=1`

**System One approval.** choice=`go` confidence=`0.8205` approved=`yes`

## R15-3

### Finding

Router session store leaks expired entries and allows duplicate keys in its eviction order, causing stale sessions to survive and capacity to shrink.

### Grepika map

`internal/app/router_v2_runtime.go` SessionStore, NewSessionStore, Get, Put; `routerSessions`, `routerSessionKey`, `routerSessionExpiry`.

### Current state

At HEAD, `SessionStore.Get` returns expired entries or deletes only the map entry without removing the key from the order slice. `Put` appends a key even when it already exists, so the same session appears twice and later eviction removes the wrong oldest entry.

### Solution

In `internal/app/router_v2_runtime.go`, make `SessionStore.Get` delete expired entries from both the map and the order slice and return the expired miss. Make `Put` replace an existing key in place without appending a duplicate, remove the prior order entry if present, then append once. On capacity eviction, pop the oldest live key and delete it from the map.

### Test

`TestR15SessionStoreExpiryAndReplace` in `internal/app/sub14_r15_test.go`. Insert key `a`, overwrite key `a`, insert key `b`, assert `len(store.order) == 2` and `Get("a")` returns the latest value. Advance time beyond TTL, assert `Get("a")` misses and `len(store.order) == 1`.

### Verify

`go test ./internal/app -run 'TestR15SessionStoreExpiryAndReplace' -count=1`

**System One approval.** choice=`go` confidence=`0.8986` approved=`yes`

## R15-4

### Finding

`firstMCPServerForTool` selects an MCP server by iterating a Go map, so the selected server is nondeterministic.

### Grepika map

`internal/app/router_v2_policy.go` firstMCPServerForTool; MCP policy map `MCPServers`.

### Current state

At HEAD, `firstMCPServerForTool` ranges over `policy.MCPServers` and returns the first server that permits the tool. Map iteration order is randomized, so the same policy and tool can select different servers across runs and candidate hashes.

### Solution

In `internal/app/router_v2_policy.go`, collect `MCPServers` keys into a slice, sort it with `sort.Strings`, then scan in sorted order and return the first server whose policy permits the tool. Return `""` when none permits it.

### Test

`TestR15FirstMCPServerDeterministic` in `internal/app/sub14_r15_test.go`. Configure servers `zeta` and `alpha` both allowing `read_file`; call `firstMCPServerForTool` 20 times; assert every result equals `"alpha"`.

### Verify

`go test ./internal/app -run 'TestR15FirstMCPServerDeterministic' -count=1`

**System One approval.** choice=`go` confidence=`0.9784` approved=`yes`

## R16-1

### Finding

Hysteresis hold is process-global per engine generation, so a strong admit on one request promotes any later unrelated low-confidence request in the 0.75-0.80 band to admit.

### Grepika map

`internal/app/decision_bridge.go` decisionBridge hold fields, setHold, holdStrongFor, decideFrame low-conf promotion; `internal/app/router_v2_runtime.go` pin generation.

### Current state

At HEAD, `decisionBridge` stores only `holdGen`, `holdUntil`, and `holdStrong`. After a request is admitted at confidence > 0.8, `setHold` arms the hold for the whole generation. `holdStrongFor` checks only generation and time, so a second, unrelated request with confidence 0.79 is promoted with reason `so-admit-hysteresis` and pinned.

### Solution

In `internal/app/decision_bridge.go`, add `holdKey [32]byte` to `decisionBridge`. Pass the request cache key into `setHold(finalGen, result.LastDecision.Conf, key)` and into `holdStrongFor(gen, key)`. In `setHold`, store `key`; in `holdStrongFor`, require `d.holdKey == key` in addition to generation, strong flag, and TTL. Reset `holdKey` when the generation changes. Keep the variadic key parameter form only if existing callers omit it; production calls pass the key.

### Test

`TestFix14HysteresisDoesNotPromoteUnrelatedRequest` in `internal/app/e2e_cache_calib_test.go`: admit frame 1 at 0.87, set stub answer to 0.79, call frame 2; assert `live.Decision != decPin`, `live.Reason != "so-admit-hysteresis"`, cached replay matches live, and stub count equals `2`. Update `TestSimFA8StickyPinStrictHit/hysteresis_hold_after_0_8` in `internal/app/e2e_router_calib_test.go` to assert `r.Decision != decPin`, `r.Covered == false`, `r.Abstained == true`, and `r.Reason == "so-low-conf"`.

### Verify

`go test ./internal/app -run 'TestFix14HysteresisDoesNotPromoteUnrelatedRequest|TestSimFA8StickyPinStrictHit' -count=1`

**System One approval.** choice=`go` confidence=`0.9016` approved=`yes`

## R17-1

### Finding

`LoadRouterPolicy` silently accepts unknown JSON fields, so a typo such as `mcp_server` disables policy configuration instead of failing startup.

### Grepika map

`internal/app/router_v2_policy.go` LoadRouterPolicy, decode path; RouterPolicy JSON tags.

### Current state

At HEAD, the policy loader decodes JSON without `DisallowUnknownFields`. A misspelled key is ignored, the resulting zero-value policy or default policy is accepted, and the operator sees no error while the intended allowlist or rollout settings are absent.

### Solution

In `internal/app/router_v2_policy.go`, decode policy files with `json.NewDecoder` and call `dec.DisallowUnknownFields()` before `Decode`. Return the decode error. Keep `MCPServers` optional because the default policy omits it; do not add a required-field check for it.

### Test

`TestLoadRouterPolicyRejectsUnknownFields` in `internal/app/sub14_r17_r18_r22_test.go`. Write a policy file containing `{"version":2,"mcp_server":{}}`; call `LoadRouterPolicy`; assert error is non-nil. Also load a valid `{"version":2}` file and assert error is nil.

### Verify

`go test ./internal/app -run 'TestLoadRouterPolicyRejectsUnknownFields' -count=1`

**System One approval.** choice=`go` confidence=`0.9414` approved=`yes`

## R18-1 — MEDIUM — FIXED

### Finding
Blocked rotation target erased the whole audit log. When `os.Rename(path, path+".1")` failed (for example `.1` was a non-empty directory), code called `f.Truncate(0)` and returned success, destroying every prior row with no warning and no audit row. `clearLogs` could not repair it because `os.Remove` ignores a directory; each later 8 MiB cycle wiped the log again. Original refs: `internal/app/router_policy.go:691-699`, `internal/app/logs.go:168`.

### Grepika map
- `grepika.search("Rename Truncate rotation audit log")` -> `internal/app/router_policy.go`, tests, audit docs.
- `internal/app/router_policy.go` symbols: `openAuditFileLocked` lines 676-715, `appendAuditLine` lines 613-628, `openAuditFile` lines 591-607, `routerAuditMaxBytes` line 22.
- Callers/uses: `openAuditFileLocked` used by `openAuditFile` (`:606`) and `appendAuditLine` (`:621`); `clearLogs` in `internal/app/logs.go:144-176` removes only `path + ".1"` best effort.
- Test: `tests/testdata/internal/app/sub14_r17_r18_r22_test.go:119-140` `TestAuditRotationFailureKeepsLog`.

### Current state
FIXED. `internal/app/router_policy.go:691-698` now handles `os.Rename` failure by closing the file and returning the error:

```go
if st.Size() > routerAuditMaxBytes {
    if err := os.Rename(path, path+".1"); err != nil {
        f.Close()
        return nil, err
    }
```

There is no `f.Truncate(0)` on the failure path. The existing audit file is preserved, the current append fails rather than reporting success, and a test verifies the original log length remains unchanged.

### Solution
No production change needed. Preserve this fail-closed rotation behavior and its regression test. Existing test already covers blocked rotation target as a directory and asserts old log is not shrunk.

### Test
Existing regression: `tests/testdata/internal/app/sub14_r17_r18_r22_test.go:119-140`:
- Creates audit file larger than `routerAuditMaxBytes`.
- Creates blocking directory at `path + ".1"`.
- Calls `appendAuditLine` and requires an error.
- Reads live file and requires exact original byte length.

### Verify
```sh
go test ./tests/testdata/internal/app -run 'TestAuditRotationFailureKeepsLog'
go test ./...
```

Current tree: fix and regression test verified by source inspection; full command output not run in this report task.

---

**System One approval.** choice=`go` confidence=`0.8854` approved=`yes`

## R19-1

**Finding.** Claimed `providerSafe` treats unrecognized safety names as safe, letting `ProviderSafety{Name: "unchecked"}` pass `HasLocalOnlyData` for local-only routing.

**Grepika map.**
- Query `providerSafe ProviderSafety HasLocalOnlyData` (fts/grep): only `docs/SO_ROUTER_MUST_HAVES.md:190` and `docs/ABOVE_LOW_FINDINGS.md:343`; zero source hits.
- Query `providerSafe|ProviderSafety|HasLocalOnlyData` (grep): no hits under `internal`, `cmd`, or `scripts`.
- History check: `git log --all -G'providerSafe|ProviderSafety|decodeProviderLine|sanitizeMessages|HasLocalOnlyData' -- internal/app` count 0.

**Current state.** Not present / not reproducible. Current provider model is `providerMeta` (`internal/app/provider.go:30-40`) with region/retention/tenant/zdr/context/signals fields; no `ProviderSafety`, `providerSafe`, or `HasLocalOnlyData` symbol exists in source or committed `internal/app` history. The cited behavior cannot execute in this tree.

**Solution.** Close as not reproducible; no production change. Doc guard: mark R19-1 closed/not reproducible in `docs/ABOVE_LOW_FINDINGS.md` (and keep this report as evidence). Test guard: none needed for absent code; do not add a fake safety type just for this finding.

**Test.** Existing: none for this absent symbol. Needed: none; optional source-presence assertion is unnecessary and brittle.

**Verify.**
```text
grep -rn 'providerSafe\|ProviderSafety\|HasLocalOnlyData' internal cmd scripts --include='*.go'
git log --all --oneline -G'providerSafe|ProviderSafety|HasLocalOnlyData' -- internal/app
```

**System One approval.** choice=`go` confidence=`0.8982` approved=`yes`

## R19-2

**Finding.** Claimed `decodeProviderLine` accepts duplicate JSON keys with last-wins, so a provider line with two `name` fields silently uses the second.

**Grepika map.**
- Query `decodeProviderLine parseRegistryLines` (fts/grep): only `docs/SO_ROUTER_MUST_HAVES.md:191` and `docs/ABOVE_LOW_FINDINGS.md:349` for `decodeProviderLine`; source hits are `internal/app/provider.go:215` (`parseRegistryLines`), `internal/app/dashboard.go:203` (`parseRegistryLinesForEdit`), `tests/testdata/internal/app/e2e_provider_registry_test.go:67`, `tests/testdata/internal/app/router_v2_guard_test.go:216`.
- Query `decodeProviderLine|parseRegistryLines` (grep): zero `decodeProviderLine` source hits.
- History check: no `decodeProviderLine` in `internal/app` commits.

**Current state.** Not present / not reproducible. Provider registry lines are comma-separated text parsed by `parseRegistryLines` (`provider.go:307-364`), not JSON objects, so duplicate JSON keys in one provider line cannot occur. Duplicate provider names across separate lines intentionally use last-wins and are covered by `TestLoadRegistryDuplicateLastWins`, which passes.

**Solution.** Close as not reproducible; no production change. Doc guard: mark R19-2 closed/not reproducible in `docs/ABOVE_LOW_FINDINGS.md`. Test guard: existing `TestLoadRegistryDuplicateLastWins` guards the real duplicate-name behavior; add no JSON-line decoder.

**Test.** Existing: `TestLoadRegistryDuplicateLastWins`. Needed: none.

**Verify.**
```text
grep -rn 'decodeProviderLine' internal cmd scripts --include='*.go'
go test ./internal/app -run '^TestLoadRegistryDuplicateLastWins$' -count=1 -v
```

**System One approval.** choice=`go` confidence=`0.9396` approved=`yes`

## R19-3

**Finding.** Claimed `sanitizeMessages` keeps last N messages by raw position after dropping empties, so a system prompt can be dropped while an older user turn is kept and a tool result can separate from its call.

**Grepika map.**
- Query `sanitizeMessages messages history` (fts): only `docs/SO_ROUTER_MUST_HAVES.md:192` and `docs/ABOVE_LOW_FINDINGS.md:355`; no source hits.
- Query `sanitizeMessages|Messages` (grep): `internal/app/ui.go:134` (`uiWriteMessages` toast map), `tests/testdata/internal/app/ui_form_test.go:19` (`TestUIAddProviderMessages`), `internal/app/textnorm.go:69` (`"messages"` key name). No message-history sanitizer.
- History check: no `sanitizeMessages` in `internal/app` commits.

**Current state.** Not present / not reproducible. No `sanitizeMessages` symbol or message-history trimming path exists. `Messages`/`messages` appear only as a normalized key name (`textnorm.go:69`) and UI toast map (`ui.go:134-151`); cited `router_policy.go:592-600` is audit-file code, not message sanitization.

**Solution.** Close as not reproducible; no production change. Doc guard: mark R19-3 closed/not reproducible in `docs/ABOVE_LOW_FINDINGS.md`. Test guard: none needed for absent code.

**Test.** Existing: none for this absent symbol. Needed: none.

**Verify.**
```text
grep -rn 'sanitizeMessages' internal cmd scripts --include='*.go'
git log --all --oneline -G'sanitizeMessages' -- internal/app
```

**System One approval.** choice=`go` confidence=`0.9155` approved=`yes`

## R2-E1: route-test production state and mode labels

### Finding

`/api/router/v2/route-test` sends caller state directly to `routerSOScore`, skips production state building, has no pin refusal in enforcing mode, and returns no mode label. The decoded-JSON secret scan is already fixed. State sanitization, enforcing pin refusal, and response labels remain open.

### Grepika map

- Queries: `refs handleRouterRouteTest`, `refs routerSOScore`, `refs TwoStageSelect`, `refs buildSOStateDetailed`, `refs askSOQ`, `refs soMode`, search `route-test`.
- Symbols: `handleRouterRouteTest`, `buildSOStateDetailed`, `routerSOScore`, `askSOQ`, `soMode`, `RouterDecision`.
- Files and lines:
  - `internal/app/dashboard.go:1063` route dispatch.
  - `internal/app/dashboard.go:1542-1596` route-test handler.
  - `internal/app/decision_bridge.go:429-469` `buildSOStateDetailed`.
  - `internal/app/router_v2_wire.go:374-430` `routerSOScore`.
  - `internal/app/gate.go:509-558` `askSOQ`.
  - `internal/app/gate.go:883-960` SO POST.
  - `tests/testdata/internal/app/dashboard_test.go:903-925` route-test endpoint test.
  - `tests/testdata/internal/app/fix14_test.go:47-60` decoded secret scan test.

### Current state

At `internal/app/dashboard.go:1586-1587`, `req.CallSO` calls `TwoStageSelect(set, policy, routerSOScore(req.State, "", askSOQ))`. `req.State` reaches SO without `buildSOStateDetailed`. The handler has no `soMode()` check. It writes bare `RouterDecision` at line 1595 with no mode, policy source, or decision source fields.

### Solution

1. In `handleRouterRouteTest`, before candidate selection, add the enforcing refusal:

```go
if req.CallSO && soMode() == soModeEnforcing {
	writeJSON(w, http.StatusConflict, map[string]any{
		"error":   "route-test live SO disabled in enforcing mode",
		"so_mode": soMode(),
	})
	return
}
```

2. For allowed live SO calls, build state through `buildSOStateDetailed`:

```go
stateRequest, _ := json.Marshal(map[string]string{"state": req.State})
state, err := buildSOStateDetailed(string(stateRequest))
if err != nil || state == "" {
	writeAPIError(w, "state unavailable")
	return
}
dec, err = TwoStageSelect(set, policy, routerSOScore(state, "", askSOQ))
```

The `state == ""` branch returns before any SO POST. `routerSOScore` never receives `req.State`.

3. Add a local response type in `internal/app/dashboard.go`:

```go
type routerRouteTestResponse struct {
	RouterDecision
	SOMode         string `json:"so_mode"`
	PolicySource   string `json:"policy_source"`
	DecisionSource string `json:"decision_source"`
}
```

Set values on the success response:

- `SOMode: soMode()`.
- `PolicySource: "default"` when `req.Policy == nil`.
- `PolicySource: "request"` when `req.Policy != nil`.
- `DecisionSource: "live_so"` when `req.CallSO == true`.
- `DecisionSource: "replay"` when `req.CallSO == false`.

Write `routerRouteTestResponse` at HTTP 200. Embedded `RouterDecision` keeps every existing top-level JSON field.

### Test

Add these functions to `tests/testdata/internal/app/dashboard_test.go`:

- `TestRouterRouteTestEnforcingRefusesLiveSO`
  - Set `WALSY_SO_MODE` to `soModeEnforcing`.
  - POST valid candidates with `call_so: true`.
  - Assert HTTP status `409`.
  - Assert response `error == "route-test live SO disabled in enforcing mode"`.
  - Assert response `so_mode == "enforcing"`.
  - Assert zero requests reached the SO test server.
- `TestRouterRouteTestLiveSOUsesBuiltState`
  - Set `WALSY_SO_MODE` to `soModeAdvisory`.
  - Configure the SO test server to capture its POST body and return one valid SO decision response.
  - Set route-test state to `"contact user@example.com"` and `call_so: true`.
  - Compute `built, _ := buildSOStateDetailed("{\"state\":\"contact user@example.com\"}")`.
  - Assert HTTP status `200`.
  - Assert captured SO body field `state == built`.
  - Assert captured SO body string does not contain `"user@example.com"`.
  - Assert response `decision_source == "live_so"`.
- `TestRouterRouteTestLabelsReplayAndPolicy`
  - Set `WALSY_SO_MODE` to `soModeAdvisory`.
  - Replay request without `policy`: assert `so_mode == "advisory"`, `policy_source == "default"`, `decision_source == "replay"`.
  - Replay request with valid `policy`: assert `policy_source == "request"`, `decision_source == "replay"`.

Keep `TestRouteTestScansDecodedSecret` unchanged.

### Verify

```sh
gofmt -w internal/app/dashboard.go tests/testdata/internal/app/dashboard_test.go
CGO_ENABLED=0 go test -count=1 ./internal/app -run '^(TestRouterRouteTestEndpoint|TestRouterRouteTestEnforcingRefusesLiveSO|TestRouterRouteTestLiveSOUsesBuiltState|TestRouterRouteTestLabelsReplayAndPolicy|TestRouteTestScansDecodedSecret)$'
CGO_ENABLED=0 go test -count=1 ./internal/app
```

Acceptance: route-test refuses live SO in enforcing mode. Allowed live SO receives only state produced by `buildSOStateDetailed`. Every successful response states `so_mode`, `policy_source`, and `decision_source`.

**System One approval.** choice=`go` confidence=`0.9372` approved=`yes`

## R2-E2: remove caller-attested `/api/release`

### Finding

`/api/release` returns `stable_release` from four caller-supplied booleans. `soReleaseComplete` sends SO a fixed question with no evidence of those booleans. A local caller can post four true values and obtain a true release signal. The endpoint is advisory and writes nothing, but it is still an unsafe trust boundary.

### Grepika map

- Queries: `refs soReleaseComplete`, search `soReleaseComplete` and `stable_release`.
- Symbols: `soReleaseComplete`, dashboard route dispatch, `/api/release` handler.
- Files and lines:
  - `internal/app/dashboard.go:900-973` `soReleaseComplete` and fixed SO request.
  - `internal/app/dashboard.go:1305-1325` release response built from caller booleans.
  - `internal/app/dashboard.go` dashboard route dispatch.
  - `tests/testdata/internal/app/e2e_dashboard_gap_test.go:125-244` tests calling `soReleaseComplete`.
  - `tests/testdata/internal/app/dashboard_test.go` release endpoint cases.
  - `docs/SO_ROUTER_MUST_HAVES.md:58` finding statement.
  - `docs/ABOVE_LOW_FINDINGS.md:365-367` audit entry.

### Current state

- POST body supplies `stable_release`, `f1_build_equivalence`, `verify_pass`, `so_final_complete`, and `m1_approval`.
- Handler passes these values into the release decision path.
- `soReleaseComplete` calls the same SO endpoint with a fixed question and no evidence object.
- No server-side verifier exists inside the dashboard for the four facts.
- Local caller can therefore induce `stable_release: true`.

### Solution

- Remove `/api/release` from dashboard route dispatch and route allowlists.
- Delete the release handler branch.
- Delete `soReleaseComplete` and its SO call.
- Do not attempt to preserve caller booleans as advisory input.
- Release decisions remain with `scripts/releasegate`, which owns verification artifacts and approval evidence.
- If compatibility requires an explicit tombstone, return 410 with a fixed error and never call SO or emit release verdict fields.

### Test

- POST `/api/release` with all four booleans true returns 404, or 410 if tombstone is chosen.
- Response contains no `stable_release: true`.
- SO stub hit count remains zero.
- Remove or update tests that expect caller booleans to reach SO or produce a release verdict.
- Keep `scripts/releasegate` tests unchanged.

### Verify

```sh
gofmt -w internal/app/dashboard.go tests/testdata/internal/app/dashboard_test.go tests/testdata/internal/app/e2e_dashboard_gap_test.go
CGO_ENABLED=0 go test -count=1 ./internal/app -run '^(Test.*Release.*|Test.*Dashboard.*)$'
CGO_ENABLED=0 go test -count=1 ./internal/app
```

Acceptance: no dashboard request can produce a true release signal or call SO with caller-chosen release attestations.

**System One approval.** choice=`go` confidence=`0.8079` approved=`yes`

## R2-F1: confirmation `selected` value and exit contract

### Finding

Exit code 2 was documented as `no_decision` only while the CLI also returned it for `needs_confirmation`. The current documentation now includes both statuses. The remaining defect is that CLI confirmation emits an empty `selected` field while the doc tells the host to ask about `selected`, and the runtime confirms `confirm[0].ID`.

### Grepika map

- Queries: `refs RunRouterCLI`, `refs writeRouterCLIDecision`, search `routerCLI`.
- Symbols: `RunRouterCLI`, `writeRouterCLIDecision`, `RouterDecision`.
- Files and lines:
  - `internal/app/router_v2_cli.go:27-74` entry and decision flow.
  - `internal/app/router_v2_cli.go:89-103` confirmation branch.
  - `internal/app/router_v2_cli.go:104-125` exit mapping.
  - `docs/SYSTEM_ONE_ROUTER_SKILL.md:38-45` exit table and confirmation instruction.
  - `tests/testdata/internal/app/router_v2_cli_test.go:43-75` no-decision and confirmation tests.
  - runtime comparison: `routeV2Select` confirmation behavior.

### Current state

- `writeRouterCLIDecision` returns 0 only for status `selected`, and 2 for `no_decision` and `needs_confirmation`.
- The documentation already maps exit 2 to both statuses.
- The confirmation branch sets status and confirmation candidates but does not set `decision.Selected`.
- `TestRouterCLIConfirmation` currently expects `Selected == ""`, encoding the mismatch.
- `IsSelected` remains false for confirmation, which is correct because confirmation is not applied selection.

### Solution

- In `RunRouterCLI` confirmation handling, set `decision.Selected = confirm[0].ID`.
- Keep `decision.Status = "needs_confirmation"`.
- Keep the confirmation candidate list and exit code 2.
- Do not change `writeRouterCLIDecision` or `IsSelected`.
- Keep documentation as is.

### Test

Update `TestRouterCLIConfirmation`:

- Assert exit code 2.
- Assert status `needs_confirmation`.
- Assert `Selected` is the high-risk candidate ID.
- Assert JSON field `selected` matches that ID.
- Assert confirmation candidates include the same ID.
- Keep `TestRouterCLINoDecision` asserting exit 2 and empty `selected`.

### Verify

```sh
gofmt -w internal/app/router_v2_cli.go tests/testdata/internal/app/router_v2_cli_test.go
CGO_ENABLED=0 go test -count=1 ./internal/app -run '^(TestRouterCLIConfirmation|TestRouterCLINoDecision|TestRouterCLISelected)$'
CGO_ENABLED=0 go test -count=1 ./internal/app
```

Acceptance: a host seeing exit 2 reads `status`, shows the exact `selected` candidate for confirmation, and can distinguish `no_decision` by status.

**System One approval.** choice=`go` confidence=`0.8025` approved=`yes`

## R2-F2: manifest must be the sole candidate universe

### Finding

When `--manifest` is supplied, selection can still pick a candidate present only in `--input`. The merged input row keeps self-declared `verified`, `available`, and `permissions`, while the documented contract requires the selected ID to belong to the manifest.

### Grepika map

- Queries: `refs DiscoverCandidateManifest`, search `DiscoverCandidateManifest`, search `manifest`.
- Symbols: `RunRouterCLI`, `DiscoverCandidateManifest`, `CandidateSet`, `NewCandidateSet`.
- Files and lines:
  - `internal/app/router_v2_cli.go:58-64` manifest merge call.
  - `internal/app/router_v2_runtime.go:230-263` `DiscoverCandidateManifest`.
  - `internal/app/router_v2_policy.go:802-810` selected ID contract.
  - `tests/testdata/internal/app/router_v2_runtime_test.go:199-260` discovery tests.
  - `tests/testdata/internal/app/router_v2_cli_test.go` CLI tests.
  - `docs/SYSTEM_ONE_ROUTER_SKILL.md` manifest contract.

### Current state

`RunRouterCLI` builds `set` from `input.Candidates` and calls `DiscoverCandidateManifest(*manifestPath, set)`. Discovery preserves base rows absent from the manifest. An input-only candidate remains scoreable, keeps caller-declared flags, and can win selection.

### Solution

Change one branch in `RunRouterCLI` at `internal/app/router_v2_cli.go:58-64`.

- When `*manifestPath != ""`, call `DiscoverCandidateManifest(*manifestPath, NewCandidateSet("cli", nil))`.
- Assign the returned set to `set` and use it for `FilterCandidatesWithSignals`, `TwoStageSelect`, replay, and confirmation.
- When `*manifestPath == ""`, keep the existing `NewCandidateSet("cli", input.Candidates)` set.
- Do not change `DiscoverCandidateManifest`. Its merge behavior stays intact. The CLI passes an empty base in manifest mode.

Result: manifest rows are the complete candidate universe in manifest mode. Input scores for IDs absent from the manifest have no candidate row to match.

### Test

Add these functions to `tests/testdata/internal/app/router_v2_cli_test.go`:

- `TestRouterCLIManifestExcludesInputCandidate`
  - Manifest contains only `tool.manifest`.
  - Input contains `tool.manifest` and `tool.input`.
  - Scores are `tool.input: 1.0` and `tool.manifest: 0.5`.
  - Policy minimum confidence is `0.4`.
  - Assert `code == 0`.
  - Assert `decision.Status == RouterSelected`.
  - Assert `decision.Selected == "tool.manifest"`.
- `TestRouterCLIManifestNoInputFallback`
  - Manifest contains only `tool.manifest`.
  - Input contains `tool.input`.
  - Scores contain only `tool.input: 1.0`.
  - Assert `code == 2`.
  - Assert `decision.Status == RouterNoDecision`.
  - Assert `decision.Selected == ""`.
- `TestRouterCLIManifestIgnoresInputOnlyMetadata`
  - Manifest contains `tool.manifest` with no digest.
  - Input contains `tool.manifest` with `Verified: true`, `Available: true`, and broad permissions.
  - Assert `code == 2`.
  - Assert `decision.Selected == ""`.
  - Assert no candidate is selected from the input-declared metadata.

Keep `TestRouterCLISelected` as the no-manifest regression test.

### Verify

```sh
gofmt -w internal/app/router_v2_cli.go tests/testdata/internal/app/router_v2_cli_test.go
CGO_ENABLED=0 go test -count=1 ./internal/app -run '^(TestRouterCLIManifestExcludesInputCandidate|TestRouterCLIManifestNoInputFallback|TestRouterCLIManifestIgnoresInputOnlyMetadata|TestRouterCLISelected|TestRouterV2DiscoverCandidateManifest)$'
CGO_ENABLED=0 go test -count=1 ./internal/app
```

Acceptance: manifest mode returns only IDs from the validated manifest. Input-only IDs cannot be selected, cannot become confirmation candidates, and cannot supply candidate metadata.

**System One approval.** choice=`go` confidence=`0.8450` approved=`yes`

## R2-F3: validate manifests in select and replay

### Finding

Only `--check` calls `validateRouterManifest`. Select and replay call `DiscoverCandidateManifest` without validation. Empty, duplicate-ID, bad-digest, missing-ID, and oversized manifests reach selection. An empty manifest can fall back to input candidates through the R2-F2 merge path.

### Grepika map

- Queries: `refs validateRouterManifest`, `refs DiscoverCandidateManifest`, search `validateRouterManifest`.
- Symbols: `RunRouterCLI`, `routerCLICheck`, `validateRouterManifest`, `DiscoverCandidateManifest`.
- Files and lines:
  - `internal/app/router_v2_cli.go:48-64` normal CLI path.
  - `internal/app/router_v2_cli.go:165-184` check path calls validation.
  - `internal/app/router_v2_cli.go:186-229` `validateRouterManifest` rules and size cap.
  - `internal/app/router_v2_runtime.go:230-263` discovery without validation.
  - `tests/testdata/internal/app/router_v2_guard_test.go:225-249` bad digest check test.
  - `docs/SO_ROUTER_MUST_HAVES.md:50` finding statement.

### Current state

`routerCLICheck` validates at `internal/app/router_v2_cli.go:170`. `RunRouterCLI` reaches `DiscoverCandidateManifest` at line 60 without calling `validateRouterManifest`. The check path and select path enforce different rules.

### Solution

Add one validation call in `RunRouterCLI` inside the existing `if *manifestPath != ""` branch at `internal/app/router_v2_cli.go:59`, before `DiscoverCandidateManifest`.

```go
if err := validateRouterManifest(*manifestPath); err != nil {
	fmt.Fprintf(errOut, "walsy-router: %v\n", err)
	return 1
}
```

Keep the existing `DiscoverCandidateManifest` call immediately after the validation block. This single path covers select, replay, and confirmation because all three run through `RunRouterCLI`. `routerCLICheck` keeps its existing validation call. The R2-F2 empty-base call removes input fallback after validation succeeds.

### Test

Add these functions to `tests/testdata/internal/app/router_v2_cli_test.go`:

- `TestRouterCLISelectRejectsInvalidManifest`
  - Table cases: `empty`, `duplicate`, `bad-digest`, `missing-id`, `oversized`.
  - Call `RunRouterCLI` with `--manifest`, `--input`, and `--policy`.
  - For every case assert `code == 1`.
  - For every case assert `stdout == ""`.
  - Assert `empty` stderr contains `"manifest has no candidates"`.
  - Assert `duplicate` stderr contains `"duplicate candidate id"`.
  - Assert `bad-digest` stderr contains `"digest"`.
  - Assert `missing-id` stderr contains `"empty id"`.
  - Assert `oversized` stderr contains `"manifest exceeded size cap"`.
- `TestRouterCLIReplayRejectsInvalidManifest`
  - Use a bad-digest manifest with `--replay`.
  - Assert `code == 1`.
  - Assert `stdout == ""`.
  - Assert stderr contains `"digest"`.
- `TestRouterCLIEmptyManifestNoInputFallback`
  - Manifest has zero candidates.
  - Input has a valid high-scoring candidate.
  - Assert `code == 1`.
  - Assert `stdout == ""`.
  - Assert stderr contains `"manifest has no candidates"`.

Keep `TestCLIRejectsBadManifestDigest` as the `--check` regression test.

### Verify

```sh
gofmt -w internal/app/router_v2_cli.go tests/testdata/internal/app/router_v2_cli_test.go
CGO_ENABLED=0 go test -count=1 ./internal/app -run '^(TestRouterCLISelectRejectsInvalidManifest|TestRouterCLIReplayRejectsInvalidManifest|TestRouterCLIEmptyManifestNoInputFallback|TestCLIRejectsBadManifestDigest)$'
CGO_ENABLED=0 go test -count=1 ./internal/app
```

Acceptance: select, replay, and check reject the same invalid manifests with exit code 1 and no decision output.

**System One approval.** choice=`go` confidence=`0.9242` approved=`yes`

## R2-F4: remove dead raw trace promise

### Finding

The docs promise an opt-in raw trace when `WALSY_ROUTER_RAW=on`, including secret scanning and a hash of the raw model payload. `WriteRawJEV` has test callers only. Production never writes a raw trace. `RawJEVHash` hashes the selected decision, not raw SO HTTP bytes.

### Grepika map

- Queries: `refs WriteRawJEV`, `refs ScanRawJEV`, `refs routerRawHash`, search `raw jev`, search `WriteRawJEV`.
- Symbols: `WriteRawJEV`, `ScanRawJEV`, `RawJEVRecord`, `routerRawHash`, `RouterDecision.RawJEVHash`.
- Files and lines:
  - `internal/app/router_v2_receipt.go:23-24` raw trace env and cap constants.
  - `internal/app/router_v2_receipt.go:309-383` raw trace enabled, regexes, `ScanRawJEV`, `WriteRawJEV`.
  - `internal/app/router_v2_types.go:388-397` `RawJEVRecord`.
  - `internal/app/router_v2_wire.go:218` hash assignment.
  - `internal/app/router_v2_wire.go:415-419` `routerRawHash`.
  - `tests/testdata/internal/app/router_v2_receipt_test.go:186-250` direct raw writer tests.
  - `docs/SYSTEM_ONE_ROUTER_SKILL.md:62` raw payload hash claim.
  - `docs/SYSTEM_ONE_ROUTER_SKILL.md:84-86` raw trace claim.

### Current state

No production caller reaches `WriteRawJEV`. The only implementation and tests sit on an unreachable path. The documentation describes a feature that does not run. The emitted `raw_jev_sha256` value is SHA-256 over `Status`, `Selected`, `JEVChoice`, and `Stage`, not over raw SO bytes.

### Solution

Remove the dead raw trace path and make the hash documentation match the value already emitted.

1. In `internal/app/router_v2_receipt.go`:
   - Delete `routerRawTraceEnv`.
   - Delete `routerRawTraceMaxRunes`.
   - Delete `RouterRawTraceEnabled`.
   - Delete `rawJEVBearerRE`, `rawJEVKeyRE`, `rawJEVPrivateKeyRE`, and `rawJEVEmailRE`.
   - Delete `ScanRawJEV`.
   - Delete `WriteRawJEV`.
   - Remove imports used only by those symbols.
2. In `internal/app/router_v2_types.go`:
   - Delete `RawJEVRecord`.
   - Keep `RouterDecision.RawJEVHash` and its JSON tag `raw_jev_sha256`.
3. In `internal/app/router_v2_wire.go`:
   - Rename `routerRawHash` to `routerDecisionJEVHash`.
   - Keep the exact hash input `d.Status.String() + "\x00" + d.Selected + "\x00" + d.JEVChoice + "\x00" + d.Stage`.
   - Update the call at line 218 to `dec.RawJEVHash = routerDecisionJEVHash(dec)`.
4. In `docs/SYSTEM_ONE_ROUTER_SKILL.md`:
   - Change line 62 to describe `raw_jev_sha256` as SHA-256 of `status`, `selected`, `jev_choice`, and `stage`.
   - Replace lines 84-86 with a statement that no raw trace file is written and `WALSY_ROUTER_RAW` is not read.

Result: no dead raw writer remains. `raw_jev_sha256` keeps its wire name and keeps the same value, and docs describe that value exactly.

### Test

In `tests/testdata/internal/app/router_v2_receipt_test.go`:

- Delete `TestRawJEVScanRejectsSecrets`.
- Delete `TestRawJEVWriteDisabledByDefault`.
- Delete `TestRawJEVWriteEnabledWritesLine`.
- Add `TestRouterDecisionJEVHashMatchesDecisionFields`
  - Build `d := RouterDecision{Status: RouterSelected, Selected: "tool.a", JEVChoice: "tool.a", Stage: "final"}`.
  - Compute expected bytes `[]byte("selected\x00tool.a\x00tool.a\x00final")`.
  - Compute `sum := sha256.Sum256(expected)`.
  - Assert `routerDecisionJEVHash(d) == hex.EncodeToString(sum[:])`.
  - Assert `len(routerDecisionJEVHash(d)) == 64`.
- Add `TestRouterV2DoesNotWriteRawTraceFile`
  - Set `t.Setenv("WALSY_ROUTER_RAW", "on")`.
  - Set `t.Setenv("HOME", t.TempDir())`.
  - Call `routeV2("pick", stateEnvelope{}, set, DefaultRouterPolicy(), ask)` with one verified candidate.
  - Assert `ok == true`.
  - Assert `os.Stat(filepath.Join(os.Getenv("HOME"), routerDir, "raw-jev.jsonl"))` satisfies `os.IsNotExist(err) == true`.
  - Assert no regular file exists under `filepath.Join(os.Getenv("HOME"), routerDir)`.

### Verify

```sh
gofmt -w internal/app/router_v2_receipt.go internal/app/router_v2_types.go internal/app/router_v2_wire.go tests/testdata/internal/app/router_v2_receipt_test.go
CGO_ENABLED=0 go test -count=1 ./internal/app -run '^(TestRouterDecisionJEVHashMatchesDecisionFields|TestRouterV2DoesNotWriteRawTraceFile|TestRouterReceiptAppendVerify|TestRouterReceiptPath)$'
CGO_ENABLED=0 go test -count=1 ./internal/app
```

Acceptance: the repository contains no raw trace writer, no raw trace environment switch, and no promise of a raw trace file. `raw_jev_sha256` is documented as the decision JEV hash and its output stays unchanged.

**System One approval.** choice=`go` confidence=`0.9174` approved=`yes`

## R21-3 — MEDIUM — STILL OPEN

### Finding
`ExpiresAt` is signed but never enforced: no code compares it to current time, so a degraded exception signed for 30 minutes stays valid forever. Original refs: `internal/app/decision_bridge.go:1281,1315`.

### Grepika map
- `grepika.search("receiptSignatureWithPin verifyReceiptChain loadReceiptChainLocked ExpiresAt")` -> `internal/app/receipt.go`, `internal/app/decision_bridge.go`.
- `grepika.outline("internal/app/decision_bridge.go")` -> `emitReceiptDetailed` lines 1263-1324, `receiptSignatureWithPin` lines 1330-1348.
- `grep "ExpiresAt" internal/app`:
  - `internal/app/receipt.go:58` defines `ExpiresAt int64`.
  - `internal/app/decision_bridge.go:1300` sets `ExpiresAt = time.Now().Add(30 * time.Minute).Unix()`.
  - `internal/app/decision_bridge.go:1341` includes `ExpiresAt` in the HMAC input.
  - Other `ExpiresAt` matches are unrelated session-cache expiry in `router_v2_runtime.go:800,828`, `router_v2_wire.go:233`, and tests.

### Current state
STILL OPEN. `emitReceiptDetailed` sets `ExpiresAt` for advisory `so-degraded` exceptions and signs it (`decision_bridge.go:1297-1301,1341`), but no receipt reader or acceptance path compares `rec.ExpiresAt` with current time. Grep over `internal/app` found no receipt expiry check. A signed degraded exception remains acceptable forever from the ledger logic's perspective.

### Solution
Enforce expiry in the signature-validity API, not in chain-integrity verification.

1. In `internal/app/decision_bridge.go`, add `receiptSignatureValidAt(rec receipt, pin []byte, now time.Time) bool`:
   - Return false when `rec.Signature == ""` or `!hmac.Equal([]byte(rec.Signature), []byte(receiptSignatureWithPin(rec, pin)))`.
   - When `rec.Reason == "so-degraded"`, return `rec.ExpiresAt > 0 && now.Unix() <= rec.ExpiresAt`.
   - For all other reasons, return true.
2. Change `receiptSignatureValidWithPin(rec, pin)` at `decision_bridge.go:1373` to return `receiptSignatureValidAt(rec, pin, time.Now())`. `appendChainReceipt` calls it on the freshly signed row (R21-2 step 3), and `decisionBridge.receiptSignatureValid` uses it for active checks, so expired degraded exceptions are rejected at creation and by active validity callers. Leave `receiptVerifier.addLine` as HMAC-only chain integrity so archived receipts remain auditable after expiry; `receiptSignatureValidAt` is the function that compares current time and fails closed.

### Test
In `internal/app/loop14_r21_expiry_test.go` add `TestR21_3ExpiredDegradedReceiptRejected`:
- Build a signed receipt with `Reason: "so-degraded"`, `TS: now.UTC().Format(time.RFC3339)`, `ExpiresAt: now.Add(30 * time.Minute).Unix()`, and `Signature: receiptSignatureWithPin(rec, pin)`.
- Assert `receiptSignatureValidAt(rec, pin, now) == true`.
- Assert `receiptSignatureValidAt(rec, pin, time.Unix(rec.ExpiresAt, 0)) == true`.
- Assert `receiptSignatureValidAt(rec, pin, time.Unix(rec.ExpiresAt+1, 0)) == false`.
- Assert a degraded receipt with `ExpiresAt: 0` returns false even with a valid signature.
- Assert a non-degraded receipt with valid signature and `ExpiresAt: 0` returns true.
- Assert `verifyReceiptChain(raw, true, pin) != nil` after expiry so historical audit readability is preserved.

### Verify
```sh
go test ./internal/app ./tests/testdata/internal/app -run 'TestR21_3|TestLoop14R21|TestReceipt'
go test ./...
```

Current tree: no receipt expiry enforcement code found; finding remains open.

---

**System One approval.** choice=`go` confidence=`0.9041` approved=`yes`

## R22-2

### Finding

MCP candidate identity is derived from untrusted client tool text instead of the configured server identity, so two calls to different configured servers can collide or forge the same candidate identity.

### Grepika map

`internal/app/router_v2_policy.go` MCP policy lookup, candidate identity construction; `internal/app/router_v2_wire.go` candidate IDs.

### Current state

At HEAD, candidate identity for an MCP call uses the client-supplied server/tool string or a synthesized label rather than the configured `MCPServers` key and policy identity. A client can rename or alias the server in the request and produce a candidate ID that does not match the server policy that actually authorized it.

### Solution

In `internal/app/router_v2_policy.go`, resolve MCP candidates through `firstMCPServerForTool` / configured `MCPServers` key, and construct the candidate ID from that configured server key plus the normalized tool name and policy hash. Do not use raw client-supplied server names or aliases in the identity.

### Test

`TestMCPCandidateIdentityUsesConfiguredServer` in `internal/app/sub14_r17_r18_r22_test.go`. Configure server key `github`; build a candidate from client payload with alias `gh-alias`; assert candidate ID contains `"github"` and does not contain `"gh-alias"`.

### Verify

`go test ./internal/app -run 'TestMCPCandidateIdentityUsesConfiguredServer' -count=1`

**System One approval.** choice=`go` confidence=`0.8762` approved=`yes`

## R23-1

### Finding
MEDIUM. Request scope is never populated: `buildState` never sets `stateEnvelope.Scope`, so `routerV2Guarded` always normalizes it to `"public"`. Every caller shares one admission bucket and per-scope entries in `router_scope.json` never apply to real caller. Original refs: `internal/app/route.go:273-300`, `internal/app/router_v2_guards.go:11`, `internal/app/router_v2_limits_scope_test.go:124`.

### Grepika map
Symbols: `stateEnvelope`, `buildState`, `buildSOStateDetailed`, `routeInner`, `routeV2Guarded`, `NormalizeRouterScope`, `routerScopeConfigFor`, `sessionIdentity`, `RouterKeyRefFromHeaders`. Call path: request -> `buildSOStateDetailed` -> `buildState` -> JSON marshal -> `routeInner` unmarshal -> `routeV2Guarded` -> scope default. Files: `internal/app/route.go`, `internal/app/decision_bridge.go`, `internal/app/transport_http.go`, `internal/app/router_v2_guards.go`.

### Current state
**Still exists. Confidence 0.98.** `stateEnvelope` declares `Scope string` (`internal/app/route.go:74`), but `buildState` constructs the envelope literal at `internal/app/route.go:275-288` without assigning `Scope`. `routeV2Guarded` reads `e.Scope` and normalizes empty to `"public"` (`internal/app/router_v2_guards.go:10-15`, `internal/app/router_v2_admission.go:77-80`). `RouterKeyRefFromHeaders` parses the strict `X-Walsy-Key-Ref` scope at `internal/app/router_v2_keyref.go:50-60` but has no production caller.

### Solution
In `internal/app/transport_http.go`, at the start of the returned `mcpHTTPHandlerUpstream` handler after `originAllowed`, call `ref, seen, err := RouterKeyRefFromHeaders(r.Header)`. On `err != nil`, call `writeHTTPJSONError(w, http.StatusBadRequest, "invalid key ref")` and return. Set `scope := "public"`; when `seen`, set `scope = ref.Scope`. In `internal/app/decision_bridge.go`, add field `scope string` to `sessionIdentity`, add parameter `scope string` to `sessionIdentityForRequest`, store `scope: scope` on the newly built identity, and keep existing pinned identity unchanged for later requests. Pass `scope` at the `transport_http.go:530` call site and pass `"public"` at `refreshIdentityForSession` line 214. In `decision_bridge.go` `decideWithKey`, pass `ident.scope` as the new fourth argument to `routeWithSession`. In `internal/app/route.go`, add `scope string` parameter to `routeWithSession`, `routeInner` and `reaskLowConfidence`; after unmarshal in `routeInner`, set `if scope != "" { e.Scope = scope }`; `route` passes `""`; `reaskLowConfidence` passes its received `scope`. `routeV2Guarded` now sees trusted scope from `X-Walsy-Key-Ref`.

### Test
Add `TestRouteWithSessionAppliesTrustedScope` in `tests/testdata/internal/app/router_v2_limits_scope_test.go`. Set `HOME` to `t.TempDir()`, set `WALSY_ROUTER_V2=on`, write `stateDirName/router-v2-scopes.json` with `{"version":1,"scopes":{"work":{"desired":{"max_input_bytes":1}}}}` mode `0600`. Build `state := "{\"state\":\"" + strings.Repeat("x", 100) + "\",\"opt_in\":true}"`. Call `r := routeWithSession(state, nil, "", "work")`, assert `r.Router != nil`, `r.Router.Reason == routerReasonInputCap`. Add `TestSessionIdentityPinsKeyRefScope`: create `d := newDecisionBridge()`, call `ident, pinned, fresh := d.sessionIdentityForRequest("sid", "work")`, assert `pinned == true`, `fresh == true`, `ident.scope == "work"`; call `ident2, pinned2, fresh2 := d.sessionIdentityForRequest("sid", "home")`, assert `pinned2 == true`, `fresh2 == false`, `ident2.scope == "work"`.

### Verify
`go test ./internal/app -run '^(TestRouteWithSessionAppliesTrustedScope|TestSessionIdentityPinsKeyRefScope)$' -count=1`

**System One approval.** choice=`go` confidence=`0.8120` approved=`yes`

## R23-2 — MEDIUM

- **Finding:** Pool ignores models registry and falls back to probe model (`gate.go:521-526` old, `combo.go:436-446` old).
- **Grepika map:** `grepika.outline("internal/app/gate.go")`, `grepika.outline("internal/app/combo.go")`, `grepika.outline("internal/app/provider.go")`, `grepika.search("comboModel|loadModels|providerJEVModelFor|soProbeModel")`. Symbols: `soPoolWith` (`gate.go:720-806`), `comboModel` (`combo.go:230-249`), `loadModels` (`state.go:663-677`), `providerJEVModelFor` (`provider.go:169-182`), `soProbeModel` (`keytest.go:22`).
- **Current state:** Still present. `soPoolWith` resolves the combo model manually at `gate.go:750-756`: `model := s.Model; if model == "" { model = providerJEVModelFor(p.Name) }; if model == "" { model = soProbeModel }`. It never calls `comboModel` or `loadModels`, so a provider with no JEV model but a models-registry entry falls back to `soProbeModel` (`clef`) instead of the registry model. `comboModel` already implements the intended resolution order: explicit `s.Model`, then `loadModels()` registry lookup, then `providerJEVModelFor`, then `soProbeModel` (`combo.go:230-249`).
- **Solution:** In `internal/app/gate.go:750-756`, replace the manual model resolution with the existing helper: `model := comboModel(ComboStep{Name: p.Name, Model: s.Model})`. Keep the rest of `soPoolWith` unchanged (`candidate` key loop, dedupe, keyless loopback, pinned back).
- **Test:** Add `TestAboveLowR232PoolUsesModelsRegistry` to `tests/testdata/internal/app/gate_test.go`. Set up a test home/config with provider `p` having no JEV model and a models-registry entry `models: {"p": "registry-model"}`; build `cfg := soConfig{providers: []provider{{Name: "p", Base: "http://127.0.0.1:1", Keys: []string{"k1"}}}}`; call `pool := soPoolWith(cfg)`. Assert `len(pool) == 1`, `pool[0].Model == "registry-model"`, and `pool[0].Model != soProbeModel`.
- **Verify:** `go test ./internal/app -run '^TestAboveLowR232PoolUsesModelsRegistry$' -count=1`. Current-state evidence run: `sed -n '740,756p' internal/app/gate.go | nl -ba -v740` and `sed -n '230,249p' internal/app/combo.go | nl -ba -v230`.

**System One approval.** choice=`go` confidence=`0.9302` approved=`yes`

## R23-3: burn keys on 401/429 in production

### Finding

`RouterKeyRefPool.Burn` has no production caller. A key that returns 401 or 429 stays unburned and returns to rotation. Production pool construction also reads every stored key directly and ignores burned slots, so adding one `Burn` call alone does not remove the bad key from the next pool.

### Grepika map

- Queries: `refs RouterKeyRefPool`, `refs Burn`, `refs Select`, `refs routerKeyRefs`, `refs soAPIKeyFor`, search `keyref`, search `burn`, search `status`, search `401`, search `429`.
- Symbols: `RouterKeyRefPool`, `RouterKeyRefPool.Select`, `RouterKeyRefPool.Burn`, `routerKeyRefs`, `soCandidate`, `soPoolWith`, `soAskCandidateWith`, `askSOQOnceWith`.
- Files and lines:
  - `internal/app/router_v2_keyref.go:62-145` pool fields, `Select`, `Burn`, global pool.
  - `internal/app/gate.go:364-413` `soAPIKeyFor`.
  - `internal/app/gate.go:683-688` `soCandidate`.
  - `internal/app/gate.go:769-794` `soPoolWith` stored-key candidates.
  - `internal/app/gate.go:843-867` candidate loop.
  - `internal/app/gate.go:883-963` SO POST and non-200 return.
  - `tests/testdata/internal/app/router_v2_keyref_test.go:9-24` cooldown test.
  - `tests/testdata/internal/app/router_v2_quota_pii_test.go:78-105` scoped burn test.
  - `docs/SO_ROUTER_MUST_HAVES.md:216` finding statement.

### Current state

`Burn` records a slot in `p.burned` until `now.Add(cooldown)` and `Select` skips burned slots. Tests call `Burn`. Production never calls it. `soPoolWith` at `internal/app/gate.go:769-794` builds candidates from every stored key with no scope, slot, or burn check. `soAskCandidateWith` returns false for every non-200 at line 960 without calling `Burn`.

### Solution

1. Add metadata fields to `soCandidate` at `internal/app/gate.go:683`:

```go
KeyScope string
KeySlot  string
```

These fields are internal to the SO call and never serialize.

2. Add `Usable` to `RouterKeyRefPool` in `internal/app/router_v2_keyref.go`:

```go
func (p *RouterKeyRefPool) Usable(scope, slot string, now time.Time) bool {
	scope, ok := NormalizeRouterScope(scope)
	if !ok || !validRouterKeyPart(slot) {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked(now)
	_, dead := p.burned[routerKeyRefBurnKey(scope, slot)]
	return !dead
}
```

Move the expiry loop from `Select` into `pruneLocked(now)` and call it from `Select` and `Usable`.

3. In `soPoolWith`, collect stored keys with their index. For each stored key:

```go
slot := strconv.Itoa(i)
if !routerKeyRefs.Usable(p.Name, slot, time.Now()) {
	continue
}
```

Set `KeyScope: p.Name` and `KeySlot: slot` on the `soCandidate`. Apply the same `Usable` check to the stored-key loop before appending the candidate. Env-only keys and loopback keyless candidates keep empty `KeyScope` and `KeySlot`.

4. In `soAskCandidateWith`, replace the non-200 block at `internal/app/gate.go:960-963` with:

```go
if resp.StatusCode != http.StatusOK {
	outcome = fmt.Sprintf("http_%d", resp.StatusCode)
	if (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusTooManyRequests) &&
		cand.Key != "" && cand.KeyScope != "" && cand.KeySlot != "" {
		routerKeyRefs.Burn(cand.KeyScope, cand.KeySlot, time.Now())
	}
	return soDecision{}, false
}
```

The current candidate loop continues to later candidates. The next call to `soPoolWith` excludes the burned slot through `Usable`. Other statuses do not burn. Keyless loopback candidates do not burn.

5. Keep `routerKeyRefs` scope normalization in `Burn` and `Usable`. A burn in provider scope A does not affect slot 0 in provider scope B.

### Test

Add these functions to `tests/testdata/internal/app/router_v2_quota_pii_test.go`:

- `TestRouterKeyRefUsableExpiresAfterCooldown`
  - `now := time.Unix(1000, 0)`.
  - `pool.Burn("provider_a", "0", now)`.
  - Assert `pool.Usable("provider_a", "0", now.Add(4*time.Minute)) == false`.
  - Assert `pool.Usable("provider_a", "0", now.Add(5*time.Minute)) == true`.
- `TestRouterKeyRefProductionPoolBurns401`
  - Reset `routerKeyRefs = NewRouterKeyRefPool()`.
  - Seed provider `provider_a` with stored keys `key-one` and `key-two`.
  - SO stub returns HTTP 401 for `x-api-key: key-one`.
  - Call `soAskCandidateWith` with candidate `{Name: "provider_a", Base: stub.URL, Key: "key-one", Model: "m", KeyScope: "provider_a", KeySlot: "0"}`.
  - Assert returned `ok == false`.
  - Assert `routerKeyRefs.Usable("provider_a", "0", time.Now()) == false`.
  - Build `pool := soPoolWith(snapshotSOConfig())`.
  - Assert no candidate in `pool` has `Key == "key-one"`.
  - Assert one candidate in `pool` has `Key == "key-two"`.
- `TestRouterKeyRefProductionPoolBurns429`
  - Same setup with stub HTTP 429.
  - Assert returned `ok == false`.
  - Assert `routerKeyRefs.Usable("provider_a", "0", time.Now()) == false`.
  - Assert no candidate in `pool` has `Key == "key-one"`.
- `TestRouterKeyRefNonAuthFailureDoesNotBurn`
  - Stub returns HTTP 422 for `key-one`.
  - Call `soAskCandidateWith` with scope `provider_a`, slot `0`.
  - Assert returned `ok == false`.
  - Assert `routerKeyRefs.Usable("provider_a", "0", time.Now()) == true`.
- `TestRouterKeyRefProductionBurnScopeIsolation`
  - Burn `provider_a`, slot `0`.
  - Assert `routerKeyRefs.Usable("provider_b", "0", time.Now()) == true`.

Keep `TestRouterKeyRefExpiresAfterCooldown` and `TestRouterKeyRefStrictAndScopedBurn` as pool regression tests.

### Verify

```sh
gofmt -w internal/app/router_v2_keyref.go internal/app/gate.go tests/testdata/internal/app/router_v2_quota_pii_test.go
CGO_ENABLED=0 go test -count=1 ./internal/app -run '^(TestRouterKeyRefUsableExpiresAfterCooldown|TestRouterKeyRefProductionPoolBurns401|TestRouterKeyRefProductionPoolBurns429|TestRouterKeyRefNonAuthFailureDoesNotBurn|TestRouterKeyRefProductionBurnScopeIsolation|TestRouterKeyRefExpiresAfterCooldown|TestRouterKeyRefStrictAndScopedBurn)$'
CGO_ENABLED=0 go test -count=1 ./internal/app
```

Acceptance: HTTP 401 and HTTP 429 burn the selected provider scope and slot in production. The next `soPoolWith` excludes that key. HTTP 422 and other statuses leave the key usable. Other provider scopes stay usable. Cooldown expiry restores the slot at five minutes.

## Final verification gate

After implementing all seven units:

```sh
gofmt -l ./cmd ./internal ./scripts
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go test -count=1 ./...
./loop_verify.sh
```

Final acceptance checklist:

- Confirmation output names selected candidate while preserving `needs_confirmation`.
- Manifest mode uses only validated manifest candidates.
- Invalid manifests fail in select, replay, and check through one bounded loader.
- Raw trace writer and promise are removed. `raw_jev_sha256` is documented as the decision JEV hash.
- Route-test uses production state scrubbing, refuses live SO in enforcing mode, and labels mode, policy source, and decision source.
- Dashboard has no release-granting route.
- Production SO key pool burns 401 and 429 slots, excludes burned slots in `soPoolWith`, and restores them after five minutes.

**System One approval.** choice=`go` confidence=`0.8798` approved=`yes`

## R25-1

**Finding.** `saveCustomProvider` rebuilt a provider line with only `Cost` preserved, wiping `Meta` (region, retention, tenant, zdr, context, signals).

**Grepika map.**
- Query `saveCustomProvider|providerMeta|Meta:` (grep): `internal/app/provider.go:27` (`Meta providerMeta`), `internal/app/dashboard.go:168` (`saveCustomProvider` comment), `tests/testdata/internal/app/sub14_r25_1_meta_test.go:24` (meta edit test), `internal/app/dashboard.go:207-223` (rebuild and copy fields).
- Source symbols: `providerMeta` (`provider.go:30`), `saveCustomProvider` (`dashboard.go:168`), `next.Meta = p.Meta` (`dashboard.go:221`).

**Current state.** Fixed. `saveCustomProvider` copies both `next.Cost = p.Cost` and `next.Meta = p.Meta` from the matching existing line (`dashboard.go:216-222`) before writing. `TestSaveCustomProviderKeepsMeta` (`sub14_r25_1_meta_test.go:11-42`) edits base and verifies region, zdr, context, signals survive. Test passes.

**Solution.** No production change. Keep `Meta` copy alongside `Cost`. Regression guard: `TestSaveCustomProviderKeepsMeta`.

**Test.** Existing: `TestSaveCustomProviderKeepsMeta`. Needed: none.

**Verify.**
```text
go test ./internal/app -run '^TestSaveCustomProviderKeepsMeta$' -count=1 -v
```

**System One approval.** choice=`go` confidence=`0.9521` approved=`yes`

## R25-2

**Finding.** A single unparsable provider registry line wedged remove and save rewrites, preventing repair.

**Grepika map.**
- Query `parseRegistryLinesForEdit removeRegistryEntryLocked saveCustomProvider` (fts): `internal/app/dashboard.go:168` (`saveCustomProvider`).
- Query `parseRegistryLinesForEdit|removeRegistryEntryLocked|saveCustomProvider` (grep): `internal/app/provider.go:370` (`parseRegistryLinesForEdit`), `internal/app/provider.go:492` (remove path), `internal/app/dashboard.go:203` (save path), `tests/testdata/internal/app/fix14_test.go:112` (`TestRemoveRegistryEntryDropsUnparsableLine`).
- Source symbols: `parseRegistryLinesForEdit` (`provider.go:370`), `removeRegistryEntryLocked` (`provider.go:480`), `saveCustomProvider` (`dashboard.go:171`).

**Current state.** Fixed. `parseRegistryLinesForEdit` (`internal/app/provider.go:370-391`) parses each non-empty line with `parseRegistryLines([]byte(line))`, skips a line when parsing errors and sets `dropped = true`, and returns valid `[]provider` entries with fields `Name string`, `Base string`, `KeyEnv string`, `Cost int`, and `Meta providerMeta`. `removeRegistryEntryLocked` (`provider.go:480`) calls it at line 492; `saveCustomProvider` (`dashboard.go:171`) calls it at line 203. `saveCustomProvider` builds `next := provider{Name: name, Base: base, KeyEnv: keyEnv}`, copies `next.Cost = p.Cost` and `next.Meta = p.Meta` from a matching existing line, replaces duplicate matching names with one `next`, appends `next` when absent, and writes only the returned valid lines. `TestRemoveRegistryEntryDropsUnparsableLine` (`tests/testdata/internal/app/fix14_test.go:112-135`) passes; `TestPrvRemoveRegistryEntryUnsticks` (`tests/testdata/internal/app/e2e_provider_registry_test.go:520-536`) passes.

**Solution.** Production change: none; keep `parseRegistryLinesForEdit` (`internal/app/provider.go:370`), `removeRegistryEntryLocked` (`provider.go:480`), and `saveCustomProvider` (`internal/app/dashboard.go:171`) on the existing repair path. Test change in `tests/testdata/internal/app/fix14_test.go` (symlink `internal/app/fix14_test.go`): add `TestSaveCustomProviderDropsUnparsableLine`; set `t.Setenv("HOME", t.TempDir())`, create `dir := filepath.Join(os.Getenv("HOME"), ".walsy-system1")` with `os.MkdirAll(dir, 0700)`, seed `path := writeProviders(t, dir, "Good, http://127.0.0.1:1, K\nnot a provider line\n", 0600)`, call `saveCustomProvider("New", "http://127.0.0.1:2", "NEW_KEY")` and assert nil error with literal message `"save on poisoned registry: %v"`, read `path` and assert `string(data) == "Good,http://127.0.0.1:1,K\nNew,http://127.0.0.1:2,NEW_KEY\n"` with literal message `"registry not repaired: %q"`, call `loadRegistryFrom(path)` and assert nil error with literal message `"registry still wedged: %v"`, assert `len(list) == 2`, `list[0].Name == "Good"`, `list[1].Name == "New"`, `list[1].Base == "http://127.0.0.1:2"`, and `list[1].KeyEnv == "NEW_KEY"` with literal message `"registry = %+v, want Good then New"`.

**Test.** Existing: `TestRemoveRegistryEntryDropsUnparsableLine` seeds `"Good, http://127.0.0.1:1, K\nnot a provider line\n"`, asserts `loadRegistryFrom(path)` returns an error with literal message `"poisoned registry unexpectedly parses"`, `removeRegistryEntry("Good") == nil`, file does not contain `"not a provider line"` or `"Good"` with literal message `"registry not repaired: %q"`, and `loadRegistryFrom(path) == nil` with literal message `"registry still wedged: %v"`. Existing: `TestPrvRemoveRegistryEntryUnsticks` seeds `Keep` and `Drop`, asserts `removeRegistryEntry("Drop") == nil`, file contains `"Keep"` and does not contain `"Drop"` with literal message `"remove left wrong lines: %q"`. Needed: `TestSaveCustomProviderDropsUnparsableLine` asserts exact file contents `"Good,http://127.0.0.1:1,K\nNew,http://127.0.0.1:2,NEW_KEY\n"` and loaded fields `Name == "Good"`, `Name == "New"`, `Base == "http://127.0.0.1:2"`, `KeyEnv == "NEW_KEY"`.

**Verify.**
```text
go test ./internal/app -run '^(TestRemoveRegistryEntryDropsUnparsableLine|TestPrvRemoveRegistryEntryUnsticks|TestSaveCustomProviderDropsUnparsableLine)$' -count=1 -v
```

**System One approval.** choice=`go` confidence=`0.8634` approved=`yes`

## R26-1

### Finding
Original round-26 finding on local router meter. Current tree still has process-local lifetime meter counters with no window and no decay, so old denials permanently depress later scores.

### Grepika map
Symbols: `RouterLocalMeter`, `routerMeterEntry`, `Observe`, `Snapshot`, `EnvelopeScore`, `RouterMeterSnapshot`. Call path: `routeV2Guarded` -> `routerLocalMeter.Observe`; `EnvelopeScore` -> `Snapshot`. File: `internal/app/router_v2_meter.go`.

### Current state
**Still exists. Confidence 0.97.** `routerMeterEntry` has only `requests`, `tokens`, `denials`, `selected` counters (`internal/app/router_v2_meter.go:15-20`). `Observe` increments counters forever with no timestamp, reset and window (`internal/app/router_v2_meter.go:34-54`). `EnvelopeScore` reads lifetime `Snapshot` tokens and denial ratio (`internal/app/router_v2_meter.go:80-95`). No decay and no eviction exist.

### Solution
In `internal/app/router_v2_meter.go`, add `const routerMeterWindow = time.Minute`. Add `windowStart time.Time` to `routerMeterEntry`. Add `clock func() time.Time` to `RouterLocalMeter`; set `clock: time.Now` in `NewRouterLocalMeter`; add method `now() time.Time` returning `m.clock()` when nonnil and `time.Now()` otherwise. In `Observe`, read `now := m.now()`, reset `e` to zero counters when `e.windowStart.IsZero()` and when `!now.Before(e.windowStart.Add(routerMeterWindow))`, set `e.windowStart = now` on reset, then increment counters as today. In `Snapshot`, when entry exists and `!now.Before(e.windowStart.Add(routerMeterWindow))`, delete `m.entries[scope]` and return `RouterMeterSnapshot{}`. Keep `EnvelopeScore` formula unchanged; it now reads windowed counts.

### Test
Add `TestRouterLocalMeterWindowRollsOffBurst` in `tests/testdata/internal/app/router_v2_limits_scope_test.go`. Set `now := time.Unix(1000, 0)` and construct `m := &RouterLocalMeter{entries: make(map[string]routerMeterEntry), clock: func() time.Time { return now }}`. Call `m.Observe("work", 100, true, false)`, assert `snap := m.Snapshot("work")`, `snap.Requests == 1`, `snap.Tokens == 100`, `snap.Denials == 1`. Compute `idle := EnvelopeScore("short", "work", nil, RouterQuota{TPM:100})` and `before := EnvelopeScore("short", "work", m, RouterQuota{TPM:100})`; assert `before < idle`. Advance `now = now.Add(routerMeterWindow)`, compute `after := EnvelopeScore("short", "work", m, RouterQuota{TPM:100})`; assert `after == idle`, `m.Snapshot("work") == RouterMeterSnapshot{}`, `len(m.entries) == 0`.

### Verify
`go test ./internal/app -run '^TestRouterLocalMeterWindowRollsOffBurst$' -count=1`

**System One approval.** choice=`go` confidence=`0.8803` approved=`yes`

## R27-2

### Finding
MEDIUM. Quota is recorded before `routeV2` decides to handle the request, so rollout-skipped, empty-candidate and shadow requests burn RPM and TPM. A quota denial returns an abstain (`passResult(..., true)`) that blocks the V1 fallback even in shadow. Original refs: `internal/app/router_v2_guards.go:39-58`, `internal/app/router_v2_wire.go:117-126,188-192`, `internal/app/route.go:594-598`.

### Grepika map
Symbols: `routeV2Guarded`, `RouterAdmission.Admit`, `routeV2`, `SelectRollout`, `routeInner`, `passResult`. Call path: `routeInner` -> `routeV2Guarded` -> `Admit` -> `routeV2` -> `routeV2Select`. Files: `internal/app/router_v2_guards.go`, `internal/app/router_v2_admission.go`, `internal/app/router_v2_wire.go`, `internal/app/route.go`.

### Current state
**Still exists. Confidence 0.99.** `routeV2Guarded` calls `routerAdmission.Admit` before calling `routeV2` (`internal/app/router_v2_guards.go:43-59`). `Admit` appends quota events before returning the lease (`internal/app/router_v2_admission.go:176-180`). `routeV2` returns `handled=false` for empty candidates, rollout skip and shadow mode (`internal/app/router_v2_wire.go:151-159,224-227`), after quota events already recorded. On quota denial, `routeV2Guarded` returns a handled abstain (`internal/app/router_v2_guards.go:43-47`), and `routeInner` skips V1 fallback (`internal/app/route.go:626-629`).

### Solution
In `internal/app/router_v2_guards.go`, add `func routeV2RolloutKey(state string, e stateEnvelope) string` returning `e.SessionID` when nonempty and `state` otherwise. At the top of `routeV2Guarded`, before scope config lookup and before `routerAdmission.Admit`, return `routeResult{}, false` when `len(set.Items) == 0` and return `routeResult{}, false` when `!SelectRollout(policy.Rollout, routeV2RolloutKey(state, e))`. After input caps and before `routerAdmission.Admit`, when `policy.Rollout.Mode == "shadow"`, call `return routeV2(state, e, set, policy, ask)` directly so shadow records its decision without admission quota. In `internal/app/router_v2_wire.go`, replace the inline rollout-key selection in `routeV2` with `routeV2RolloutKey(state, e)`. Live-mode admission denial keeps the existing handled abstain response.

### Test
Add `TestRouterV2SkippedAndShadowDoNotConsumeQuota` in `tests/testdata/internal/app/router_v2_limits_scope_test.go`. Reset `routerAdmission = NewRouterAdmission()` and restore it with `t.Cleanup`. Build a candidate set with one available verified candidate and `env := stateEnvelope{Scope:"public", State:"x"}`. Call `routeV2Guarded` with empty candidate set and assert `ok == false`, `len(routerAdmission.meter.poolEvents) == 0`, `len(routerAdmission.meter.scopeEvents["public"]) == 0`. Call with `policy := DefaultRouterPolicy(); policy.Rollout.Mode = "off"` and assert `ok == false`, `len(routerAdmission.meter.poolEvents) == 0`. Call with `policy = DefaultRouterPolicy(); policy.Rollout.Mode = "shadow"` and a stub `ask` returning `soDecision{Choice:"c"}`, assert `ok == false`, `len(routerAdmission.meter.poolEvents) == 0`, `len(routerAdmission.meter.scopeEvents["public"]) == 0`.

### Verify
`go test ./internal/app -run '^TestRouterV2SkippedAndShadowDoNotConsumeQuota$' -count=1`

**System One approval.** choice=`go` confidence=`0.8850` approved=`yes`

## R27-3

### Finding
MEDIUM. `pruneRouterAdmitEvents` prunes the shared event list with the requesting scope's `WindowSeconds`, so a short-window scope erases longer-window scopes' public history, a long-window scope keeps stale events that deny everyone, and pruning runs even for requests that are then rejected. Original ref: `internal/app/router_v2_admission.go:129-132`.

### Grepika map
Symbols: `RouterAdmission.Admit`, `pruneRouterAdmitEvents`, `sumRouterAdmitTokens`, `scopeEvents`, `poolEvents`. Call path: `routeV2Guarded` -> `Admit` -> `pruneRouterAdmitEvents`. File: `internal/app/router_v2_admission.go`.

### Current state
**Still exists. Confidence 0.98.** `Admit` derives one `cutoff` from caller `q.WindowSeconds`, then prunes caller `scopeEvents` and shared `poolEvents` with that cutoff (`internal/app/router_v2_admission.go:126-132`). The fair-share branch prunes every other scope with the same caller cutoff (`internal/app/router_v2_admission.go:153-161`). Pruning runs before RPM and TPM checks and before rejection (`internal/app/router_v2_admission.go:134-145`).

### Solution
In `internal/app/router_v2_admission.go`, add `maxWindow time.Duration` to `routerAdmissionMeter`. In `Admit`, after defaulting `q.WindowSeconds`, set `window := time.Duration(q.WindowSeconds) * time.Second`; when `window > m.maxWindow`, set `m.maxWindow = window`. Compute `cutoff := now.Add(-window)` and `retention := now.Add(-m.maxWindow)`. Prune only `m.scopeEvents[scope]` and `m.poolEvents` with `retention`; never prune other scopes. Replace `pruneRouterAdmitEvents` count use in RPM, TPM and fair-share checks with a new pure `routerAdmitWindow(events []routerAdmitEvent, cutoff time.Time) (int, int)` that counts events with `!ev.at.Before(cutoff)` and sums their tokens without mutation. Keep `pruneRouterAdmitEvents` as the retention-only helper. Append the accepted event unchanged.

### Test
Add `TestRouterAdmissionShortWindowKeepsSharedLongEvents` in `tests/testdata/internal/app/router_v2_limits_scope_test.go`. Create `a := NewRouterAdmission()` and `now := time.Unix(1000, 0)`. Call `a.Admit("short", "", 0, RouterQuota{PublicRPM:1, WindowSeconds:1}, now)` and assert `lease != nil`, `reason == ""`; call `lease.Release()`. Call `a.Admit("long", "", 0, RouterQuota{PublicRPM:1, WindowSeconds:60}, now.Add(2*time.Second))` and assert `lease == nil`, `reason == "public_rpm"`, `len(a.meter.poolEvents) == 1`, `len(a.meter.scopeEvents["long"]) == 0`. Add `TestRouterAdmissionLongWindowDoesNotBlockShortWindow`: create fresh `a`, admit `long` with `RouterQuota{PublicRPM:1, WindowSeconds:60}` at `now`, release; admit `short` with `RouterQuota{PublicRPM:1, WindowSeconds:1}` at `now.Add(2*time.Second)`, assert `lease != nil`, `reason == ""`, `len(a.meter.poolEvents) == 2`.

### Verify
`go test ./internal/app -run '^(TestRouterAdmissionShortWindowKeepsSharedLongEvents|TestRouterAdmissionLongWindowDoesNotBlockShortWindow)$' -count=1`

**System One approval.** choice=`go` confidence=`0.8381` approved=`yes`

## R27-4

### Finding
MEDIUM. Scope keys are validated after normalization but stored raw, so `"Work"` or `" work "` saves and then never matches lowercased lookup, leaving that scope on unlimited default. Original refs: `internal/app/router_v2_scope_config.go:59-66,77-80`, `internal/app/router_v2_admission.go:78`.

### Grepika map
Symbols: `NormalizeRouterScope`, `validateRouterScopeConfigFile`, `SaveRouterScopeConfig`, `RouterScopeConfigFile.ForScope`, `RouterAdmission.Admit`. Call path: `SaveRouterScopeConfig` -> validation -> raw map write; `ForScope` -> normalize query -> map lookup. Files: `internal/app/router_v2_scope_config.go`, `internal/app/router_v2_admission.go`.

### Current state
**Still exists. Confidence 0.99.** Validation only checks that `NormalizeRouterScope(scope)` succeeds and raw key is nonempty (`internal/app/router_v2_scope_config.go:77-80`). Save stores original map key unchanged (`internal/app/router_v2_scope_config.go:174-175`). Lookup normalizes requested scope then indexes raw map (`internal/app/router_v2_scope_config.go:59-67`). Thus key `"Work"` or `" work "` validates, persists raw, and lookup with normalized `"work"` misses, returning zero-value permissive default.

### Solution
Canonicalize scope keys during validation and before saving: normalize every key, reject duplicates after normalization, store normalized key only. Keep lookup normalized. Same rule applies to any config API returning raw map keys.

### Test
Add round-trip test saving `"Work"` and `" work "` then loading and asserting normalized `"work"` has configured quota and is not default. Assert duplicate keys that normalize to same value are rejected or merged explicitly.

### Verify
Static path check confirms raw key persistence and normalized lookup mismatch. Full test suite not run.

**System One approval.** choice=`go` confidence=`0.8393` approved=`yes`

## R27-5

### Finding
MEDIUM. `json.Unmarshal` runs without strict field checking, so a typo such as `"rpm_limit"` and a scope block under the wrong key load clean and enforce nothing. Original ref: `internal/app/router_v2_scope_config.go:132-135`.

### Grepika map
Symbols: `loadRouterScopeConfigLocked`, `RouterScopeConfigFile`, `RouterScopeConfig`, `validateRouterScopeConfigFile`, `json.Unmarshal`. Call path: `LoadRouterScopeConfig` -> `loadRouterScopeConfigLocked` -> `json.Unmarshal` -> validation. File: `internal/app/router_v2_scope_config.go`.

### Current state
**Still exists. Confidence 0.99.** Loader calls plain `json.Unmarshal(b, &f)` at `internal/app/router_v2_scope_config.go:133`. Unknown fields are ignored by `encoding/json`, then validation sees zero-valued fields and accepts them.

### Solution
In `internal/app/router_v2_scope_config.go`, replace `json.Unmarshal(b, &f)` in `loadRouterScopeConfigLocked` with `dec := json.NewDecoder(bytes.NewReader(b)); dec.DisallowUnknownFields(); err := dec.Decode(&f)`. On decode error return `RouterScopeConfigFile{}, fmt.Errorf("scope config: %w", err)`. After the first decode, call `if err := dec.Decode(&struct{}{}); err != io.EOF { return RouterScopeConfigFile{}, errors.New("scope config: trailing data") }`. Add imports `bytes` and `io`. Unknown top-level fields, unknown nested quota fields and wrong scope-block keys now fail load and route through existing `routerReasonScopeConfig` fail-closed path.

### Test
Add `TestRouterScopeConfigRejectsUnknownFields` in `tests/testdata/internal/app/router_v2_limits_scope_test.go`. Table cases write these exact files: `{"version":1,"scope":{}}` expects `err.Error() == "scope config: json: unknown field \"scope\""`; `{"version":1,"scopes":{"work":{"desired":{"quota":{"rpm_limit":5}}}}}` expects `err.Error() == "scope config: json: unknown field \"rpm_limit\""`; `{"version":1} {}` expects `err.Error() == "scope config: trailing data"`. Assert each `err != nil`. For the nested quota file, also call `routeV2Guarded("x", stateEnvelope{Scope:"work", State:"x"}, CandidateSet{Items: []Candidate{{ID:"c", Kind:CandidateModel, Available:true, Verified:true, Risk:"low"}}}, DefaultRouterPolicy(), nil)` and assert `ok == true`, `r.Router != nil`, `r.Router.Reason == routerReasonScopeConfig`.

### Verify
`go test ./internal/app -run '^TestRouterScopeConfigRejectsUnknownFields$' -count=1`

**System One approval.** choice=`go` confidence=`0.9236` approved=`yes`

## R28-1 — MEDIUM — STILL OPEN

### Finding
Shutdown can hang. `cmd.Stderr` is a `prefixWriter`, not an `*os.File`, so `os/exec` copies through a pipe and `Cmd.Wait` waits for EOF. `cmd.WaitDelay` is never set, so after `cancel()` kills the direct child, a descendant holding stderr (a wrapper such as `npx` or a shell) or a full stderr pipe blocks `Wait` with no bound. SIGTERM and SIGINT do not end the proxy, a second Ctrl-C is swallowed while both `signal.NotifyContext` registrations stay active, and only SIGKILL stops it. `Main`'s deferred cleanup never runs. Original refs: `internal/app/main.go:130-178,133,175`.

### Grepika map
- `grepika.search("WaitDelay signal NotifyContext runStdio")` -> docs surface; source mapped via direct grep/read of `internal/app/main.go`.
- `internal/app/main.go`:
  - `Main` dashboard signal registration lines 81-92 (`signal.NotifyContext(ctx, SIGTERM, SIGINT)` at `:88` for stdio dashboard).
  - `runStdio` lines 118-179.
  - context/cancel lines 123-124.
  - `signal.NotifyContext(context.Background(), SIGTERM, SIGINT)` lines 127-128.
  - `exec.CommandContext(ctx, ...)` line 130.
  - `cmd.Stderr = &prefixWriter{...}` line 133.
  - selected wait logic lines 155-171.
  - `cancel()` line 173 and `cmd.Wait()` line 175.
- Grep for `WaitDelay` in `main.go` found zero matches.

### Current state
STILL OPEN.

- `cmd.WaitDelay` remains unset. `cmd.Stderr` is a custom `prefixWriter` (`main.go:133`), forcing exec's pipe-copy path, so descendants inheriting stderr or a blocked pipe can make `cmd.Wait()` (`:175`) hang indefinitely.
- `runStdio` cancels the command context (`:173`) before `Wait()`, but provides no bounded escalation/kill for descendants.
- `signal.NotifyContext` at `:127` intercepts SIGTERM/SIGINT. `stopSignals` is deferred (`:128`) and only executes after `Wait()` returns. Go's `NotifyContext` cancels its context on first signal but does not restore the default signal disposition; second SIGINT/SIGTERM is swallowed while Wait hangs.
- When dashboard rides along with stdio, `Main` installs a second `signal.NotifyContext` at `:88`, compounding signal capture; both registrations remain active until return.
- Existing stdio tests (`transport_stdio_test.go`, `e2e_dashboard_gap_test.go`, `wiring_test.go`) do not cover descendant holding stderr, WaitDelay, or second signal.

### Solution
1. In `internal/app/main.go` add `var upstreamWaitDelay = 2 * time.Second` beside `upstreamDrainGrace` and set `cmd.WaitDelay = upstreamWaitDelay` immediately after `cmd := exec.CommandContext(ctx, args[0], args[1:]...)` at line 130. This bounds `cmd.Wait` after context cancellation or direct-child exit even when a descendant keeps the stderr pipe open or the `prefixWriter` pipe blocks.
2. Replace `signal.NotifyContext` in `runStdio` at lines 127-128 with an explicit channel:
   ```go
   sigCh := make(chan os.Signal, 2)
   signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
   defer signal.Stop(sigCh)
   ```
   Select on `<-sigCh` instead of `<-sigCtx.Done()` in both the primary select and the drain select. On the first signal, call `signal.Stop(sigCh)` and `signal.Reset(syscall.SIGTERM, syscall.SIGINT)` before `cancel()` so a second SIGINT/SIGTERM restores default termination instead of being swallowed.
3. In `Main` remove the second `signal.NotifyContext` at lines 81-92. Set `dashboardCtx := ctx` for both transports. `runStdio` owns the single signal registration; after first signal it cancels the upstream, `WaitDelay` bounds `cmd.Wait`, `runStdio` returns, and `Main`'s deferred `cancel()`/cleanup runs. A second signal hard-terminates the process by restored default disposition.

### Test
Add in `tests/testdata/internal/app/loop14_r28_signal_test.go`:
- `TestR28_1RunStdioWaitDelayBoundsDescendantStderr`: set `HOME` to a temp dir, save/set/restore `upstreamWaitDelay = 100 * time.Millisecond`, replace stdin/stdout with pipes, call `runStdio([]string{"sh", "-c", "(sleep 30) & exit 0"})` in a goroutine, close stdin, and assert `runStdio` returns within 1 s. Without `WaitDelay`, the background descendant holds stderr open for 30 s and the test fails.
- `TestR28_1SecondSignalTerminates`: re-exec the test binary as a helper (`WALSY_R28_HELPER=1`, `-test.run=TestR28_1HelperProcess`) where the helper sets `upstreamWaitDelay = 30 * time.Second`, redirects stdin/stdout pipes, and calls `runStdio([]string{"sh", "-c", "sleep 30"})`. From the parent send `SIGINT`, wait 100 ms, send a second `SIGINT`, and assert the helper exits within 1 s with a signal exit status. Without `signal.Stop`/`Reset`, both signals are swallowed and the helper remains blocked in `Wait`.

### Verify
```sh
go test ./internal/app ./tests/testdata/internal/app -run 'TestR28_1|TestRunStdio|TestGapMainRunStdio'
go test ./...
```

Current tree: source confirms `WaitDelay` absent and signal contexts unchanged; no targeted R28-1 test found.

**System One approval.** choice=`go` confidence=`0.8211` approved=`yes`

## R3-H3 — MED

- **Finding:** N POST retries inside one `askSOQOnce` count as one attempt and one breaker record; early typed rejection can mask pinned 401/500 as healthy.
- **Grepika map:** `grepika.outline("internal/app/gate.go")`, `grepika.search("soAttemptRecord|routerRecord|shapeOK|soRecordEndpoint|soAskCandidateWith")`. Symbols: `askSOQ` (`gate.go:509-557`), `askSOQOnceWith` (`gate.go:816-881`), `soAskCandidateWith` (`gate.go:883-1022`), `routerRecord` (`router_policy.go:285-322`).
- **Current state:** Still present. `askSOQ` calls `soAttemptRecord()` once before the logical call (`gate.go:544-545`), then `askSOQOnceWith` can POST up to N candidates (`846-875`). Only one `routerRecord("systemone", shapeOK && !d.TimedOut, elapsed)` runs after the whole pool (`549-552`). Candidate loop records only `soRecordEndpoint` (`gate.go:923-927`), not router attempts/health per POST. Early typed rejection sets `reason` (`861-863`) and is preserved even if a later candidate returns 401/500 (`868-872`); `shapeOK` includes `invalid-response` and `invalid_probabilities` (`553`), so the single final health record can be healthy despite the pinned endpoint failing.
- **Solution:** Move attempt and router health recording into the actual candidate POST path, once per candidate. In `internal/app/gate.go`:
  1. Change `soAskCandidateWith` signature to named results `(d soDecision, ok bool)` (`gate.go:883`). Its existing `defer` at `923-927` then sees the returned `d` and `ok` (Go assigns named results before deferred calls run).
  2. Remove `n := soAttemptRecord()` and the trailing `routerRecord("systemone", shapeOK && !d.TimedOut, elapsed)` from `askSOQ` (`gate.go:544-552`), and remove the now-unused `shapeOK` calculation (`gate.go:553`). Keep the `so-guard`/`so-budget` early returns and `soRecordEndpoint` logging.
  3. In the candidate `defer` at `gate.go:923-927`, add `n := soAttemptRecord(); routerAudit("gate", "reason", "so-attempt", "count", fmt.Sprintf("%d", n))` and `healthOK := (ok || d.Reason == "so-degraded" || d.Reason == "invalid-response" || d.Reason == "invalid_probabilities") && !d.TimedOut; key := c.Name; if c.Name != "systemone" { key = providerBreakerKey(c.Name, c.Model) }; routerRecord(key, healthOK, latency)`.
  4. Because each candidate call now records its own outcome, an early `invalid-response` on candidate 1 records one healthy POST and a later pinned 401/500 on candidate 2 records one failing POST under `"systemone"`; the later failure cannot be masked by the earlier reason. `soAttemptN` equals the actual POST count.
- **Test:** Add `TestAboveLowR3H3PerPostAttemptsAndPinnedFailureNotMasked` to `tests/testdata/internal/app/gate_test.go`. Reset router state and `soAttemptN = 0`. Configure candidate 1 (combo) returning HTTP 200 with choice `"maybe"` outside criteria `{"yes","no"}` (typed `invalid-response`) and candidate 2 (pinned key `"pinned-key"`) returning HTTP 401. Call `askSOQOnceWith(cfg, state, q)`. Assert `soAttemptN == 2`, combo hits `== 1`, pinned hits `== 1`, `routerState.breakers["systemone"].failures == 1`, and `routerState.breakers[providerBreakerKey("combo-provider", "combo-model")].failures == 0`.
- **Verify:** `go test ./internal/app -run '^TestAboveLowR3H3PerPostAttemptsAndPinnedFailureNotMasked$' -count=1`. Current-state evidence run: `sed -n '544,556p' internal/app/gate.go | nl -ba -v544` and `sed -n '846,875p' internal/app/gate.go | nl -ba -v846`.

---

**System One approval.** choice=`go` confidence=`0.8375` approved=`yes`

## R3-H4 — MED

- **Finding:** Token cap and 5s deadline apply per logical call, not per POST, and reask/V2 do not share them: about 4N posts, 20s worst case.
- **Grepika map:** `grepika.outline("internal/app/gate.go")`, `grepika.outline("internal/app/route.go")`, `grepika.outline("internal/app/decision_bridge.go")`, `grepika.outline("internal/app/router_v2_runtime.go")`, `grepika.search("soTimeout|soTokenCap|soTokenRecord|reaskLowConfidence|routeWithSession|askSO")`. Symbols: `askSOQ` (`gate.go:509-557`), `askSOQOnceWith` (`gate.go:816-881`), `soAskCandidateWith` (`gate.go:883-1022`), `routeWithSession` / `routeInner` (`route.go:550-648`), `reaskLowConfidence` (`decision_bridge.go:603-636`), `routeWithSession` calls (`decision_bridge.go:630,725,756,777`), `TwoStageSelect` (`router_v2_runtime.go:420-470`), `SelectWithFallback` (`router_v2_runtime.go:592-626`).
- **Current state:** Still present. `askSOQ` checks `soTokenCap()` only once at entry (`gate.go:526-532`); each candidate response records tokens in `soAskCandidateWith` defer (`923-927`) but the candidate loop does not re-check the cap before the next candidate. `askSOQOnceWith` creates a fresh `context.WithTimeout` per logical call (`834-836`) and slices it per candidate (`848`). `reaskLowConfidence` calls `routeWithSession` again (`decision_bridge.go:630`), the ambiguous preflight/probe calls `askSO` again (`725,777`), and V2 `routeV2Select` invokes `routerSOScore` (`router_v2_wire.go:290`) which can call `ask` twice through `TwoStageSelect` (`router_v2_runtime.go:420-470`). Each logical call re-enters `askSOQ` with a fresh deadline and token check and can walk the whole N-candidate pool, giving up to 4×N posts and up to 4× timeout.
- **Solution:** Add one request-scoped `soBudget` and thread it through the existing call paths without changing V2 signatures.
  1. In `internal/app/gate.go`, add `type soBudget struct { deadline time.Time }` and `func newSOBudget() soBudget { d := soTimeout; if soMode() == soModeEnforcing { d = soEnforcingTimeout }; return soBudget{deadline: time.Now().Add(d)} }`.
  2. Add `func askSOQWithBudget(state string, q soQuestion, budget soBudget) soDecision` containing the current body of `askSOQ`; make `askSOQ` call `askSOQWithBudget(state, q, newSOBudget())`. Change `askSOQOnceWith` to accept `budget soBudget` (or add `askSOQOnceWithBudget` and keep the wrapper) and use `context.WithDeadline(context.Background(), budget.deadline)` instead of `context.WithTimeout(..., soTimeout)`. Before each candidate POST in the loop, check `if cap := soTokenCap(); cap > 0 && soTokensUsed() >= cap { return soDecision{Reason: "so-budget"} }` and `if time.Until(budget.deadline) <= 0 { return soDecision{Reason: "so-budget"} }`. Keep the per-candidate slice derived from `time.Until(budget.deadline)` and keep the existing `TimedOut` handling when the HTTP call itself hits that deadline.
  3. Add `askSOWithBudget(state string, budget soBudget) soDecision` with the same pattern, making `askSO` call it with `newSOBudget()`.
  4. In `internal/app/route.go`, add `routeWithSessionBudget(state, p, sessionKey, budget)` and `routeInnerBudget(state, p, sessionKey, budget)`. Keep `routeWithSession` and `routeInner` as wrappers that create `newSOBudget()`. Inside `routeInnerBudget`, call `routeV2Guarded(..., func(s string, q soQuestion) soDecision { return askSOQWithBudget(s, q, budget) })` at line 627, `askSOQWithBudget(state, q, budget)` at line 640, and `askSOWithBudget(state, budget)` at line 642.
  5. In `internal/app/decision_bridge.go`, create `budget := newSOBudget()` once at the start of the decision frame path before the preflight `layer0SkipReason` block, pass it to the ambiguous `askSOWithBudget(state, budget)` at lines 725 and 777, call `routeWithSessionBudget(state, d.pin, d.routerSessionKey(), budget)` at line 756, and add a `budget soBudget` parameter to `reaskLowConfidence` so line 630 uses `routeWithSessionBudget(..., budget)`. This makes V2, the main V1 route, reask, and both probes share one deadline and one token-cap check.
- **Test:** Add `TestAboveLowR3H4SharedSOBudgetAcrossLogicalCalls` to `tests/testdata/internal/app/gate_test.go`. Reset `soAttemptN = 0`, save/restore `soTimeout` and `soEnforcingTimeout`, set `soTimeout = 15 * time.Millisecond`, `soEnforcingTimeout = 15 * time.Millisecond`. Start an `httptest.NewServer` whose handler sleeps `80 * time.Millisecond` then returns a valid SO answer; count requests atomically. Build `cfg := soConfig{endpoint: srv.URL, model: "m", keys: []string{"k1", "k2"}}`, `budget := newSOBudget()`, and call `first := askSOQWithBudget(cfg, state, q, budget)` followed by `second := askSOQWithBudget(cfg, state, q, budget)`. Assert `posts == 1`, `first.TimedOut == true`, `second.Reason == "so-budget"`, and `soAttemptN == 1`. Add a second case pre-setting `soTokenN` to the configured token cap and two fast candidates; assert only one candidate POST is made and the returned decision has `Reason == "so-budget"`.
- **Verify:** `go test ./internal/app -run '^TestAboveLowR3H4SharedSOBudgetAcrossLogicalCalls$' -count=1`. Current-state evidence run: `sed -n '526,532p;834,848p' internal/app/gate.go | nl -ba` and `sed -n '620,634p;720,730p;752,780p' internal/app/decision_bridge.go | nl -ba`.

---

**System One approval.** choice=`go` confidence=`0.8816` approved=`yes`

## R3-H5 — MED

- **Finding:** Pool ignores per-provider breakers, tries combo before pinned oracle, and `noul` ends the sweep.
- **Grepika map:** `grepika.outline("internal/app/gate.go")`, `grepika.outline("internal/app/combo.go")`, `grepika.outline("internal/app/router_policy.go")`, `grepika.search("soPoolWith|routerBreakerOpen|providerBreakerKey|noul")`. Symbols: `soPoolWith` (`gate.go:720-806`), `askSOQOnceWith` (`gate.go:816-881`), `soAskCandidateWith` (`gate.go:883-1022`), `probeComboStep` (`combo.go:82-198`), `providerBreakerKey` / `routerBreakerOpen` / `routerRecord` (`router_policy.go`).
- **Current state:** Still present. `soPoolWith` builds combo steps first and appends the pinned keyed oracle only as a backstop at `gate.go:797-805`; it never checks `routerBreakerOpen` for combo providers. `askSOQ` only checks `routerBreakerOpen("systemone")` (`gate.go:516-521`). `askSOQOnceWith` loops candidates without per-provider breaker filtering (`853-860`). `soAskCandidateWith` returns `(d, true)` for `noul` (`1026-1035`), so `askSOQOnceWith` returns immediately and ends the sweep.
- **Solution:** Single path in `internal/app/gate.go`:
  1. In `soPoolWith` (`720-806`), build the pinned keyed back candidate first and insert it at the start of `out` (before combo steps) when `cfg.key != ""`; add its `target{back.Base, back.Model, back.Key}` to `seen` first so combo duplicates are skipped. Keep the existing keyless loopback candidate branch unchanged.
  2. In the combo provider loop at `766-794`, after `model := comboModel(...)`, skip the provider when `routerBreakerOpen(providerBreakerKey(p.Name, model))` is true (`continue`). Keep the existing `seen[target{...}]` dedupe including the key.
  3. In `askSOQOnceWith` (`846-875`), do not return a `noul` answer immediately. Track `var lastNoul soDecision; sawNoul := false`; when `ok && d.AnswerType == "noul"`, set `lastNoul = d; sawNoul = true; continue`. After the loop, if no usable answer was found and `sawNoul`, return `lastNoul`; otherwise return the existing fallback/error decision.
  4. Keep `askSOQ`'s `routerBreakerOpen("systemone")` guard as the pinned-oracle breaker guard; combo candidates are filtered individually by their own provider breaker keys in `soPoolWith`.
- **Test:** Add `TestAboveLowR3H5PoolBreakerPinnedOrderAndNoulSweep` to `tests/testdata/internal/app/gate_test.go`. Reset router state; call `routerRecord(providerBreakerKey("combo-provider", "combo-model"), false, time.Millisecond)` until `routerBreakerOpen(providerBreakerKey("combo-provider", "combo-model"))` is true; assert `soPoolWith(cfg)` contains no candidate with `Name == "combo-provider"`. With a pinned key present, assert the first candidate in `soPoolWith(cfg)` has `Name == "systemone"`. Start two `httptest.NewServer` endpoints: server 1 returns `{"answers":{"gate":{"type":"noul","noul":0.9}}}`, server 2 returns a valid choice `"yes"` with confidence `0.9` and probabilities `{"yes":0.9,"no":0.1}`; configure combo providers in order `[server1, server2]`; call `askSOQOnceWith`; assert server 1 hits `== 1`, server 2 hits `== 1`, and `d.Choice == "yes"`. Then configure only server 1 and assert returned `d.AnswerType == "noul"` and `d.Choice == ""`.
- **Verify:** `go test ./internal/app -run '^TestAboveLowR3H5PoolBreakerPinnedOrderAndNoulSweep$' -count=1`. Current-state evidence run: `sed -n '720,806p' internal/app/gate.go | nl -ba -v720` and `sed -n '846,875p' internal/app/gate.go | nl -ba -v846`.

---

**System One approval.** choice=`go` confidence=`0.8629` approved=`yes`

## R3-H6 — MED

- **Finding:** Keyless 401/403/400/422 counts reachable for remote endpoints.
- **Grepika map:** `grepika.outline("internal/app/combo.go")`, `grepika.search("probeComboStep|isSOEndpoint|keyless")`. Symbols: `probeComboStep` (`internal/app/combo.go:82-198`), `isSOEndpoint` (`combo.go:75`).
- **Current state:** Already fixed. `probeComboStep` only treats a keyless non-2xx response as live when `!isSOEndpoint(s.Base)` (`combo.go:176-181`); for a remote SO endpoint (`isSOEndpoint` true) a keyless 400/401/403/422 falls through to the default `ComboResult{OK: false, Detail: "non-2xx response"}`. The loopback `/systemone` 401 case remains covered by the existing `TestComboKeylessSOErrorIsNotReachable` (`tests/testdata/internal/app/combo_test.go:50`), which passed in the baseline run.
- **Solution:** No production code change. Preserve `tests/testdata/internal/app/combo_test.go:50 TestComboKeylessSOErrorIsNotReachable` and `tests/testdata/internal/app/e2e_combo_test.go:TestCmbRunKeylessStatusMatrix` unchanged. Do not broaden `isSOEndpoint` or the keyless non-2xx branch.
- **Test:** Add `TestAboveLowR3H6KeylessRemoteSOStatuses` to `tests/testdata/internal/app/combo_test.go`. For each status in `[]int{400, 401, 403, 422}`, start `httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))` and call `probeComboStep(ComboStep{Name: "remote", Base: srv.URL + "/systemone", Model: "m", Key: ""}, time.Second)`. Assert `got.OK == false` and `got.Detail == "non-2xx response"`. Also assert `probeComboStep(ComboStep{Name: "non-so", Base: srv.URL, Model: "m", Key: ""}, time.Second).OK == true` for the same 401/403 remote non-SO base, preserving existing keyless status-matrix behavior.
- **Verify:** `go test ./internal/app -run '^(TestAboveLowR3H6KeylessRemoteSOStatuses|TestComboKeylessSOErrorIsNotReachable|TestCmbRunKeylessStatusMatrix)$' -count=1`. Baseline command run: `go test ./internal/app -run '^(TestComboKeylessSOErrorIsNotReachable|TestGapE2EEnforcingSOOutageRefusal)$' -count=1` passed.

---

**System One approval.** choice=`go` confidence=`0.9142` approved=`yes`

## R3-J1 — MED

- **Finding:** Semaphore rejection is booked as SO health failure; burst of 3 parallel asks can open breaker and deny everything for cooldown (`gate.go:528-533, 544-545`, `router_policy.go:27, 305-317`).
- **Grepika map:** `grepika.outline("internal/app/gate.go")`, `grepika.outline("internal/app/router_policy.go")`, `grepika.search("soSem|so-guard|routerRecord|routerAllow")`. Symbols: `askSOQ` (`gate.go:509-557`), `soSem` (`gate.go:661-662`), `routerAllow` (`router_policy.go:240-263`), `routerRecord` (`router_policy.go:285-322`).
- **Current state:** Not reproducible. The semaphore `default` branch returns immediately at `gate.go:541-544` before `start := time.Now()` and before the `routerRecord` call at `549-552`. `soAttemptRecord` at line 544 is also after the `select`, so a semaphore rejection does not increment attempts. `routerAllow` is read-only (`router_policy.go:240-263`), and no other caller records SO health for `Reason: "so-guard"`. A burst beyond `soSem` capacity (2) denies only the rejected request in enforcing; it does not increment the breaker or open a cooldown.
- **Solution:** No production code change. Preserve existing regression guards `tests/testdata/internal/app/e2e_state_io_test.go:899 TestGapE2EEnforcingSOOutageRefusal` and `tests/testdata/internal/app/e2e_http_test.go:1303 TestSimF5` unchanged. Add the new semaphore-breaker regression test below so a future refactor cannot move the guard into the recorded path.
- **Test:** Add `TestAboveLowR3J1SemaphoreRejectDoesNotRecordHealth` to `tests/testdata/internal/app/gate_test.go`. Reset router state and `soAttemptN = 0`; fill `soSem <- struct{}{}` twice; call `askSOQ` with a valid state/question. Assert `d.Reason == "so-guard"`, `soAttemptN == 0`, and no `"systemone"` breaker entry was created or its failure count is unchanged. Drain both `<-soSem` tokens; call `askSOQ` against a valid fake SO server and assert `d.Choice == "yes"` and `soAttemptN == 1`.
- **Verify:** `go test ./internal/app -run '^(TestAboveLowR3J1SemaphoreRejectDoesNotRecordHealth|TestGapE2EEnforcingSOOutageRefusal|TestSimF5)$' -count=1`. Baseline command run: `go test ./internal/app -run '^(TestComboKeylessSOErrorIsNotReachable|TestGapE2EEnforcingSOOutageRefusal)$' -count=1` passed; current-state evidence from `sed -n '535,552p' internal/app/gate.go | nl -ba -v535`.

---

**System One approval.** choice=`go` confidence=`0.9348` approved=`yes`

## R5-2

### Finding
Six finalgate claims cited stale source spans, so `TestAllClaimsResolve` failed and finalgate could not emit `VERDICT COMPLETE`.

### Grepika map
- `scripts/finalgate/main.go:52-78` claim definitions K1 through K24.
- `scripts/finalgate/main.go` `resolve` resolves cited file paths and line ranges.
- `tests/testdata/scripts/finalgate/main_test.go:44` `TestAllClaimsResolve`.
- `scripts/finalgate/evidence/FINALGATE-CURRENT.txt:29-31` records claim fingerprint, aggregate, and verdict.

### Current state
Fixed. All current claims at `scripts/finalgate/main.go:52-78` resolve. `FINALGATE-CURRENT.txt:29` records `CLAIMTEXT e9804c91555ad9bd70ea56a00dc8697ee2f5ec777708dce525a9b0bb662012e7 closed 24/24`, `:30` records `AGGREGATE 0.8587 mean over 24 closed claims, min 0.8079, open 0`, and `:31` records `VERDICT COMPLETE 24/24`.

### Solution
No production code change. Preserve the existing guards. Keep claim citations tied to live symbols and line spans; future source shifts require refreshed claims and evidence.

### Test
Guard: `tests/testdata/scripts/finalgate/main_test.go:44` `TestAllClaimsResolve` loops all 24 claims and asserts `resolve(c) == nil`. Companion `TestResolveFailsClosed` asserts missing citations, missing paths, line `99999`, line `0`, and zero-start ranges return errors.

### Verify
`go test ./scripts/finalgate -count=1 -run 'TestAllClaimsResolve|TestResolveFailsClosed' -v`. Observed tests pass and finalgate package returns `ok`.

**System One approval.** choice=`go` confidence=`0.8749` approved=`yes`

## R5-3

### Finding
`docs/VERIFY.md` disagreed with `FINALGATE-CURRENT.txt` on aggregate score, claimtext, and app test count, and the evidence workflow requires the documented current values.

### Grepika map
- `docs/VERIFY.md:38-41` records current finalgate aggregate, claimtext, finalgate counts, and evidence values.
- `scripts/finalgate/evidence/FINALGATE-CURRENT.txt:1-31` stores current transcript.
- `tests/testdata/scripts/docfacts_test.go:55` `TestDocsMatchDerivedFacts` derives counts and finalgate facts from source and checks docs.

### Current state
Fixed. `docs/VERIFY.md:38` records `AGGREGATE 0.8587 mean over 24 closed claims, min 0.8079, open 0`, matching `FINALGATE-CURRENT.txt:30`. `docs/VERIFY.md:40` records `CLAIMTEXT e9804c91555ad9bd70ea56a00dc8697ee2f5ec777708dce525a9b0bb662012e7 closed 24/24`, matching `FINALGATE-CURRENT.txt:29`. `docs/VERIFY.md:41` records `app test functions: 1064`, `ascii clean: 256 files`, and digest `3a457f68fce064154aeae05b6178d490cccc4f3494f9ea3a8e75094f7aea2cdc`, matching `FINALGATE-CURRENT.txt:2-3` and K12.

### Solution
No production code change. Preserve the existing guard. Update doc values from a fresh finalgate run whenever claims, scores, binary, or test counts change.

### Test
Guard: `tests/testdata/scripts/docfacts_test.go:55` `TestDocsMatchDerivedFacts`. It computes live `mean`, `minScore`, claim lines, test counts, and production counts, then asserts `docs/VERIFY.md` contains `AGGREGATE <mean> mean over 24 closed claims, min <minScore>`, `main.go:<k16Line>`, and `main.go:<claimsStart>-<claimsEnd>`, and rejects stale strings including `AGGREGATE 0.8584`, `main.go:63`, and `main.go:48-72`.

### Verify
`go test ./scripts -run TestDocsMatchDerivedFacts -count=1 && go run ./scripts/verifykit/cmd/evidencecheck`. On the pinned tree both exited 0. On the current uncommitted tree `TestDocsMatchDerivedFacts` fails because `docs/IMPROVEMENT_MAP.md` lacks derived `55.437 satır` and `32.548 satır`, and `evidencecheck` reports stale `cited sha256`; regenerate docs and evidence before expecting green.

**System One approval.** choice=`go` confidence=`0.9126` approved=`yes`

## R5-4

### Finding
`config.txt` has two readers with different semantics. `verifykit/pin.go` takes the first exact key, while `internal/app/state.go` trims key whitespace, skips comments, keeps the last duplicate, and rejects an unsafe state directory. A duplicate key, spaced key, or unsafe state directory can produce different approval values between releasegate and app code.

### Grepika map
- `scripts/verifykit/pin.go:17-29` `ConfigValueFrom` calls `app.ReadStateFile`, splits trimmed lines with `strings.Cut(..., "=")`, requires exact `name == key`, and returns the first match.
- `scripts/verifykit/pin.go:32-36` `ConfigValueInHome` locates `<home>/.walsy-system1/config.txt`.
- `scripts/releasegate/main.go:701-710` `configValue` and `configValueFrom` delegate to `verifykit`.
- `scripts/releasegate/main.go:607-620` `approvalOwner` uses `configValue` for `m1_approval_owner`, `m1_approval_tag`, and `m1_approval_digest`.
- `internal/app/state.go:871-895` `readSOConfigStrict` trims key whitespace, skips blank and `#` lines, and last-wins on duplicates.
- `internal/app/state.go:786-795` `soConfigPath` and `:136-145` `stateRootIfSafe` reject non-`0700` or symlinked state directories.

### Current state
Open. A duplicate `m1_approval_owner` line returns the first value in `ConfigValueFrom` but the last value in `readSOConfigStrict`. A key with spaces before `=` is accepted by `state.go` after `strings.TrimSpace(f[0])` but not by `ConfigValueFrom`, whose `name` retains the space. `ConfigValueFrom` enforces regular-file `0600` shape through `ReadStateFile` but does not enforce `stateRootIfSafe`, while app state readers reject unsafe state directory permissions. `docs/VERIFY.md:25` documents only the file boundary, not equivalent parsing semantics.

### Solution
Make one reader authoritative. In `internal/app/state.go`, extract the line parser from `readSOConfigStrict` into unexported `parseSOConfig(data []byte) map[string]string` with the existing semantics: trim CR and whole line, skip blank and `#`, SplitN on `=`, trim key, skip empty or key longer than 64 bytes, trim value, last duplicate wins. Export `func ReadSOConfigValue(path, key string) (string, bool, error)` that applies `stateRootIfSafe(filepath.Dir(path))`, calls `readStateFile(path)`, parses with `parseSOConfig`, and returns the key value. Make `readSOConfigStrict` call `parseSOConfig(data)` after `loadSOConfigSnapshot`. Replace `verifykit.ConfigValueFrom` body with `v, ok, err := app.ReadSOConfigValue(path, key); if err != nil || !ok { return "" }; return v`. Keep `ConfigValueInHome` unchanged. This gives releasegate and app identical duplicate, whitespace, comment, file-mode, symlink, size, and state-dir behavior.

### Test
Add `TestSOConfigReaderParity` in `tests/testdata/internal/app/e2e_state_io_test.go`. It writes config containing `# owner=comment`, ` m1_approval_owner = alice `, `dup=first`, `dup=second`, and asserts `readSOConfigStrict()` yields `m1_approval_owner == "alice"` and `dup == "second"`; then chmods state dir to `0755` and asserts `readSOConfigStrict()` returns error containing `state dir rejected`. Add `TestConfigValueFromMatchesStateReader` in `tests/testdata/scripts/releasegate/main_test.go`. It uses the same duplicate and spaced-key fixture and asserts `configValueFrom(path, "m1_approval_owner") == "alice"` and `configValueFrom(path, "dup") == "second"`; then chmods the state dir to `0755` and asserts `configValueFrom(path, "dup") == ""`. Existing `TestConfigValueFromRejectsUnsafeFile` and `TestApprovalOwnerBinding` must remain passing.

### Verify
Not implemented; current source still has divergent readers. Closing verification command: `go test ./internal/app -run 'TestSOConfigReaderParity|TestGapStateReadSOConfigIgnoresMalformedLines' -count=1 && go test ./scripts/releasegate -run 'TestConfigValueFromMatchesStateReader|TestConfigValueFromRejectsUnsafeFile|TestApprovalOwnerBinding' -count=1`.

**System One approval.** choice=`go` confidence=`0.9133` approved=`yes`

## R7-1

**Finding.** `/ui/build` used only a process-local `buildSlot`; a second dashboard process could race on `dist/<binary>.tmp` and `.prev`.

**Grepika map.**
- Query `handleUIBuild buildSlot withStateFileLock BUILD ALREADY RUNNING` (fts): `internal/app/build.go:190` (`buildSlot` comment), `tests/testdata/internal/app/fix14_test.go:33` (`BUILD ALREADY RUNNING` assertion).
- Query `handleUIBuild|buildSlot|withStateFileLock` (grep): `internal/app/build.go:347` (`handleUIBuild`), `:365` (`withStateFileLock(filepath.Join(dir, "build"), 0, ...)`), `:382` (`handleUIBuildLocked`).

**Current state.** Fixed. `handleUIBuild` keeps the process-local slot (`build.go:348-354`) and holds an inter-process non-blocking lock on `stateDir()/build` (`:355-378`). `handleUIBuildLocked` runs inside the lock callback, so build and install are covered. Lock contention returns `BUILD ALREADY RUNNING` (`:373-375`). `TestBuildRejectsConcurrentProcess` (`fix14_test.go:15-44`) passes.

**Solution.** No production change. Keep existing process slot plus inter-process lock. Regression guard: `TestBuildRejectsConcurrentProcess`.

**Test.** Existing: `TestBuildRejectsConcurrentProcess`. Needed: none.

**Verify.**
```text
go test ./internal/app -run '^TestBuildRejectsConcurrentProcess$' -count=1 -v
```

**System One approval.** choice=`go` confidence=`0.9429` approved=`yes`

## R7-2

**Finding.** Route-test secret scan checked only raw JSON text; escaped secrets could pass into routing.

**Grepika map.**
- Query `guardrailSecretHitValue handleRouterRouteTest decoded` (fts): `internal/app/dashboard.go:1565` (`json.Unmarshal(raw, &decoded) == nil && guardrailSecretHitValue(decoded)`).
- Query `guardrailSecretHitValue|handleRouterRouteTest` (grep): `internal/app/dashboard.go:1552` raw scan, `:1564-1567` decoded scan, `:1601-1625` `guardrailSecretHitValue`.

**Current state.** Fixed. `handleRouterRouteTest` scans raw bytes (`dashboard.go:1552`) and then scans every decoded JSON string/map value (`:1564-1567`, helper `:1598-1625`), covering JSON escapes and unknown key names. `TestRouteTestScansDecodedSecret` (`fix14_test.go:47-57`) passes.

**Solution.** No production change. Keep both raw and decoded scans. Regression guard: `TestRouteTestScansDecodedSecret`.

**Test.** Existing: `TestRouteTestScansDecodedSecret`. Needed: none.

**Verify.**
```text
go test ./internal/app -run '^TestRouteTestScansDecodedSecret$' -count=1 -v
```

**System One approval.** choice=`go` confidence=`0.9603` approved=`yes`

## R8-2 — MED

- **Finding:** In enforcing mode an out-of-shape SO answer is relayed unjudged. `d.Reason != ""` denies only guard/malformed/invalid-probabilities/truncated reasons, so `invalid-response` falls through to `passResult(d.Reason, true)` and the `d.Choice == ""` deny branch is never reached.
- **Grepika map:** `grepika.outline("internal/app/gate.go")`, `grepika.outline("internal/app/route.go")`, `grepika.search("invalid-response|routeDecision|shapeOK")`. Symbols: `soAskCandidateWith` (`gate.go:883-1022`), `validSOAnswer` (`gate.go:1095-1168`), `askSOQOnceWith` (`gate.go:816-881`), `askSOQ` (`gate.go:509-557`), `routeDecision` (`route.go:651-742`), `steerFailOpen` (`decision_bridge.go:1685-1696`).
- **Current state:** Still present. `validSOAnswer` returns `Reason: "invalid-response"` for wrong type, choice outside criteria, and out-of-range confidence (`gate.go:1095-1168`). `soAskCandidateWith` returns that decision (`1012-1015`). `askSOQOnceWith` preserves it (`861-872`). `routeDecision` enters `case d.Reason != ""` (`route.go:667`), checks only `guardReason`, `malformed_response`, `invalid_probabilities`, and `input_truncated` (`route.go:673-676`), then returns `passResult(d.Reason, true)` (`route.go:678`). `d.Choice == ""` enforcing deny at `route.go:688-691` is never reached. `steerFailOpen["invalid-response"] == true` (`decision_bridge.go:1687`) also keeps the bridge from blocking it.
- **Solution:** In `internal/app/route.go:673-676`, add `|| d.Reason == "invalid-response"` to the enforcing deny condition. Reuse the existing enforcing result shape used for `malformed_response`: `r := routeResult{Decision: decDeny, Reason: d.Reason, Covered: true, Abstained: true}; r.Steer = withSteer("blocked", SteerText(d.Reason, "")); return withRaw(r)`. Keep advisory behavior at `route.go:678` unchanged. Also change `askSOQ` shapeOK at `gate.go:553` so `invalid-response` is not recorded as healthy: `shapeOK := d.Reason == "" || d.Reason == "so-degraded" || d.Reason == "invalid_probabilities"` (remove `d.Reason == "invalid-response"`). This is safe because `invalid-response` is an answer-shape failure, not a transport failure.
- **Test:** Add `TestAboveLowR82InvalidResponseDeniedInEnforcing` to `tests/testdata/internal/app/route_test.go`. Set `t.Setenv("WALSY_SO_MODE", "enforcing")`. For each `soDecision` shape produced by wrong type, choice outside criteria, and confidence `1.5`, call `routeDecision(soDecision{Reason: "invalid-response", Choice: "maybe"}, nil, 0.8, nil)`; assert `Decision == decDeny`, `Reason == "invalid-response"`, `Covered == true`, `Abstained == true`, and `strings.Contains(Steer, "blocked")`. Then set `t.Setenv("WALSY_SO_MODE", "advisory")` and assert the same input returns `Decision == decPass` and `Reason == "invalid-response"`. Also assert `askSOQ` with a fake invalid-response answer does not call `routerRecord("systemone", true, ...)`.
- **Verify:** `go test ./internal/app -run '^TestAboveLowR82InvalidResponseDeniedInEnforcing$' -count=1`. Current-state evidence run: `sed -n '667,693p' internal/app/route.go | nl -ba -v667` and `sed -n '1095,1135p' internal/app/gate.go | nl -ba -v1095`.

---

**System One approval.** choice=`go` confidence=`0.9110` approved=`yes`

## R9-1

### Finding
`runHTTP` prints the `serveHTTP` error and returns normally, so the process exits 0 instead of 1 like adjacent transport error branches.

### Grepika map
- grepika search `runHTTP serveHTTP os.Exit main.go` -> `internal/app/main.go`.
- Code check: `internal/app/main.go:251` (`runHTTP`), lines 264-266 call `serveHTTP(l, upstream)` and print `"http serve:"` without `os.Exit(1)`; adjacent listen error at 259-263 exits 1.

### Current state
Present at HEAD. `runHTTP` at `internal/app/main.go:264-266` prints the serve error and returns, so `Main` falls off the switch and exits 0.

### Solution
Extract `serveHTTPOrExit(l net.Listener, upstream string)` in `internal/app/main.go`: call `serveHTTP(l, upstream)`; on non-nil error `fmt.Fprintln(os.Stderr, "http serve:", err)` and `os.Exit(1)`. Have `runHTTP` call `serveHTTPOrExit(l, upstream)` after `listenHTTP` succeeds. Add tests in `tests/testdata/internal/app/fix14_test.go`: helper `TestR9_1ServeHTTPErrorHelper` checks `GO_WANT_R9_1=1`, creates and closes a TCP listener with `net.Listen("tcp","127.0.0.1:0")` + `l.Close()`, calls `serveHTTPOrExit(l, "")`, and exits 0 if it returns; test `TestR9_1RunHTTPExitsOnServeError` runs `os.Args[0]` with `-test.run=^TestR9_1ServeHTTPErrorHelper$` and env `GO_WANT_R9_1=1`, asserts `*exec.ExitError` exit code `1` and combined output contains `http serve:`.

### Test
`TestR9_1RunHTTPExitsOnServeError` in `tests/testdata/internal/app/fix14_test.go`, asserting exit code 1 and stderr `http serve:`.

### Verify
`go test ./internal/app -run '^TestR9_1RunHTTPExitsOnServeError$' -count=1`

**System One approval.** choice=`go` confidence=`0.8494` approved=`yes`

## R9-2

### Finding
`Main` prints `errMCPInstanceLive` and returns, so a second `-transport tools` process exits 0 without serving; adjacent claim errors exit 1.

### Grepika map
- grepika search `claimMCPInstance errMCPInstanceLive Main exit` -> `internal/app/main.go`, `docs/SO_ROUTER_MUST_HAVES.md`.
- Code check: `internal/app/main.go` tools branch checks `errors.Is(err, errMCPInstanceLive)` and prints then `return`, while the `err != nil` branch prints `"MCP instance:"` and calls `os.Exit(1)`.

### Current state
Present at HEAD. In `internal/app/main.go` the `errMCPInstanceLive` branch prints the error and returns exit code 0 instead of failing like the adjacent claim-error branch.

### Solution
In `internal/app/main.go` tools branch, change the `errors.Is(err, errMCPInstanceLive)` branch from `return` to `os.Exit(1)` after `fmt.Fprintln(os.Stderr, err)`, matching the adjacent claim-error exit. Add tests in `tests/testdata/internal/app/fix14_test.go`: helper `TestR9_2LiveInstanceHelper` checks `GO_WANT_R9_2=1`, sets `os.Args = []string{"walsy-system1","-transport","tools"}` and calls `Main`; test `TestR9_2LiveInstanceExitsNonZero` uses `withGoroutineHome(t)`, calls `claimMCPInstance()` in the parent and defers `releaseMCPInstance`, runs `os.Args[0]` with `-test.run=^TestR9_2LiveInstanceHelper$` and env `GO_WANT_R9_2=1` inheriting the same `HOME`, asserts `*exec.ExitError` exit code `1` and combined output contains `already`.

### Test
`TestR9_2LiveInstanceExitsNonZero` in `tests/testdata/internal/app/fix14_test.go`, asserting exit code 1 for a live MCP instance.

### Verify
`go test ./internal/app -run '^TestR9_2LiveInstanceExitsNonZero$' -count=1`

**System One approval.** choice=`go` confidence=`0.8735` approved=`yes`

## R9-3

### Finding
`opencodeMCPSnippet` emits `-listen ""` for unix without listen and prints unknown transports verbatim instead of falling back to tools.

### Grepika map
- grepika search `opencodeMCPSnippet unix listen fallback tools` -> `internal/app/bootstrap.go` score 1.
- Code check: `internal/app/bootstrap.go` `opencodeMCPSnippet` switch falls back to tools for `unix` when listen is empty and for any unknown transport.

### Current state
Fixed at HEAD. `internal/app/bootstrap.go` normalizes empty-listen `unix` and unknown transports to the tools transport with `-dashboard-listen 0`, and `TestBootstrapPrintClientConfig` already has subcases `unix without listen falls back to tools` and `unknown transport falls back to tools` in `tests/testdata/internal/app/bootstrap_test.go`.

### Solution
No production code change. Preserve the transport normalization switch in `internal/app/bootstrap.go` and keep the existing regression subcases `unix without listen falls back to tools` and `unknown transport falls back to tools` in `TestBootstrapPrintClientConfig`; do not emit empty `-listen` arguments.

### Test
Existing `TestBootstrapPrintClientConfig` subcases `unix without listen falls back to tools` and `unknown transport falls back to tools` in `tests/testdata/internal/app/bootstrap_test.go`.

### Verify
`go test ./internal/app -run '^TestBootstrapPrintClientConfig$' -count=1`

**System One approval.** choice=`go` confidence=`0.9517` approved=`yes`

## N8

### Finding

A running process can downgrade SO mode from enforcing to advisory, or turn Router V2 off, by editing environment or config without signed approval.

### Grepika map

`internal/app/state.go` soMode, soModeStartupError, soConfigPath; `internal/app/router_v2_runtime.go` routerV2Enabled; `internal/app/main.go` startup call.

### Current state

At HEAD, `soMode` re-reads env and config on every call and returns the new mode directly. `soModeStartupError` validates enforcing approver at startup but stores nothing. After startup in enforcing mode, setting `WALSY_SO_MODE=advisory` or `so_mode=advisory` immediately downgrades enforcement. `routerV2Enabled` likewise returns false as soon as `WALSY_ROUTER_V2` flips off.

### Solution

In `internal/app/state.go`, add `var soModeStartupLatch sync.Map`. At the end of `soModeStartupError` after successful validation, compute `path, _ := soConfigPath()` and `v2 := routerV2Enabled()` while the latch is still absent, then call `soModeStartupLatch.Store(path, mode)` and `routerV2StartupLatch.Store(path, v2)`. In `soMode`, after defaulting an empty mode to advisory, load the latch for `soConfigPath()`; if latched mode is `soModeEnforcing` and the freshly resolved mode is not enforcing, call `routerAudit("so_mode", "mode", v, "outcome", "denied", "reason", "runtime_downgrade")` and return `soModeEnforcing`. In `internal/app/router_v2_runtime.go`, add `var routerV2StartupLatch sync.Map`; `routerV2Enabled` first loads the latch for `soConfigPath()` and returns the stored bool when present, otherwise applies the existing env check.

### Test

`TestSOModeRuntimeDowngradeDeniedAfterStartup` in `internal/app/sub14_n8_test.go`: set `WALSY_SO_MODE=enforcing`, `WALSY_SO_APPROVER=ops`, call `soModeStartupError` and assert nil; set `WALSY_SO_MODE=advisory`; assert `soMode() == soModeEnforcing`. `TestRouterV2RuntimeOffDeniedAfterStartup`: set `WALSY_SO_MODE=advisory` and `WALSY_ROUTER_V2=on`, call `soModeStartupError` and assert nil; set `WALSY_ROUTER_V2=off`; assert `routerV2Enabled() == true`. Both tests use `gapStateHome(t)` and `t.Setenv`.

### Verify

`go test ./internal/app -run 'TestSOModeRuntimeDowngradeDeniedAfterStartup|TestRouterV2RuntimeOffDeniedAfterStartup' -count=1`

**System One approval.** choice=`go` confidence=`0.8634` approved=`yes`

## R10-3

### Finding

Post-check outcome recording treats low-quality and host-flagged responses as successful because success only checks `ToolError`.

### Grepika map

`internal/app/decision_bridge.go` routerPostCheck, RouterOutcome, routerResponseSignal.

### Current state

At HEAD, `routerPostCheck` sets `success := !sig.ToolError`. It sets feedback to `"low_quality"` when `sig.LowQuality` is true and to `"tool_error"` for tool errors, but never clears `success` for `LowQuality` or `HostFlag`. The outcome table records those bad responses as `Success: true`, biasing candidate health upward.

### Solution

In `internal/app/decision_bridge.go`, replace the success/feedback block with a switch: default `feedback = "success"`, `success = true`; `sig.ToolError` sets `"tool_error"` and `success = false`; `sig.HostFlag != ""` sets `"host_flag"` and `success = false`; `sig.LowQuality` sets `"low_quality"` and `success = false`. Record that `success` in `RouterOutcome`.

### Test

`TestR10LowQualityOutcomeFailure` in `internal/app/sub14_r10_3_test.go`. Drive `routerPostCheck` with a response whose signal has `LowQuality: true`; assert recorded outcome has `Success == false` and `Feedback == "low_quality"`. Repeat with `HostFlag: "host-flag"`; assert `Success == false` and `Feedback == "host_flag"`.

### Verify

`go test ./internal/app -run 'TestR10LowQualityOutcomeFailure' -count=1`

**System One approval.** choice=`go` confidence=`0.9667` approved=`yes`

## R15-5

### Finding

The router snapshot hash is computed from the rebuilt envelope instead of the original state, so volatile-field stripping and skeleton rebuild change the identity of the same request.

### Grepika map

`internal/app/router_v2_wire.go` routeV2Select, snapshot hash construction; `internal/app/state_skeleton.go` soStateFromEnvelope.

### Current state

At HEAD, the snapshot hash is derived after rebuilding the envelope from `StateSkeleton`. Fields omitted or normalized during the rebuild alter the hash, so the same original state can produce a different snapshot identity and miss cache or receipt correlation.

### Solution

In `internal/app/router_v2_wire.go`, compute the snapshot hash from the original request state string before any skeleton rebuild or override mutation, store it on the snapshot/decision, and reuse that stored hash for cache keys and receipts. Do not recompute the hash from the rebuilt envelope.

### Test

`TestR15SnapshotHashOriginalState` in `internal/app/sub14_r15_test.go`. Call the snapshot builder twice with identical original state and volatile fields; assert the two hashes are equal and equal `sha256` of the normalized original state, not the rebuilt skeleton JSON.

### Verify

`go test ./internal/app -run 'TestR15SnapshotHashOriginalState' -count=1`

**System One approval.** choice=`go` confidence=`0.9351` approved=`yes`

## Round 16 audit — R16-CLI-REPLAY

### Finding
`walsy-router --replay` returned `no_decision` for a high-risk-only candidate set instead of `needs_confirmation`, and its `snapshot_hash` hashed the filtered candidate subset rather than the original input snapshot.

### Current state
Fixed in `internal/app/router_v2_cli.go`. The replay branch now sets the filtered set's snapshot and manifest hashes from the original set, and when replay is not selected it applies `ConfirmationCandidatesWithSignals`, matching the default CLI and route-test paths.

### Test
`TestR16RouterCLIReplayConfirmationAndSnapshot` in `tests/testdata/internal/app/router_v2_cli_test.go` asserts exit code 2, `needs_confirmation`, selected candidate, candidate list, and original snapshot hash for replay.

### Verify
`go test ./internal/app -run '^TestR16RouterCLIReplayConfirmationAndSnapshot$' -count=1`

Full round verification: `go build ./...`, `go vet ./...`, `gofmt -l internal/app scripts` clean; `go test ./internal/app -count=1` pass (159.282s).

**System One approval.** choice=`go` confidence=`0.9766` approved=`yes`
## Round 18: 1 fix (0 critical, 1 high, 0 medium)
- High: `internal/app/mcp_tools.go` `runToolsServer` and `internal/app/decision_bridge.go` routed local MCP `system1_decide` frames through Router V2. With `WALSY_ROUTER_V2=on` and valid `router-v2-scopes.json`, V2 returned a candidate routing decision or guard refusal with empty `LastDecision`, so the built-in manual tool returned `error: model unavailable or answer outside the item label set` instead of the item label. `toolsGateFrame`/`runToolsServer` now use `decideFrameDetailedSkipV2` for `system1_decide`, direct `toolsDecideWithBridge` uses `decideItemV1`, and `skipV2` propagates through `decideWithKeySkipV2`, `routeWithSessionBudgetSkipV2`, `routeInnerBudgetSkipV2`, and `reaskLowConfidenceWithBudgetSkipV2`. Regression `TestR18System1DecideWorksWithRouterV2` in `tests/testdata/internal/app/fix14_test.go` failed before fix and passes after; one SO POST.
- Added 1 test (1173 app test functions); rebuilt binary digest `f86f04f1d73c2d520c2f99199e9b1abdcb3aded70e0e25dceb767b41f65b17f3`, size `15185906`, `pclntab:11912`; updated `walsy-system1.digest.json`, `docs/VERIFY.md`, `docs/IMPROVEMENT_MAP.md`, `scripts/finalgate/main.go`, `scripts/relay56/TRANSCRIPT.txt`, re-pinned K12/K13/K15/FINALGATE-CURRENT. `bash scripts/verify.sh` PASS 9/10 (stage 9 skipped pending M1 approval, `EXIT=0`), `inputs sha256 8ad5602cd7cd7f422f2e0a19b069eb964aa54b136a3b33f201164f3712875c00`, full `go test ./internal/app -count=1` pass, `go test ./scripts/... -count=1` pass, evidencecheck pins OK, FINALGATE-CURRENT 24/24 complete aggregate 0.8588 min 0.8079. System One finding gate fix=yes confidence 0.9692; coverage yes 0.9714; anti-shirk stop go 0.9571; final-report complete 0.9533.
## Round 17: 1 fix (0 critical, 0 high, 1 medium)
- Medium: `internal/app/decision_bridge.go` pending route stored raw-params `stateEnvelope`, dropping server-derived `Signals` and inferred `Item`; `routerPostCheck` escalation ignored request `ContentSignals` and could escalate `classify malware sample` (safety signal) to `model:TypeSafe/jev-1.16.0` with `signals=pii`. `internal/app/route.go` now keeps the actual server-built envelope on `routeResult.v2Envelope` from `routeInnerBudget`, and `observeRouterDecision` prefers it. Regression `TestR17PostCheckUsesDerivedRequestSignals` in `tests/testdata/internal/app/fix14_test.go` failed before fix (escalation receipt) and passes after. Targeted tests, `go build ./...`, `go vet ./...`, `gofmt -l internal/app scripts`, and full `go test ./internal/app -count=1` pass (157.598s). System One finding gate: choice=`go` confidence=`0.9539`, fix=`yes` confidence=`0.8975`.

## Round 19: 1 fix (0 critical, 1 high, 0 medium)
- High: `internal/app/dashboard.go` `/api/router/v2/route-test` live-SO path (`call_so=true`) bypassed production V2 selection, dropping derived request signals/permissions from the SO evaluation and overriding live SO confirmation with local rescore. Now delegates to production `routeV2Select` on full candidate sets and preserves live SO confirmation. Regression `TestR19RouteTestLiveSOUsesProductionSelection` in `tests/testdata/internal/app/fix14_test.go` failed before fix and passes after.
- Added 1 test (1174 app test functions); rebuilt binary digest `75749c599efda4e0ba739e891e9a27e317a01ba4f56bf69a7f8b95db5c620d55`, size `15185826`, `pclntab:11911`; updated `walsy-system1.digest.json`, `docs/VERIFY.md`, `docs/IMPROVEMENT_MAP.md`, `scripts/finalgate/main.go`, `scripts/relay56/TRANSCRIPT.txt`, re-pinned K12/K15/FINALGATE-CURRENT. `bash scripts/verify.sh` PASS 9/10 (stage 9 skipped pending M1 approval, `EXIT=0`), `inputs sha256 6ef62dcfda25f53a3fc0e7d2f3126e59102629f8b64fbec5c755e048f7e79475`; FINALGATE-CURRENT 24/24 complete aggregate 0.8583 min 0.8079. System One finding fix gate go 0.9751; coverage complete 0.8624; final-report complete 0.9438; stop go 0.9647.

## Round 20: 1 fix (0 critical, 1 high, 0 medium)
- High: manual `walsy-router` and dashboard `/api/router/v2/route-test` used only explicit request `signals`, bypassing deterministic state-derived PII/safety/complexity filters. Added `mergeRouterInputSignals` deriving signals from state, unioning explicit flags and preserving explicit complexity across CLI and route-test filters, confirmations and live SO. Regression `TestR20RouteTestDerivesSignalsFromState` and updated R19 hint coverage pass. System One finding gate go 0.976; coverage complete 0.922; final-report complete 0.942; stop go 0.951.

## Round 21: 1 fix (0 critical, 1 high, 0 medium)
- High: `internal/app/gate.go` `soAskCandidateWith` sent only `x-api-key` for non-loopback providers while `keytest` and combo paths sent `Authorization: Bearer` as well. Nace Drex accepts the key in keytest/combo but rejects the real decision path. Fixed by setting both headers for non-loopback candidates; loopback stays keyless. Regression `TestR21SOProviderSendsBearerAuth` failed before fix and passes after.

## Round 22: 2 fixes (0 critical, 1 high, 1 medium)
- High: `internal/app/transport_http.go` HTTP MCP proxy matched an upstream server policy but enforced only host and auth, never that server's `AllowedTools`; `enforcingGate` union check over all servers allowed cross-server tool allowlist bypass. Added `mcpProxyToolAllowed` called by `proxyHTTP` before contacting the upstream. Regression `TestR22ProxyHTTPMCPToolAllowlistPerUpstream` in `tests/testdata/internal/app/fix14_test.go` failed before fix and passes after.
- Medium: Nace Drex System One responses include `evaluation_time_ms` and `request_id` echo metadata, but strict object allowlists in `internal/app/combo.go` `validSOProbeBody` and `internal/app/gate.go` `soAskCandidateWith` rejected them, so combo reported the provider failed and gate calls degraded. Added both fields to both allowlists; regression `TestR22SOProviderEchoFieldsAccepted` in `tests/testdata/internal/app/fix14_test.go` failed before fix and passes after.
- Added 3 tests (1178 app test functions, 1355 total test functions, 58.929 test LOC); rebuilt binary digest `798ab8749a0e33125a362205497d48516f78f0a9dc2a4f199390f6f542e7546f`, size `15185954`, `pclntab:11913`; updated `walsy-system1.digest.json`, `docs/VERIFY.md`, `docs/IMPROVEMENT_MAP.md`, `scripts/finalgate/main.go`, `scripts/relay56/TRANSCRIPT.txt`, re-pinned K12/K13/K15/FINALGATE-CURRENT.
## Round 23: 1 fix (0 critical, 1 high, 0 medium)
- High: global MCP singleton claim refused every later `-transport tools` process, breaking OpenCode workspaces/subagents while first owner lived. `internal/app/main.go` now keeps non-owner processes serving stdio tools without dashboard or log clearing; first owner retains claim, dashboard and cleanup. Updated `TestR9_2LiveInstanceServesWithoutExit`, `TestDashboardAutoOpenE2E/mcp_instance_single_owner_and_log_clear` and `TestDashboardAutoOpenE2E/mcp_owner_log_clear_api` prove follower serves, preserves audit and claim, starts no dashboard, and survives owner exit.
- No new test functions (1178 app test functions, 1355 total test functions, 58.996 test LOC); rebuilt binary digest `0652807b7a7cd35007372c6a6f0003eb1db5a44b2a4f38abb7edf079d3e186b7`, size `15185954`, `pclntab:11913`; updated `walsy-system1.digest.json`, `docs/VERIFY.md`, `docs/IMPROVEMENT_MAP.md`, `scripts/finalgate/main.go`, `scripts/relay56/TRANSCRIPT.txt`, re-pinned K12/K13/K15/FINALGATE-CURRENT. `bash scripts/verify.sh` PASS 9/10 (stage 9 skipped pending M1 approval, `EXIT=0`), `inputs sha256 b827b6b198c1d6c15fdaaece4a65fb07dc6a59060df5afbfdd998857fa03a666`; FINALGATE-CURRENT 24/24 complete aggregate 0.8591 min 0.8079.

### Round 24 (2026-12-26)
- **R24-1 fixed:** `internal/app/transport_http.go` `mcpHTTPHandlerUpstream` DELETE path now checks `sessionActive`, calls `proxyHTTPDelete` to forward termination upstream, returns `403` on policy/auth denial or `502` on upstream failure without ending local pin, and ends local pin after upstream success.
- Regression: `TestHTTPDeleteEndsSession` now asserts upstream `DELETE` hit count `1` and matching `Mcp-Session-Id`; `go test ./internal/app -count=1` passes.
### Round 25 (2026-12-26)
- **R25-1 fixed:** `internal/app/router_v2_guards.go` `routeV2Guarded` now handles every enforcing-mode `RouterNeedsConfirmation`: `so-noul` records the no-answer reason and sets the `so-noul` steer so `enforcingGate` blocks the frame; `confirmation_required` keeps the existing `router-v2-confirmation` denial.
- Regression: `TestR25EnforcingV2NoulDenies` in `tests/testdata/internal/app/fix14_test.go` failed before fix and passes after.

### Round 26 (2026-12-26)
- **R26-1 fixed:** `internal/app/router_v2_guards.go` `routeV2Guarded` enforcing post-check now denies every non-selected V2 router outcome, not only `RouterNeedsConfirmation`. `so-noul` keeps pass/steer, `RouterNeedsConfirmation` keeps `router-v2-confirmation`, and `RouterNoDecision` denies with `router-v2-no_decision`.
- Regression: `TestR26EnforcingV2NoDecisionDenies` in `tests/testdata/internal/app/fix14_test.go` failed before fix and passes after; full verify PASS 9/10 EXIT=0.

### Round 27 (2026-12-26)
- **R27-1 fixed:** `internal/app/router_v2_guards.go` `routeV2Guarded` now routes shadow-mode scope, scope-config, and input-cap guard failures through `routerV2ShadowGuard`, which records the shadow no-decision and returns `(routeResult{}, false)` instead of `routerV2GuardResult`; meter observation is skipped in shadow mode.
- Regression: `TestR27ShadowGuardFailureDoesNotAlterV1` in `tests/testdata/internal/app/fix14_test.go` failed before fix and passes after; full verify PASS 9/10 EXIT=0.
### Round 28 (2026-12-27)
- **R28-1 fixed:** `internal/app/route.go` `soStateFromEnvelope` now applies `soBoundField` (`scrubUntrustedField`) to `Permissions`, `Scope`, and `ScopeHash` as well as the existing free-text fields, closing the SO secret-scrub bypass.
- **R28-2 fixed:** `soBoundField` now composes `minimizePII(scrubUntrustedField(v))` so `Request`, `Criteria`, `Evidence`, `Permissions`, and all other projected free-text fields are PII-minimized before the external SO call.
- Regressions: `TestR28SOProjectionScrubsSecrets` and `TestR28SOProjectionMinimizesPII` in `tests/testdata/internal/app/fix14_test.go`; full `go test ./internal/app -count=1` and `bash scripts/verify.sh` PASS 9/10 EXIT=0.
