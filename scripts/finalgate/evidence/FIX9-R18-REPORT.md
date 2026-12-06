# FIX9 R18 report

A fresh post-R17 audit found the release-gate claim list quoting a stale number: the K12 acceptance claim said `app test functions: 813` while the tree, `K12.txt` and `FINALGATE-R9.txt` all record 816.

## Finding and verification

`scripts/finalgate/main.go:49` (K12) quoted the count `scripts/verify.sh` prints at stage 4:

```
'app test functions: 813'
```

Evidence:

- `grep -R -h '^func Test' internal/app --include='*_test.go' | wc -l` → `816`.
- `scripts/finalgate/evidence/K12.txt:13` → `app test functions: 816`; `scripts/finalgate/evidence/FINALGATE-R9.txt:5` → `app test functions: 816`.
- `scripts/releasegate/main.go:189-194` recomputes the `CLAIMTEXT` fingerprint from the current claim text, so the stale claim was self-consistent and `TestShippedEvidenceSatisfiesGate` still passed.
- No test compared the claim text with the live count, so the drift was silent.

System One gate (`/tmp/r18_k12_gate.json`): `fix` = `go`, confidence `0.8963090667004403`.

## Fix

- `scripts/finalgate/main.go:49`: `813` → `816` (word diff is exactly `-813',` / `+816',`).
- `scripts/finalgate/evidence/FINALGATE-R9.txt:4`: `CLAIMTEXT` recomputed from the fixed claim list as `49ddb0bdfe4f496fca75c695380bda62b8830ed769054baa01c170f5a65fd078` (the previous value `9cbfaff5208cf527e2b74901340148e1ecbcbb7a6ff8bfa3f004b593dd019e95` was reproduced from the pre-fix file first, so the recomputation is proven to use the same algorithm as `claimTextFingerprint`).
- `scripts/finalgate/main_test.go`: new `TestK12ClaimQuotesLiveTestCount` pins the K12 claim text and `K12.txt` to the live count of `func Test` in `internal/app/*_test.go`.

## Verification

- `CGO_ENABLED=0 go test ./scripts/finalgate ./scripts/releasegate -count=1` → `ok walsy-system1/scripts/finalgate 1.009s`, `ok walsy-system1/scripts/releasegate 0.834s`.
- Mutation check of the new pin: `816` → `817` in the claim makes it fail with `main_test.go:151: K12 claim does not quote "app test functions: 816"`; restored file passes (`ok 0.348s`).
- `gofmt -l ./scripts` → empty.

Scripts and evidence only: no shipped binary, digest or `K12.txt` marker changed, so `walsy-system1.digest.json` and the linux fixture stay as pinned in R17.

## Second pass: two security findings from the gate/security audit

Both gated with System One (`/tmp/r18_sec_gate.json`) and both applied.

1. **Key file read without the hardened reader** — `scripts/finalgate/main.go:77`. `key()` read `~/.walsy-system1/keys/f0c1452bcf623bb1` with `os.ReadFile` and forwarded its first line as `x-api-key`, so a planted symlink or a loose-mode file turned arbitrary local bytes into a credential sent to the endpoint. The repo already has the hardened reader and the sibling script already uses it (`app.ReadStateFile`, `internal/app/state.go:170`; `scripts/releasegate/main.go:650-662`). Gate: `go`, confidence `0.976261757907321`. Fix: `os.ReadFile` → `app.ReadStateFile`; new `TestGapScriptKeyRejectsUnsafeFile` in `scripts/finalgate/gaps_test.go` pins that a 0644 file and a symlink both yield an empty key. Mutation check: reverting to `os.ReadFile` fails with `gaps_test.go:157: key from 0644 file = "loose-key", want empty` and `gaps_test.go:166: key from symlink = "##", want empty`; restored file passes.

2. **Predictable temp file in stage 5** — `scripts/verify.sh:69`. The lrecon report was written to `${TMPDIR:-/tmp}/walsy_verify_lrecon.json`; a pre-created symlink could capture the write and a raced report could make `recondigest` accept tampered evidence. Gate: `go`, confidence `0.9135919281531151`. Fix: `mktemp "${TMPDIR:-/tmp}/walsy_verify_lrecon.XXXXXX"` plus `rm -f "$RECON"` after `recondigest` consumed it; the `trap 'echo "EXIT=$?"' EXIT` line the release gate re-checks is untouched.

`CGO_ENABLED=0 go test ./scripts/finalgate ./scripts/releasegate -count=1` → `ok`; `gofmt -l ./scripts` → empty.

## Gated low, left alone

`GET /api/logs` (`internal/app/dashboard.go:692-702`) reads the whole audit file through `auditLogRows()` (`internal/app/logs.go:219-261`) instead of `auditLogRowsTail`. System One gate (`/tmp/r18_logs_gate.json`): `skip`, confidence `0.8520732503496387`. The read is bounded by `routerAuditMaxBytes = 8 << 20` with rotation in `internal/app/router_policy.go:20,570-590`, holds no `stateMu` (GETs do not lock), is loopback-only, and the UI uses `/ui/logs`, which is already tail-limited (`internal/app/logs.go:415`).

## Skipped / not verified

- Stage 9 release path stays opt-in (`WALSY_VERIFY_RELEASE=1`, approval metadata, provider key).
- Browser click-through unavailable (`relay answered 401: Missing or invalid browse relay token`).
- One audit subagent was instructed to stay read-only yet the tree showed edits to `scripts/finalgate/main.go` beyond the main agent's own; it reports it made none. Both edits in the tree (`813` → `816` and `os.ReadFile` → `app.ReadStateFile`) are exactly the fixes gated above, re-derived and re-verified by the main agent, so the provenance question does not change the content.
