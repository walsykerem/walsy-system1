# E2E audit rounds (grepika + System One gated)

Goal: the whole flow from the agent's request to a delivered decision, from start
to finish, is optimal in every sense: correct, cheap, no dead weight, and covered
end to end. Only MEDIUM and higher defects are carried. Clear dead weight is
recorded as YAGNI and removed only when it is inside the fix's own blast radius.

Recorded per round: the lanes, every finding with its severity and evidence, what
was fixed, what was rejected and why, and the verification command that proves it.

Severity bar for carrying a finding forward:

- critical: wrong decision, data loss, secret exposure, or a gate that passes while broken.
- high: a real end-to-end path broken or a claim that is false in the shipped tree.
- medium: a real defect on a narrower path, an e2e assertion that cannot fail, or a repeated manual step that should be structural.
- YAGNI: dead branch, duplicate logic, unused knob. Recorded, not chased on its own.

A round closes when no MEDIUM or higher finding is left open. Two consecutive
clean rounds end the audit.

## Protocol

0. Focus (rounds 8+): E2E behavior first, including manual invocation of a tool or
   route, automatic self-inclusion (registration, discovery, catalog, receipts,
   state) without a manual step, and the smart router end to end. A fix needs an
   E2E assertion at the real entry point where feasible, not only a helper test.
1. System One gate before work and before each fan-out (`choice {go,no}` over the
   round's state). Below 0.8 confidence is no verdict; fall back to normal reasoning
   and say so.
2. Disjoint lane per subagent, read-only audit, self-contained prompt with the file
   list and the severity bar. Children never fan out further.
3. Main keeps judgment: re-read every cited line, drop the noise, keep the real ones.
4. Fix wave in the main tree, one focused test per fix that fails without it.
5. Verify: `go build ./...`, `go vet ./...`, targeted tests, then the whole
   `go test ./internal/app` suite. `gofmt -l internal/app scripts` clean.
6. Anti-shirk gate before declaring a round done.

## Round 1

Lanes: A HTTP/MCP transport and its e2e coverage; B routing/decision pipeline;
C dashboard/build/CLI/operator path; D release evidence, CI and docs.

System One dispatch gate: `go`, confidence 0.977.

Lane dispatch failed on subagent provider concurrency limits in this session, so
the round ran inline in the main thread against the same four surfaces. The lane
split stands as the coverage map; the fan-out is what changed.

### Findings and outcomes

- **R1-1 high, fixed.** Evidence was red on a clean tree. `K12.txt` recorded
  `app test functions: 956`, `ascii clean: 232 files` and
  `inputs sha256: 4f80…`, while the tree has 1064, 256 and `7492…`. This made
  `go test ./scripts/finalgate` fail `TestK12ClaimQuotesLiveTestCount` and
  `go test ./scripts/releasegate` fail `TestShippedEvidencePresentAndCurrent`.
- **R1-2 high, fixed.** `scripts/finalgate/evidence/FINALGATE-CURRENT.txt` carried
  a `cited sha256` that no longer matched the tree, so `evidencecheck` reported
  `STALE PIN` even after R1-1. Re-ran `go run ./scripts/finalgate` and replaced
  the file with the fresh transcript. `CLAIMTEXT` and every claim score are the
  ones the gate itself produced; no score was hand-edited.
- **R1-3 high, open, structural.** The evidence chain cannot regenerate itself.
  Two independent cycles make it self-referential:
  1. `scripts/verify.sh` stage 8 runs `scripts/evidence-refresh.sh`, which fails
     when `K12.txt` is stale against the tree. A stale transcript therefore makes
     every fresh `verify.sh` exit 1, so the only transcript a run can emit is one
     the run refuses to accept.
  2. `K12.txt` is itself one of the files `verifykit.CitedDigest` hashes for
     `FINALGATE-CURRENT.txt`. Editing `K12.txt` invalidates the recorded
     `cited sha256`, and re-running finalgate changes `K12.txt`'s stage-8
     fingerprint line, which invalidates `FINALGATE-CURRENT.txt` again.

  Landed order that does work, both cycles broken by hand once: write the live
  `app test functions`, `ascii clean` and `inputs sha256` facts into `K12.txt`,
  write the live `evidence pins` fingerprint line into it, then re-run
  `go run ./scripts/finalgate > scripts/finalgate/evidence/FINALGATE-CURRENT.txt`
  last. Any future tree change repeats that manual sequence.

  Closing it needs two structural changes, neither of which is inside this fix's
  blast radius: lift the K12 freshness check out of stage 8 into its own command,
  and exclude `K12.txt` from the cited digest (or record the digest over claim
  citations only, not over evidence files).
- **R1-4 medium, fixed (in tree before this round closed).** A state *read* failure
  was reported to the operator as `STATE WRITE FAILED`, which points the wrong way
  for a retry. `internal/app/dashboard.go` and `internal/app/ui.go` now answer
  `STATE UNAVAILABLE` for the combo/registry read path. Three e2e assertions in
  `tests/testdata/internal/app/e2e_ui_routes_test.go` were updated to the new
  text; each still fails if the write is performed anyway, which is the property
  the rows exist to prove.
- **R1-5 medium, fixed (in tree before this round closed).** `docs/IMPROVEMENT_MAP.md`
  cited `readBoundedRegular` at line 446, the tree has it at 453. The docfact test
  now pins 453 and fails on the old number.
- **R1-6 high, fixed.** `walsy-system1.digest.json` pinned a binary identity that no
  build of this tree produces. A deterministic rebuild gives `3a457f68…` / size
  15099362, while the manifest still recorded `af4c5a5e…` / 14747522 and HEAD's own
  build gave yet another hash. `TestA01DigestGitoidMatchesBinary` failed on it.
  Regenerated the manifest with `go run ./scripts/recondigest --manifest
  walsy-system1.digest.json`, rebuilt `walsy-system1`, and updated every citation
  of the old digest (`scripts/finalgate/main.go`, `docs/VERIFY.md`,
  `scripts/relay56/TRANSCRIPT.txt`).

### Verification

- `go build ./...`, `go vet ./...`, `gofmt -l internal/app scripts`: clean.
- `go test ./internal/app`: pass, 135s.
- `go test -race -run 'Transport|Dashboard|HTTP|Unix' ./internal/app`: pass, 33s.
- `go run ./scripts/verifykit/cmd/evidencecheck`: `evidence pins: OK (24 claims,
  fingerprint e9804c91…)`.
- `go run ./scripts/finalgate`: `VERDICT COMPLETE 24/24`, aggregate 0.8588, min
  0.8079, open 0.
- `go test ./scripts/finalgate ./scripts/releasegate ./scripts/verifykit/...`: pass.
- `./scripts/verify.sh`: `PASS 9/10, skipped:  9`, `EXIT=0`; `K12.txt` pinned from
  that passing transcript.

## Round 16

Focus: manual router CLI and route-test invocation, automatic tool/route inclusion, smart-router decision/cache/health/policy paths, dashboard/proxy auth and state mutation, and E2E evidence drift.

Coverage map: `grepika` indexed 358 files and searched manual invocation, self-inclusion, combo health, router post-check/cache, and dashboard origin auth. The embedding map embedded 328 production Go chunks with `qwen/qwen3-embedding-8b` (256 dims) and reranked the top 20 per query with `qwen/qwen3-vl-reranker-8b`. `agent-lsp` reported no diagnostics for changed files. Candidate R16-1 bridge-cache suspicion was rejected after a live regression probe passed: V2-handled decisions are not stored by the V1 bridge cache.

System One gate: `go`, confidence 0.9766.

### Findings and outcomes

- **R16-CLI-REPLAY medium, fixed.** `walsy-router --replay` filtered away confirmation-risk candidates and called `ReplayRouterDecision` on that reduced set, so a high-risk-only input returned `no_decision` instead of `needs_confirmation`. It also recorded the filtered set's snapshot hash instead of the input snapshot. `internal/app/router_v2_cli.go` now preserves the original snapshot and manifest hashes on replay and falls back to `ConfirmationCandidatesWithSignals` when replay does not select. `TestR16RouterCLIReplayConfirmationAndSnapshot` in `tests/testdata/internal/app/router_v2_cli_test.go` failed before the fix and passes after it.
- No other confirmed above-LOW finding.

### Verification

- `gofmt -l internal/app scripts` clean.
- Targeted CLI/route-test/router tests pass.
- `go build ./...`, `go vet ./...`, and full `go test ./internal/app -count=1` pass (159.282s); details in `docs/ABOVE_LOW_SOLUTIONS.md` Round 16.

### Round 17
- Confirmed medium finding R17-POSTCHECK-ENVELOPE at real HTTP decision bridge path; fixed server-built envelope retention for post-check escalation.
- Regression test `TestR17PostCheckUsesDerivedRequestSignals` failed before fix, passes after.
- System One finding gate choice=`go` confidence=`0.9539`, fix=`yes` confidence=`0.8975`.
- Full `go test ./internal/app -count=1` pass (157.598s).

### Round 18
- Confirmed high finding R18-V2-SYSTEM1-DECIDE at real stdio MCP tools server path: `system1_decide` returned model-unavailable error under `WALSY_ROUTER_V2=on` with valid scope config because V2 candidate routing replaced the local item label question.
- Fixed V2 bypass for local item-question tool calls through decision bridge and route budget; retained one SO POST and frame-level receipt.
- Regression `TestR18System1DecideWorksWithRouterV2` failed before fix, passes after.
- Manual invocation covered by new stdio tools-server regression; automatic self-inclusion and smart router covered by full verify (V2 runtime/guard/CLI tests plus policy/receipt tests). Full `go test ./internal/app -count=1`, `go test ./scripts/... -count=1`, `bash scripts/verify.sh` PASS 9/10 EXIT=0, and evidencecheck pass; details in `docs/ABOVE_LOW_SOLUTIONS.md` Round 18. System One finding gate fix=yes 0.9692; coverage yes 0.9714; stop go 0.9571; final-report complete 0.9533.
### Round 19
- Confirmed high finding R19-ROUTETEST-SO at `/api/router/v2/route-test` live-SO path: manual `call_so=true` selection dropped derived signals/permissions and post-SO local override discarded live confirmation advice.
- Fixed by routing manual live-SO selection through production `routeV2Select` and preserving live SO confirmation.
- Regression `TestR19RouteTestLiveSOUsesProductionSelection` failed before fix and passes after.
- Manual invocation, automatic self-inclusion and smart-router coverage reverified through full `go test ./internal/app -count=1` and `bash scripts/verify.sh` PASS 9/10 EXIT=0; System One coverage complete 0.8624 and final-report complete 0.9438.

### Round 20
- Confirmed high finding R20-MANUAL-SIGNALS: manual `walsy-router` and dashboard route-test trusted only explicit request `signals`, bypassing deterministic signal derivation from state text and allowing restricted candidates.
- Fixed with `mergeRouterInputSignals` deriving state signals, unioning explicit flags and preserving explicit complexity across CLI and route-test filters, confirmations and live SO.
- Regression `TestR20RouteTestDerivesSignalsFromState` passes; full `go test ./internal/app -count=1` passes.
- System One coverage complete 0.922; final-report complete 0.942.
### Round 21
- Manual live E2E probe with active MCP `system1_status`, `system1_decide`, `system1_audit`, dashboard `/api/health`, `/api/providers`, `/api/keytest`, `/api/combo/run`, `/api/router/v2/route-test` (replay and enforcing live-SO refusal).
- Confirmed high finding R21-SO-BEARER: real SO provider call path sent only `x-api-key`; Nace Drex (and Bearer-auth providers) passed keytest/combo via both headers but failed decision calls. Fixed `soAskCandidateWith` to send both `x-api-key` and `Authorization: Bearer` for non-loopback candidates.
- Regression `TestR21SOProviderSendsBearerAuth` in `tests/testdata/internal/app/fix14_test.go` failed before fix (`Authorization = ""`) and passes after.
- Local Nace model config also corrected from stale `nace-ai/drex-v2.0` to `drex-max-v2`; provider health remains observable from dashboard.

### Round 22
- Confirmed high finding R22-MCP-PROXY-ALLOWLIST: HTTP MCP proxy checked matched upstream host/auth but not the matched server's `AllowedTools`; enforcing gate judged tool name across all servers, so a tool allowed only on another server was forwarded to the wrong upstream.
- Fixed by enforcing per-upstream tool allowlist in `proxyHTTP` before contacting upstream; regression `TestR22ProxyHTTPMCPToolAllowlistPerUpstream` failed before fix and passes after.
- Confirmed medium finding R22-SO-ECHO-FIELDS: Nace Drex returned valid System One bodies with `evaluation_time_ms` and `request_id` metadata, rejected by strict allowlists in combo probe and gate ask, so combo marked the provider failed and gate calls degraded.
- Fixed by adding both fields to the strict allowlists in `internal/app/combo.go` and `internal/app/gate.go`; regression `TestR22SOProviderEchoFieldsAccepted` failed before fix and passes after.
- System One finding gate `yes` confidence `0.91`.
### Round 23
- Logs showed repeated OpenCode MCP failures `another walsy-system1 MCP process is running (pid ...)` for other workspaces while one owner lived; root cause `claimMCPInstance` fatal path in `internal/app/main.go` global singleton.
- Fixed by treating live owner as non-fatal: later tools processes serve stdio without dashboard or log clearing; first owner keeps claim, dashboard and cleanup. Real-binary E2E covers second process reply, unchanged audit and claim, no dashboard, follower surviving owner exit, and later owner clearing logs.
- System One gates: finding fix `go` 0.9323; coverage `covered` 0.8688; final-report `complete` 0.8553; stop `go` 0.9285.
### Round 24
- Confirmed medium finding R24-1: HTTP MCP proxy `DELETE` ended only local session pin and returned `200`, never sending `DELETE` upstream; upstream session survived client termination.
- Fixed `mcpHTTPHandlerUpstream` DELETE path to forward upstream `DELETE` with policy/auth and session/protocol headers, map policy denial to `403`, upstream failure to `502`, and end local pin only after upstream succeeds.
- Regression `TestHTTPDeleteEndsSession` now asserts upstream received `DELETE` with matching `Mcp-Session-Id`; full `go test ./internal/app -count=1` and verify pass.
- System One gates: finding fix `go` 0.9609; coverage `covered` 0.9499; stop `go` 0.8521; final-report re-gated after commit/push.
### Round 25
- Confirmed high finding R25-1: enforcing mode with V2 enabled forwarded a `tools/call` unjudged after the V2 router choice probe returned an explicit `noul` no-answer, because the enforcing post-check only refused `confirmation_required`.
- Fixed `routeV2Guarded` to refuse every enforcing-mode `RouterNeedsConfirmation`, preserving the `so-noul` reason/steer and the existing `router-v2-confirmation` refusal.
- Regression `TestR25EnforcingV2NoulDenies` failed before fix (`blocked=false`) and passes after.
### Round 26
- Confirmed high finding R26-1: enforcing V2 enabled forwarded `initialize` and `tools/call` unjudged when `router_v2` returned `RouterNoDecision` after policy content filter (content signal `pii`); audit logged `router_v2 no_decision`, no SO call occurred, upstream returned `UPSTREAM_EXECUTED`.
- Fixed `routeV2Guarded` enforcing post-check to deny every non-selected V2 outcome, preserving `so-noul` pass/steer and `router-v2-confirmation`, with default `router-v2-<status>` denial.
- Regression `TestR26EnforcingV2NoDecisionDenies` failed before fix and passes after; full `bash scripts/verify.sh` PASS 9/10 EXIT=0, `go test ./internal/app -count=1` and `go test ./scripts/... -count=1` pass.
- System One gates: finding fix `go` 0.9673; coverage `complete` 0.8744; stop `go` 0.9595; final-report `complete` 0.9477.
### Round 27
- Confirmed medium finding R27-1: shadow rollout guard failures in `routeV2Guarded` returned `handled=true` before reaching the shadow branch; with `WALSY_ROUTER_V2=on` and policy rollout `shadow`, missing `router-v2-scopes.json` or oversized input skipped V1 in advisory mode and denied the request in enforcing mode (`router-v2-scope_config`), violating shadow observation-only semantics.
- Fixed by recording a shadow `RouterNoDecision` and falling through to V1 for shadow guard failures, skipping `routerLocalMeter` observation in shadow mode.
- Regression `TestR27ShadowGuardFailureDoesNotAlterV1` failed before fix (`blocked=true`, SO calls 0) and passes after (`blocked=false`, V1 SO consulted); full `bash scripts/verify.sh` PASS 9/10 EXIT=0, `go test -race ./...` pass, `go test ./internal/app -count=1` and `go test ./scripts/... -count=1` pass.
- System One gates: finding fix `go` 0.9574; coverage `covered` 0.9273; stop `go` 0.9519; final-report `complete` 0.9281.
### Round 28
- Confirmed high finding R28-1: `soStateFromEnvelope` passed caller-controlled `permissions`, `scope`, and `scopeHash` to external SO unscrubbed, leaking credential-shaped strings past the secret-scrubbing boundary; fixed with `soBoundField` using `scrubUntrustedField`.
- Confirmed high finding R28-2: PII minimization only covered `state`; `request`, `criteria`, `evidence`, and `permissions` reached external SO with card, phone, and email intact; fixed `soBoundField` to run `minimizePII(scrubUntrustedField(v))` on all projected free-text fields.
- Regressions `TestR28SOProjectionScrubsSecrets` and `TestR28SOProjectionMinimizesPII` in `tests/testdata/internal/app/fix14_test.go` fail before fix and pass after; full `bash scripts/verify.sh` PASS 9/10 EXIT=0, full `go test ./internal/app -count=1` and `go test ./scripts/... -count=1` pass.
