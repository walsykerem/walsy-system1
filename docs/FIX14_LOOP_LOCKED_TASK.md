# FIX14 Loop Locked Task

Each round runs one dedicated subagent with this locked task. The main agent verifies, commits and pushes after the round.

## Locked task (all rounds)

Repository: `/Users/keremurhan/walsy-fix14-loop`
Branch: `fix14`
Base rule: work on top of current `origin/fix14`.

1. Map the whole current repository with grepika, embedding/rerank retrieval, agent-lsp and System One hard gates.
2. Hunt for ABOVE-LOW findings only: medium, high or critical bugs, security gaps, trust-boundary failures, data-loss risks, overengineering, missing E2E tests, feature gaps and broken edge cases across the whole system: every feature, backend, frontend, smart router, combo routing, decision/cache, fallback, providers, dashboard, proxy, streaming, receipts and security.
3. Verify every candidate against live code and tests. Use System One choice gate (confidence >= 0.8) before deciding to fix or reject a finding.
4. Fix every confirmed above-LOW finding test-first with minimal code. Add a runnable test that fails before the fix and passes after.
5. If production code changes, update affected evidence, digest and docs as the repository expects.
6. Run gofmt and targeted tests for changed packages. Do not run destructive git commands. Do not commit or push; the main agent verifies, commits and pushes.
7. Do not declare the round complete until System One explicitly confirms with confidence >= 0.8 that the whole repository and every requested surface have been covered, including every feature, grepika E2E coverage, combo, smart router, frontend, backend, providers, dashboard, proxy, cache, decision, fallback, security, feature gaps, bugs, overengineering and missing tests. If System One does not confirm coverage, keep mapping and testing until it does.
8. Before finishing, call System One anti-shirk/final-report gate over the actual work. If it says not complete, fix gaps and re-gate.
9. At the end of every round append a summary to this file in this exact form:

   `Round N: X fix (H high, M medium)`

   Then list each finding with severity, file:line, root cause, fix, test and System One confidence. If the round is clean, write `Round N: 0 fix (0 high, 0 medium)` and list the coverage evidence and System One coverage approval.
10. Main agent waits passively for the background subagent notification. Do not poll, sleep, repeat status messages, or make filler tool calls while a round runs. When the completion notification arrives, verify, summarize, commit+push, gate the next round, and dispatch it.

The loop continues until two consecutive rounds produce no above-LOW findings, each with System One coverage approval.

## Round summaries

Round 1: 4 fix (2 high, 2 medium)
- High: symlinked state root accepted by `routerConfigValue` in `internal/app/router_policy.go`.
- High: `scripts/repin-evidence.sh` used wrong directory and lost evidencecheck exit code.
- Medium: dashboard keytest reported `NO MODEL CONFIGURED` instead of `STATE UNAVAILABLE` on lock failure in `internal/app/dashboard.go`.
- Medium: duplicate router receipt appended for `outbound_response` in `internal/app/decision_bridge.go`.
- Added tests in `tests/testdata/internal/app/e2e_http_test.go` and `tests/testdata/scripts/e2e_gates_test.go`; re-pinned finalgate evidence, digest and docs. Commit `f9b1efa`; `verify.sh` PASS 9/10.

Round 2: 3 fix (3 high, 0 medium)
- High: runtime guardrails used `DefaultRouterPolicy()` instead of `LiveRouterPolicy()` at `internal/app/transport_http.go:537`, `:629` and `internal/app/decision_bridge.go:1548`, `:2142`, so live policy changes for moderation, redaction and prompt injection were ignored. Switched all runtime call sites to `LiveRouterPolicy()`; test `TestHtpGuardrailUsesLivePolicy`.
- High: `internal/app/router_v2_policy.go:445` scanned raw JSON and re-escaped `<`/`>` with HTML escaping; escaped credential keys and special tokens bypassed checks. `guardrailText` now decodes with `SetEscapeHTML(false)` and `PostResponseDecision` scans decoded result at `:618`; tests `TestHtpGuardrailDecodesHTMLSpecialTokens` and `TestPostResponseDecisionDecodesEscapedSecret`.
- High: moderation in `internal/app/router_v2_policy.go:498` asked System One `type: noul` but expected `choice: yes`, so real noul answers always parsed as abstain and moderation never refused. Changed to `type: choice` with yes/no criteria; test `TestGuardrailModerationWithSOChoiceAnswer`.
- Added 4 tests in `tests/testdata/internal/app/router_v2_types_test.go`; re-pinned evidence, digest and docs. `verify.sh` PASS 9/10 (stage 9 skipped pending M1 approval, exit 0). System One confirmation `yes` confidence `0.958`.
