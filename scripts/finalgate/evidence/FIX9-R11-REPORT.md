# FIX9 R11 round report

Scope: fresh end-to-end re-scan of `fix9` after R10. MEDIUM and above are
blocking; LOW is non-blocking. Source reads during agent rounds used grepika MCP
only; shell was used for tests and commands.

## Findings and fixes

- K21 citation drift: claim text cited `internal/app/transport_unix.go:213`,
  which names no identifier from the claim. Citations moved to
  `internal/app/transport_unix.go:203-206` and `:211-216`; `CLAIMTEXT`
  recomputed. Already landed in commit `5cc3a94`.
- Linux CI fixture drift: pinned fixture did not match the authoritative CI
  artifact from run `47523004097`. Re-pinned sha
  `a17091ce1bea71171f67524da649cfb0ef9526d498eab72fc846f12d2c542303`, size
  `14553205`, gitoid `gitoid:blob:sha1:c5c10335872fba5021b2d1a33168b117ede7a6f0`.
  Already landed in commit `79eb806`; follow-up CI `47525589514` green.
- HIGH bridge race: inner `case <-stopWriting: return` arms in
  `internal/app/decision_bridge.go` could drop buffered `clientReplies`
  refusals. Removed both arms; `clientReplies` is buffered 64 and
  `serverLoop` completes before `close(stopWriting)`.
- Advisory teardown dropped queued frames: `advStop` returned immediately and
  skipped buffered advisory work. The worker now drains `advCh` on `advStop`
  with a non-blocking `default: return`, while teardown closes `abandon` first
  so upstream EOF still returns.
- R5 transport test expectation wrong: `TestSimR5DialFailureDrainShortDeadline`
  expected 65 admitted dials. Now asserts 64 slots, no 65th within 100ms, and
  that a client `CloseWrite()` frees one slot.
- Q3 report drift: `docs/RAPOR.md` labelled `aes_sbox` at `0x8c54a0`; the
  current binary places it at `0x8c94a0`. Corrected.
- Digest drift after source fixes: rebuilt `walsy-system1` is sha
  `2f5982da21ef58e1443ba07a664edbc8bb6da38e119d0ffa0328146c1c12c3b1`, size
  `14034674`, gitoid `gitoid:blob:sha1:14da9dacfa51341f20cb69278f776a268523396b`,
  `pclntab:11352`. Regenerated `walsy-system1.digest.json`, `docs/VERIFY.md:30`,
  `scripts/relay56/TRANSCRIPT.txt`, K13 in `scripts/finalgate/main.go`, and
  `CLAIMTEXT=81e7aab5606f1b7e90d633feb871df77c4a378232ff5a2219c78829cb3045baf`
  in `scripts/finalgate/evidence/FINALGATE-R9.txt`. Fingerprint computation used
  Go `strconv.Unquote`; Python `unicode_escape` produced wrong values.
- Two timing flakes in the full race suite, unrelated to production logic:
  `TestSimFA3AdvisoryDefaultAndPostFlush` closed the HTTP response body before
  the advisory goroutine started, cancelling the server request context; the
  test now holds the body until its assertions finish.
  `TestFix405ComboTimeoutFailsOver` used an 80ms slow server and 5ms probe
  timeout, which collapsed under race load; now 300ms/50ms with the same
  timeout-failover assertion. Both passed 20/20 under `-race` after the fix.

## Evidence

- Targeted race check for bridge, transport, guard, and digest tests:
  `ok walsy-system1/internal/app 12.528s`.
- Flaky-test stabilization check:
  `ok walsy-system1/internal/app 10.298s` for 20 race repetitions of
  `TestFix405ComboTimeoutFailsOver` and
  `TestSimFA3AdvisoryDefaultAndPostFlush`.
- `scripts/finalgate/evidence/K12.txt` is the authentic regenerated
  `bash scripts/verify.sh` transcript for this tree: `app test functions: 813`,
  `lrecon digest: 2f5982da21ef58e1443ba07a664edbc8bb6da38e119d0ffa0328146c1c12c3b1`,
  digest matches manifest, `ascii clean: 280 files`, stage 9 `SKIP 9/10`,
  stage 10 `PASS 9/10, skipped: 9`, `EXIT=0`. Capture used a staging
  file before copying into evidence; direct redirection is impossible because
  releasegate reads that file mid-run.
- `git diff --check` and `gofmt` on touched Go files are clean.

## Gate status

System One was unavailable throughout R11: correct shape
`{model:"clef",state:...,questions:{go:{type:"choice",criteria:{...}}}}`
returned `curl: (28) Operation timed out after 12006 milliseconds with 0 bytes
received`, HTTP 000. Earlier malformed-body attempts returned HTTP 422/400 and
were corrected. No System One approval verdict exists; this round is
fallback-only under the AGENTS.md timeout rule. Final verdict remains blocked
until System One approval or explicit acceptance of fallback-only status.

## Required follow-up

Two consecutive fresh grepika rounds (R12 and R13) must both be fully clean
before any final verdict or push.
