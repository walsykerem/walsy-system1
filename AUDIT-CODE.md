# Code audit

Scope: production files under `cmd/`, `internal/`, and `scripts/`, excluding `*_test.go` and `testdata`. Report only. No code file changed. Main repo untouched.

## 1. `cmd/walsy-system1/main.go`

Verdict: KEEP.

Evidence: `cmd/walsy-system1/main.go:8` only calls `app.Main()`, so the binary entry point carries no independent policy or state.

Improvement: none.

## 2. `internal/app/main.go`, `bootstrap.go`, `preflight.go`

Verdict: KEEP.

Evidence: `internal/app/main.go:33-74` bounds each stdio session with idle deadlines and keeps advisory gating fail-open only outside enforcing mode.

Improvement: none.

## 3. `internal/app/gate.go`

Verdict: IMPROVE.

Evidence: `internal/app/gate.go:398-416` adds SO probes from raw state substrings such as `m1` and `complete`, while `README.md:103` states that nothing is inferred from raw content.

Improvement: derive those probes from typed state fields or remove the substring rule.

## 4. `internal/app/gate.go`, `decision_bridge.go`, `transport_http.go`

Verdict: IMPROVE.

Evidence: `internal/app/gate.go:639` builds the SO request context from `context.Background()`, so the cancel at `internal/app/transport_http.go:453` cannot reach the POST that `internal/app/transport_http.go:437-438` claims to bound.

Improvement: thread the request context through `askSOQ` and `askSOQOnce` into `http.NewRequestWithContext`.

## 5. `internal/app/write_guard.go`, `diff_guard.go`, `destructive_approval.go`, `verify.go`, `attempt_guard.go`

Verdict: KEEP.

Evidence: `internal/app/write_guard.go:244` rechecks the exact canonical target after a read license, and `internal/app/destructive_approval.go:102-105` rejects non-finite confidence before destructive approval.

Improvement: none.

## 6. `internal/app/receipt.go`, `router_policy.go`, `provenance.go`, `logs.go`

Verdict: IMPROVE.

Evidence: `internal/app/receipt.go:135` takes a blocking `flock` in a decision path that `internal/app/decision_bridge.go:1344` calls, while `internal/app/router_policy.go:22-62` already bounds the same lock class with a 500 ms deadline.

Improvement: replace `lockFileExclusive` in `withReceiptLock` with the bounded try-lock loop used by `routerAudit`.

## 7. `internal/app/dashboard.go`, `state.go`, `provider.go`, `build.go`

Verdict: IMPROVE.

Evidence: `internal/app/dashboard.go:671` rejects confidence below 0.8 or above 1 but admits NaN from any internal `soAnswer`, while `internal/app/gate.go:926` uses an explicit NaN and Inf guard.

Improvement: change the range check to `!(a.Confidence >= 0.8 && a.Confidence <= 1)`.

## 8. `internal/app/cache.go`, `decision_bridge.go`, `route.go`, `flight.go`, `so_decode.go`, `textnorm.go`

Verdict: KEEP.

Evidence: `internal/app/cache.go:263-275` rejects non-finite confidence and weak margins before cache storage, and `internal/app/decision_bridge.go:324-352` binds the cache key to model, rubric, policy, prompt set, and capability config.

Improvement: none.

## 9. `internal/app/final_audit.go`, `steer.go`, `todo_ledger.go`, `item_select.go`

Verdict: KEEP.

Evidence: `internal/app/final_audit.go:36-91` fails closed for unreadable state and requires evidence plus a clean denial scan in `internal/app/final_audit.go:98-110` before risk coverage counts.

Improvement: none.

## 10. `scripts/finalgate/main.go`, `scripts/releasegate/main.go`

Verdict: IMPROVE.

Evidence: `scripts/finalgate/main.go:467` and `scripts/releasegate/main.go:602` use `< 0` or `> 1` style range checks that admit NaN confidence from any direct `soAnswer` caller.

Improvement: use `!(conf >= min && conf <= 1)` in both gates.

## 11. `scripts/verifykit`, `scripts/verify.sh`, shell release scripts

Verdict: KEEP.

Evidence: `scripts/verifykit/claim.go:27-40` fails closed on malformed claim lines, and `scripts/verify.sh:22-24` removes stale binaries before the staged verification run.

Improvement: none.

## Counts

KEEP: 6 sections (1, 2, 5, 8, 9, 11).

IMPROVE: 5 sections (3, 4, 6, 7, 10).

Total: 11 sections.

## Verification limits

No build or test command ran. No artifact was executed. Findings come from source reads and read-only shell checks in the tmp clone.
