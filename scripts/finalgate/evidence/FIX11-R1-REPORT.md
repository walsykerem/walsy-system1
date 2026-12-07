# fix11 audit report (rounds 1-13)

Date: 2026-12-06. Branch: `fix11`. Baseline: `b3b9ae774408228990f57533c78965c60b16bc9d` (merge of PR141).

## Scope and gates

- Grepika workspace: `/Users/keremurhan/walsy-system1-fix11`; `index({force:true})` -> 358 files, 287 Go, 454995 trigrams, 9.0 MB.
- System One dispatch gate: `8b288c0c-dcd2-44f9-bd9f-f8576545c847`, `dispatch_round1 go 0.9707686597987282`.
- Five read-only auditors: architecture/grepika, security/CWE, runtime/e2e, static algorithm, docs/evidence.
- Constraints held: no commit/push/install, no key print/persist, live `127.0.0.1:8787` GET-only, throwaway instances only on `8790-8799`, no release/merge/tag/deploy.

## Findings above LOW (all MEDIUM, all fixed)

1. **False checked-in-artifact claim + missing threat model** (CWE-345/A08). `SECURITY.md:35-36`, `docs/VERIFY.md:30` described `walsy-system1` as checked in, but `git ls-tree -r --name-only HEAD` has no such path and `.gitignore:1` ignores it. `SECURITY.md`, `docs/RAPOR.md`, `docs/VERIFY.md` now say "locally built artifact / binary not in git" and add adversary model, trust boundaries and STRIDE/OWASP/CWE mapping.
2. **Strict SO decoder rejected real `routed_model` echo** (CWE-20/CWE-754). `internal/app/gate.go:763-767` allowlist omitted `routed_model`, while scripts accepted it and the live relay echoes it. Added `routed_model` to the allowlist as a non-steering routing hint, changed the unknown-top test to `future_field`, and added a positive `askSOQOnce` test.
3. **Key sent to operator-controlled SO endpoint** (CWE-319/CWE-522/CWE-918). `scripts/finalgate/main.go` and `scripts/releasegate/main.go` POSTed `x-api-key` to a raw `WALSY_SO_ENDPOINT` override, including loopback capture. Added `app.SOEndpointRejectReason`; unsafe overrides are refused, valid overrides are keyless, and only the compiled default endpoint receives the key. Regression tests cover override, no key and unsafe endpoint.
4. **Predictable `/tmp` symlink-following harness I/O** (CWE-59/CWE-73). `scripts/relay56/main.go` used `os.WriteFile`/`os.ReadFile` on fixed `/tmp/relay56-*` paths. Replaced with `O_NOFOLLOW` read/write helpers; added a symlink-victim regression test. Fixed paths kept to preserve the pinned transcript.
5. **Timed-out regular-file read leaked goroutine + FD** (CWE-400/CWE-772). `internal/app/diff_guard.go` had no handle to close after the 2 s timeout. Refactored to `oldContentOnDiskRead` with an injectable reader; the timeout path closes the shared file. Added a close-on-timeout test and a `shortcut:` note that a kernel-blocked read may not wake on `Close`.
6. **No above-LOW runtime findings**. Security and runtime auditors reported none; runtime checks covered MCP HTTP `:8790`, dashboard `:8791`, focused `-race`, relay transcript and checker scripts.

## Verification

- Targeted race tests passed for `internal/app`, `scripts/finalgate`, `scripts/releasegate`, `scripts/relay56`.
- Full `scripts/verify.sh` rerun passed after restoring the `No live SO call` static marker in `docs/RAPOR.md` and re-pinning `scripts/finalgate/evidence/K12.txt`: `PASS 9/10, skipped: 9`, `EXIT=0`, 859 app test functions.
- Historical evidence `scripts/finalgate/evidence/FINALGATE-R9.txt` is deliberately untouched: `TestHistoricalFingerprintPinned` requires its old fingerprint and score.
- Historical R2 build pin (superseded by the R14 re-pin below): `walsy-system1.digest.json` sha256 `51b2519f17c004100e7be51e99c0f68555b5625c3b40c141d5e2b54a1d09b60e`, size `14087986`, `pclntab:11386`. Relay transcript: 28 PASS, 0 FAIL, `RELAY-OK`.

## Not verified here

- Live System One endpoint, live `8787` beyond GET, release gate stage 9 (M1 approval pending), non-macOS artifact identity, FUSE/NFS slow-file behavior.
- Two consecutive clean audit rounds are still pending. Round 3 found one MEDIUM (evidence-test claim overstated); round 4 found three MEDIUM (same-UID trust boundary, capability/opt-in authorization label aligned to `CWE-862/A01`, keyless override refused by finalgate main); all four were closed. Stage 9 (M1 release approval), live SO completion and real MCP e2e remain out of scope.

## Round 2 (2026-12-06, five read-only auditors)

### Dispatch gate

System One `dispatch_round2` returned `go` with confidence `0.9758924409675271` (id `ff8c41fc-4b8c-4a6c-b112-8b899ee7181d`). Auditors were read-only: no commit/push/install/unowned edits, no key print, live `8787` GET-only, throwaway instances only on ports `8790-8799`, no release/merge/tag/deploy.

### Findings closed

- `scripts/releasegate/main_test.go:662-681` — CWE-754 MEDIUM. The comment claimed shipped K12/K15/K16 evidence was validated, but `TestShippedEvidenceFailsClosedWithoutCurrentRun` only saw `FINALGATE-CURRENT.txt` missing because `checkEvidence` checks current evidence first. The test now checks presence/non-emptiness of `evidenceFiles[1:]` directly, and the comment/report claim is limited to that (R3 docs finding). (docs auditor)
- `docs/RAPOR.md:21` — `CWE-862/A01` MEDIUM. Capability/opt-in authorization was mislabeled as insufficient documentation / software integrity; current label is `CWE-862/A01`. (docs auditor)
- `scripts/relay56/main.go:135-158` — CWE-59/CWE-73 MEDIUM. `O_NOFOLLOW` blocked symlinks but not hardlinks on fixed `/tmp/relay56-*` paths; a planted hardlink could truncate a same-user victim inode. `writeNoFollow` now removes the link and opens with `O_EXCL|O_NOFOLLOW` (0600); `rejectHardlink` also refuses `Nlink > 1` regular files on read/write, with an `IsRegular()` guard because directories legitimately have `Nlink > 1`. Tests `TestGapScriptNoFollowFixedPaths` and `TestGapScriptNoHardlinkFixedPaths` pin safe replacement and victim survival. (architecture auditor)

Security, runtime, and static auditors reported no ABOVE-LOW findings. Static LSP reported 48 style/unusedfunc diagnostics and zero compile/type errors.

### Verification after R2 fixes

- `gofmt -w scripts/relay56/main.go scripts/relay56/gaps_test.go scripts/releasegate/main_test.go`; `go test -count=1 ./scripts/relay56 ./scripts/releasegate` → both `ok`.
- Relay transcript regenerated with 28 PASS / 0 FAIL / `RELAY-OK`: harness `01acb6573a5c10670c26d53400c9ec681dc5572118fec48abfa2bb642cd01768`, harness test `2a920fc41bf90628c85347032e4a1df0c86f0b0e1a6f27279fefd14a03cb05bf`, relay56-test `7a95fe72f4555abf9bcf7d0f034334ab423b415c63a721e243ab9fa571b3bbc2`, shipped `51b2519f17c004100e7be51e99c0f68555b5625c3b40c141d5e2b54a1d09b60e`.
- Full `scripts/verify.sh` after R2 fixes passed: `PASS 9/10, skipped: 9`, `EXIT=0`, 859 app test functions, shipped digest `51b2519f17c004100e7be51e99c0f68555b5625c3b40c141d5e2b54a1d09b60e` (historical). Installed as `scripts/finalgate/evidence/K12.txt` at that time; superseded by the R14 re-pin below. `go test -count=1 ./scripts/releasegate ./scripts/finalgate` → both `ok`.

### R15 re-pin (current, 2026-12-07)

- E2e hardening and write-guard/redaction fixes were integrated after R2, so the binary was rebuilt and all current evidence re-pinned.
- Current build: sha256 `d95d5544ea6f1a5b77ae7ac99c158ebbd9b0b62ee4180804f05b9328a04aee23`, size `14122162`, `pclntab:11398`, gitoid `gitoid:blob:sha1:3afb948197ef2af7f68d4295c173e3e610cf1256`, `aes_sbox` `0x8d94c0` in `__DATA,__noptrdata`; recorded in `walsy-system1.digest.json`, `docs/VERIFY.md`, `scripts/finalgate/main.go` K13 and `scripts/relay56/TRANSCRIPT.txt`.
- Relay transcript regenerated: 28 PASS / 0 FAIL / `RELAY-OK`; harness `01acb6573a5c10670c26d53400c9ec681dc5572118fec48abfa2bb642cd01768`, relay56-test `20e655c8184eab3c1313af940a9bfbe0ca4afa8d9d75e700ed4c579e8d3bb8aa`, shipped binary `d95d5544ea6f1a5b77ae7ac99c158ebbd9b0b62ee4180804f05b9328a04aee23`.
- `scripts/finalgate/evidence/K12.txt` must be replaced by the authentic full `scripts/verify.sh` transcript from the R14 re-pin; its current placeholder is a bootstrap transcript and will be replaced by the authentic full verify output.

### Round 3 (2026-12-06)

- One MEDIUM: `scripts/releasegate/main_test.go:662-681` and `FIX11-R1-REPORT.md:41` claimed shipped K12/K15/K16 validation while the test only checked presence/non-emptiness before `checkEvidence` returned on missing `FINALGATE-CURRENT.txt`. Narrowed comment, report and changelog to "presence/non-emptiness only". `go test -count=1 ./scripts/releasegate ./scripts/finalgate` → both `ok`.
- Security, runtime, static and architecture auditors found no findings above LOW. Static LSP found only style/unusedfunc diagnostics.

### Round 4 (2026-12-06)

- MEDIUM false same-UID trust boundary in `SECURITY.md:45-46` and `docs/RAPOR.md:10-11` (capability opt-in label now `CWE-862/A01`): 0700/0600 do not protect `~/.walsy-system1` from a same-UID process/MCP client. Adversary now excludes processes already running as the user or holding user state/keys; `No live SO call` marker retained at `docs/RAPOR.md:29`. `go test -count=1 ./internal/app -run 'TestSimQ3|TestSimQ4'` → `ok`.
- MEDIUM prohibited CWE label: `SECURITY.md:67` and `FIX11-R1-REPORT.md:14` used a stale label for artifact mismatch; both now use `CWE-345/A08`, while capability/opt-in authorization is `CWE-862/A01` (`docs/RAPOR.md:21`).
- MEDIUM CWE-754: `scripts/finalgate/main.go:516-519` refused a validated keyless `WALSY_SO_ENDPOINT` override. `finalgateMain` now calls `soEndpoint()` once and requires `EVREN_API_KEY` only for the trusted compiled endpoint; `ask()` remains the sole `x-api-key` writer. Added `TestGapScriptMainKeylessOverrideAccepted` asserting exit 0, no `no API key` output, request reaches the override, and no `x-api-key` header. `gofmt -w scripts/finalgate/main.go scripts/finalgate/gaps_main_test.go`; `go test -count=1 ./scripts/finalgate ./scripts/releasegate` → both `ok`.
- Static, security and runtime auditors found no findings above LOW. R4 is not clean until the three fixes above are re-audited.

### Round 5-7 (2026-12-06)

- R5 (gate `75accd16-0ad4-46a1-b55e-9dbecd384a1b`): two MEDIUM stale citations fixed after the round — `SECURITY.md:14` now cites `scripts/releasegate/main.go:522-548`, `docs/VERIFY.md:37` cites `scripts/finalgate/main.go:62`. Code unchanged.
- R6 (gate `368965c0-e382-4748-86d0-83b8b38334ae`): late runtime auditor found MEDIUM CWE-352 cross-loopback Origin CSRF on the MCP HTTP endpoint. `internal/app/transport_http.go` (before fix `:152`, now `:154`) accepted any loopback Origin (`return isLoopbackHost(u.Hostname())`); a browser page on `http://127.0.0.1:8799` could POST a `tools/call` frame to `127.0.0.1:8797` with `mode:'no-cors'`, `Content-Type: text/plain`, and get `status=200`. Fixed by requiring a loopback request Host and mirroring the dashboard exact-host check (`return loopbackHost(r) && u.Host == r.Host`, existing 403 path), updating comment and `docs/SURFACES.md:72`, and changing `TestGapTransportHTTPOriginPolicy` / `TestHtpOriginPolicy` to require exact Host and reject another loopback port.
- R7 (gate `72dbfc6c-9d7b-4c65-9527-0a6a68b449c0`): five read-only auditors returned no findings above LOW on the pre-CSRF-fix tree; their "two clean rounds" claims are invalid because R6 was not clean and R7 did not see the fix. Fresh R8/R9 gates and audits are required.

### Round 8-10 (2026-12-06)

- R8 (gate `0ca35e5a-c112-4075-b9b3-c7ca436e146f`, confidence `0.9796213256164823`): closed four MEDIUM findings — keyless-override claim wording, `release.tag` provenance, CWE-367/A04 post-decision symlink swap, and Host/DNS-rebinding guard. Threat model: a same-UID writer can replace a symlink after the precheck while SO decides; `diffSecurityRecheck` now re-resolves the path before relay. Evidence: `t.Run("post-decision swap")` in `internal/app/diff_guard_test.go`, plus `TestGapTransportHTTPOriginPolicy` exact-host and loopback cases. Full verify `VERIFY11_RC=0`: 846 tests, `PASS 9/10, skipped: 9`, `EXIT=0`, historical sha `ffc18351fd824fc5c6681ce05a3c8409ce0a630b4a62e3108d39aa44f13e0c4e` (superseded by the current pin in `walsy-system1.digest.json`).
- R9 (gate `c86fbb08-c772-432d-bf34-d0261139f2eb`, confidence `0.9529810951849338`): auditors found stale pins and documentation gaps. Full verify `VERIFY12_RC=0` with same sha; no source change in that repair. Late R9 results added keyless-verdict forgery and first-only path/body selection MEDIUM findings; fixes are included below.
- R10 (gate `5f97d5e1-4de8-40c6-80d9-cb5a32ed5ec5`, confidence `0.9729357026891858`): architecture/security/runtime clean above LOW after current-tree fixes; docs and static found MEDIUM documentation and remote-keyless verdict issues. Fixes: loopback-IP acceptance for `127.0.0.2`, keyless remote endpoint refusal, ambiguous write-args refusal, fresh relay transcript and pin rewrites. Fresh R11/R12 gates and audits remain required.

### Round 11-12 (2026-12-06)

- R11 gate `3f606540-c904-4e63-954d-e6fa83794140` (`0.9870234608066868`). Architecture, security, runtime and static found no findings above LOW; docs found understated headings (`FIX11-R1-REPORT.md:1`, `CHANGELOG.md:28`) and they were corrected to cover rounds 1-10. R11 not clean because fix landed after dispatch.
- R12 gate `7664c211-e07f-442e-8278-04d393f6c2d4` (`0.9739590197723142`). Docs, static and runtime clean. Security found two MEDIUM gaps in `internal/app/write_guard.go`: suffix/root matching allowed symlink and relative-to-absolute escapes (`samePath`, `normalizedPath`), and first-known-body diff selection allowed `{"content":"benign","new_string":"malicious"}` to bypass recheck. Fixed by canonical absolute allowed roots (`samePath :74`, `lexicalDir :89`, `absoluteDir :101`, `canonicalPath :118`, `pathWithin :144`) and by diffing every string body alias plus refusing unknown string metadata (`contentArgs :231`, `ambiguousWriteArgs :236`). Gap-pinning tests rewritten to blocked expectations; targeted tests and finalgate/releasegate tests green. R12 not clean because fixes landed after dispatch.
- Fresh R13/R14 gates required for two consecutive clean rounds. Stage 9 SKIP: M1 approval pending.

### Round 13 (2026-12-07, e2e wave with fresh subagents)

- Dispatch gate `e15434ef-a14f-4f0a-b0cd-58c6459fcf48` (`0.9811748208247804`). Four read-only scratch workers covered dashboard N+1, frontend task-tracking contract, System One router/cache/injection, and cross-surface task tracking. Live `8787` stayed GET-only; throwaway instances used loopback ports only.
- Dashboard N+1 closed: `/api/keytest` no longer calls `loadKeys` and `providerView` once per key (`internal/app/dashboard.go`); `TestDashboardKeytestNPlusOneRepeatedRead` pins one read for 120 keys.
- Static audit found four MEDIUM doc/provenance gaps: stale write-guard suffix-license comment in `internal/app/e2e_guard_matrix_test.go`, stale Windows `O_NOFOLLOW` claims in `internal/app/build.go`/`docs/VERIFY.md`/`README.md`, stale `CHANGELOG.md` pins, and relay transcript provenance omitting `scripts/relay56/harness_unix.go`/`harness_windows.go`. All corrected; `TestGapRelayMainTranscript` now requires harness, harness-test, unix-shim and windows-shim hashes.
- Security audit found three MEDIUM gaps: raw System One response bodies could echo `x-api-key` in `scripts/finalgate/main.go`, `scripts/relay56/main.go` `checkReason` used symlink-following reads, and `internal/app/so_round_fix_test.go` raced deadline writes against counter increments. All fixed with redacted error bodies, `readNoFollow`, and store-before-increment; regressions added in `scripts/finalgate/gaps_test.go`, `scripts/relay56/gaps_test.go`, and the cross-surface test now consumes disk-backed state.

### Not verified here

- Two consecutive clean audit rounds after all fixes are still pending; no commit or push has occurred.
- Stage 9 remains SKIP: M1 release approval is not in scope.
