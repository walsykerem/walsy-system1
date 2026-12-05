# FIX9 R16 report

Post-R15 fresh grepika+LSP auditor `ses_db85ce02dffeHU8m653uMqkKwi` reported one MEDIUM at HEAD `f033e15`.

## Finding and verification

`scripts/releasegate/main.go:369` (old code):

```go
if strings.Contains(body, line.marker) && line.re.FindStringSubmatch(body) == nil {
	return fmt.Errorf("evidence %s has malformed %s line", rel, strings.TrimSuffix(line.marker, ":"))
}
```

The regexes at `scripts/releasegate/main.go:275-276` are multiline anchored exact-line patterns. `FindStringSubmatch(body)` returns on the first matching line, so a malformed marker line with trailing text is ignored when another valid line for the same marker exists. This contradicts the stated intent at `main.go:360-361` that an unparsable line must fail closed.

System One gate (`/tmp/systemone_r15_medium_gate.json`): severity `medium`, confidence `0.9106724371167441` (medium probability `0.9404482914111629`); `fix` `go`, confidence `0.9660400155253634` (go probability `0.9830200077626816`).

agent-lsp `blast_radius` covered `scripts/releasegate/main.go` and `scripts/releasegate/main_test.go`; `checkEvidence` / `freshEvidence` have only in-package callers and tests. `get_diagnostics` on the changed file is empty.

## Fix

`freshEvidence` now iterates every line for each marker:

- any line containing the marker that does not match the anchored regex fails with `malformed <marker> line`;
- more than one marker line fails with `evidence <path> has <n> <marker> lines, want one`;
- absent markers keep the existing fixture-only behavior.

Added `TestFinalgateEvidenceRejectsDuplicateFreshnessLines` in `scripts/releasegate/main_test.go`, which appends `app test functions: 0 (old)` to a valid evidence file and requires `checkEvidence` to reject it.

## Verification

- `gofmt -w` on both changed Go files; `git diff --check` clean.
- `go test ./scripts/releasegate -count=1 -run 'TestFinalgateEvidenceRejects' -v`: PASS (existing malformed-marker test and new duplicate-marker test).
- `CGO_ENABLED=0 go vet ./scripts/releasegate` PASS; `CGO_ENABLED=0 go test ./... -count=1` PASS (`internal/app` 293.562s, `scripts` 190.489s, `scripts/asciiscan` 2.618s, `scripts/finalgate` 0.861s, `scripts/recondigest` 3.063s, `scripts/relay56` 10.894s, `scripts/releasegate` 4.017s).

No shipped binary or evidence digest changed: test script and test file only.

## Skipped / not verified

- Adversarial duplicate-marker bypass was proven by a regression test, not by executing a full release run.
- GitHub Actions stage 9, browser click-through, and live CI workflows remain opt-in/unavailable.
