# fix9 — round 2 report

Status at write time: tree clean for all MEDIUM+ source findings found in R2; no commit yet. CI linux fixture still pinned to the previous runner build and must be re-pinned after the source commit publishes a fresh artifact.

## Audit inputs

Four fresh grepika-only `9router/subagent` lanes audited provider, guard, transport and quality. Findings:

| Lane | Severity | Finding |
| --- | --- | --- |
| provider | HIGH | `tool_output` absent from decision cache key (`internal/app/cache.go:29,170`, `internal/app/decision_bridge.go:197-228`) |
| provider | MEDIUM | trailing-slash endpoint drops stored SO key (`internal/app/gate.go:70-80,260-288`) |
| guard | HIGH | stale linux CI fixture (`testdata/ci-linux/walsy-system1.digest.json:1`) |
| guard | MEDIUM | destructive regex bypass `rm -rfv/-frv/-Rfv` (`internal/app/diff_guard.go:51`) |
| guard | MEDIUM | `Authorization:` / `Cookie:` dumps missed (`internal/app/diff_guard.go:42`) |
| transport | HIGH | unix client write no deadline, 64 non-reading clients pin a slot and two fds (`internal/app/transport_unix.go:129-188`, `internal/app/decision_bridge.go:1244-1247`) |
| transport | MEDIUM | receipt fsync before reply (`internal/app/decision_bridge.go:1354-1356`, `internal/app/receipt.go:431,554`) |
| transport | MEDIUM | HTTP upstream follows 307/308 (`internal/app/transport_http.go:167-181`) |
| quality | HIGH | inline receipt append, 10.4–10.6 ms/frame, 24.2 KB/op, 265 allocs (`internal/app/receipt.go:441,305-360`) |
| quality | MEDIUM | receipt chain never rotates, full store reread (`internal/app/receipt.go:441,305-360`) |
| quality | MEDIUM | per-frame config/prompt disk I/O, `soMode()` 2–7× per frame (`internal/app/decision_bridge.go:197-272`) |

LOW findings (non-blocking by m02362): endpoint-unbound `soStableIDs` hash, report line drift, test count via `TestMain`, oversized-frame doc / `os.ReadFile` / duplicate config key / ns literal / RLock scope notes.

## Fixes applied

- `internal/app/cache.go`: removed only `tooloutput` from `volatileKeys`; `tool_output` now participates in the decision cache key.
- `internal/app/gate.go`: `normSOPath` normalises trailing slashes before `sameSOEndpoint` compares stored SO keys.
- `internal/app/diff_guard.go`: added `proxy-authorization|authorization|set-cookie|cookie` to the header-secret search plus auth-scheme skip; destructive regex now accepts flag clusters such as `rm -rfv/-frv/-Rfv`.
- `internal/app/transport_unix.go`, `internal/app/decision_bridge.go`: fresh write deadline armed immediately before every `clientOut.Write` in both stdio writer paths; write failure closes `writeFailed` so teardown releases the unix slot and fds.
- `internal/app/decision_bridge.go`: server reply is enqueued to `clientReplies` before `inspectServerResponse`, matching HTTP post-flush receipt.
- `internal/app/transport_http.go`, `internal/app/decision_bridge.go`: upstream client uses `CheckRedirect: refuseRedirect`; residual 3xx returns `-32003` instead of being relayed (304 keeps `-32002`).
- `internal/app/receipt.go`: `readReceiptTail` / `verifyReceiptTail` verify only the appended suffix (seq/prev/canonicalJSON/chainHash/sidecar), falling back to full `loadReceiptChainLocked` on shrink/relink/torn/rollback. Hash verification, flock and head rewrite unchanged.
- `internal/app/decision_bridge.go`: `promptSetHash` memoised by prompts-file inode+size+mtime; `savePrompts`' temp+rename changes the inode.
- `internal/app/state.go`: `soConfigSnapshot` caches `readSOConfigStrict` by path + `os.FileInfo` (`os.SameFile`, size, mtime), invalidating on rename or rewrite; unsafe shapes still defer to `readStateFile`.
- New simulation tests: `internal/app/sim_tool_output_cache_test.go`, `sim_so_endpoint_path_test.go`, `sim_destructive_flag_test.go`, `sim_header_secret_test.go`, `sim_write_deadline_test.go`, `sim_reply_before_receipt_test.go`, `sim_redirect_refusal_test.go`, `sim_receipt_tail_cache_test.go`, `sim_prompt_cache_test.go`, `sim_so_mode_cache_test.go`.
- Citation/evidence refresh: `scripts/finalgate/main.go` K12 count was refreshed to `783`, K13 sha was refreshed to `d26f754811dd99edf962cb6312f596e10a268d8adb049be18adf17d7ddbee740`, shifted K17/K19/K21/K23/K24 line cites; `docs/RAPOR.md` `aes_sbox` offset `0x8c14a0`; `docs/VERIFY.md` and `walsy-system1.digest.json` regenerated; `scripts/relay56/TRANSCRIPT.txt` regenerated.

## Verification

- `gofmt` clean on all owned Go files.
- `CGO_ENABLED=0 go vet ./internal/app` — no output.
- Targeted `-race` runs for every new sim test — all PASS.
- `CGO_ENABLED=0 go test ./internal/app -count=1` — ok 137.309s.
- `CGO_ENABLED=0 go test -race ./internal/app -count=1` — ok 183.586s.
- `WALSY_VERIFY_LRECON=1 LRECON=/Users/keremurhan/.npm-global/bin/lrecon LRECON_SHA256=ab31a21a3d94619eb34dbd8bb60f3013bf8ee072ef5f1ac9ce68225435281219 scripts/verify.sh` — `EXIT=0`, `PASS 9/10, skipped: 9`. Stage 9 skipped only because `RELEASE_APPROVAL` is pending. `app test functions: 783`; `lrecon digest: d26f754811dd99edf962cb6312f596e10a268d8adb049be18adf17d7ddbee740`; `ascii clean: 264 files`; `internal/app/decision_items.json: OK`. Authentic transcript saved as `scripts/finalgate/evidence/K12.txt`.
- `CGO_ENABLED=0 go run ./scripts/relay56 scripts/relay56/TRANSCRIPT.txt` — 28 PASS, 0 FAIL, `RELAY-OK`; R3 audit found the checked-in header still recorded the R1 shipped sha `7c311cf256a5293f95d86bb584bf8d744fb3cac2b1999e3039ff94b0efde76ab` at commit `ee2ecaf`. Transcript must be regenerated before final evidence; `scripts/relay56/TRANSCRIPT.txt` is not yet authoritative for the R2 binary.
- `CGO_ENABLED=0 go test ./scripts/finalgate ./scripts/releasegate -count=1` — both ok.

## Gates

System One endpoint was unavailable across R2 (`curl: (28)`, HTTP `000`, including `/tmp/fix9-r2-fixers-gate.json`), so R2 audit dispatch, fix dispatch and final review used the AGENTS.md fallback: preserve exact state, do not claim a model verdict. R1 gate ids remain in `FIX9-R1-REPORT.md`: dispatch `51d4e400-5c6c-4f51-a77f-33508f4d9732` delegate `0.9528014112970695`, fresh-only `0.9938969796741304`; audit await `3e00bf39-ee59-4980-9892-3449cbd14e32` go `0.965646581975363`; fix dispatch `d41e44e9-052e-4bfc-87ee-2df4739b911f` dispatch `0.9674450781745729`, fresh-only `0.9939443299508635`, blocking `0.9612753951876647`, mutating `0.9747501014368714`, disjoint `0.9784465478998399`.

No force, rebase or amend. Push target only `fix9`.

## Remaining

- R2 CI fixture re-pin actually landed in `ee2ecaf` and run `47438103998` was green; this stale line is kept only as historical plan text. New work: regenerate the relay transcript and digest manifest after any further source change.
- Run R3 fresh grepika-only audit lanes. Two consecutive clean grepika rounds are required before a final clean verdict (m03215).
