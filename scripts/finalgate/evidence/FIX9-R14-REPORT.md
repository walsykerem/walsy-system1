# fix9 R14 — failed-endpoint health and freshness fail-closed

Round trigger: fresh grepika + agent-lSP auditor at HEAD `6fbf804` reported two MEDIUM findings. Runtime and gate/security auditors in the same round returned `NO FINDINGS ABOVE LOW`; the repo-inventory auditor's finalgate excerpt idea was rejected by System One (`no`, confidence `0.8912013639106833`) because `scripts/finalgate/main.go:225-230` records measured unsoundness of model-judged excerpts.

## System One decisions

- Severity score gate: `latency_severity` `0.942008192891138` and `freshness_severity` `0.9583581120223242`, confidence `0.8902367076038372` / `0.8889867885154974`; legend index 1 (MEDIUM) carried probability `0.9268244717358916` / `0.925991192343665`. Both classified MEDIUM and fixed.
- Earlier plain `choice` gates on the same findings scored `0.5241402167776605` / `0.6984449078583632` (< `0.8`) and therefore produced **no verdict**; the score gate supplied the actionable classification.
- Fix gate: `go`, confidence `0.9338280432225918` (`go` probability `0.9669140216112958`).
- Scope-expansion gate for binary rebuild/evidence repin: confidence `0.5599858005082137` (< `0.8`), no System One verdict; normal reasoning applied the repo's R12C precedent.

## Fixes

1. `internal/app/gate.go:103-107,132-150,153-172,701-706,798-806`: added a `bad` flag to the shared endpoint sample. `soRecordEndpoint(url, d, ok)` marks a failed call bad and clears its EWMA instead of recording a fast failure as a cheap success; `soSelectEndpoint` prefers healthy candidates; `soAskCandidate` passes whether the call actually produced a usable answer. `internal/app/sim_fa9_fa10_test.go` now pins the old cheapest-first case with explicit `ok=true` and adds `failed_endpoint_not_selected_first`, which serves a fast HTTP 500 from the first candidate and a valid answer from the second and requires bad=0 / good=1 hits.
2. `scripts/releasegate/main.go:368-381`: `freshEvidence` fails closed when an evidence marker (`app test functions:` or `lrecon digest:`) is present but its anchored regex has no full-line match, closing the trailing-text bypass R13 left open. `scripts/releasegate/main_test.go` adds `TestFinalgateEvidenceRejectsMalformedFreshnessLines` for both markers.

`internal/app` test-function count remains 815 (the new assertion is a subtest inside `TestW29_FA9DeadlineAndEndpoint`).

## Artifacts and evidence

- Rebuilt darwin artifact with `CGO_ENABLED=0 go build -trimpath -buildvcs=false -o walsy-system1 ./cmd/walsy-system1`: sha `64e8e6b19c39ef141e2e151d3ab1e679b3d76c56a4eb8112377d6faecb418480`, size `14034930`, `pclntab:11352`, `lrecon kind: macho`. A second identical build reproduced the same sha. `walsy-system1.digest.json` regenerated from `lrecon --json`.
- Local linux fixture with `GOENV=off CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false`: sha `0da3939ef92bfba8576cb05cc6b27ffe600b41497958d1bda0592735592cbcb5`, size `14554273`, gitoid `gitoid:blob:sha1:9a9f0fa581c689994cc78f26da57cfeec2f955c8`; both fixture digest files and `testdata/ci-linux/RAPOR.md` re-pinned. This is a local reproduction, not a new GitHub Actions run (CI stage 9 remains opt-in/unrun).
- `scripts/finalgate/main.go:50` K13 shipped-binary sha updated; `FINALGATE-R9.txt` and `K12.txt` digest anchors updated; recorded `CLAIMTEXT` recomputed as `debf0fa3456311e14fb85d2b69a3af9e334e914db223484d7b23391e073c8e04` from the current claim list (scores remain from the recorded run).
- `CGO_ENABLED=0 go run ./scripts/relay56`: `RELAY-OK`, timestamp `2026-12-05T18:51:43Z`, temp binary sha `c7a946bfe5eee1b60c65ccc275b15c314ed95c7fdf33dc96ba37ed942ae67366`, shipped sha `64e8e6b19c39ef141e2e151d3ab1e679b3d76c56a4eb8112377d6faecb418480`; transcript saved verbatim.

## Verification

- `gofmt -w` on changed Go files, `git diff --check` — clean.
- `CGO_ENABLED=0 go vet ./internal/app ./scripts/releasegate` — PASS.
- `go test ./internal/app -run 'TestSimFA9|TestW29_FA9' -count=1 -v` — PASS, including the new subtest.
- `go test ./scripts/releasegate -count=1 -run 'TestShippedEvidenceSatisfiesGate|TestFinalgateEvidence|TestFinalgateEvidenceRejectsMalformedFreshnessLines'` — PASS.
- `CGO_ENABLED=0 go test ./... -count=1` — PASS (`internal/app` 208.792s, `scripts` 103.338s, remaining packages 0.7–7.1s).
- agent-lsp `blast_radius` run before edits; `get_diagnostics` on all four changed Go files after re-anchoring the LSP root: `{}` (no errors).

Skipped: GitHub Actions stage 9 (`WALSY_VERIFY_RELEASE`), live browser click-through, race detector in this round. Risk: recorded finalgate scores and K12 transcript remain historical; only their claim fingerprint and digest anchors were re-pinned, as in R12C. A fresh post-R14 clean round is still required.
