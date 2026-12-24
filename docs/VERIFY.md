# Verification template (Agent 4)

Parent: run `bash scripts/verify.sh` after all parallel agents finish. Do not run early.

## 7 gaps under test (`internal/app/gaps_*_test.go`, `internal/app/zz_acceptance_test.go`)

1. Client wiring — `-print-client-config` (through `Main`, `opencodeMCPSnippet`) emits `mcp.servers.walsy-system1` with `-transport` plus the listen/upstream argv and no secret; valid JSON (`TestBootstrapPrintClientConfig`, `TestGapMainPrintClientConfig`).
2. Mode default — `soMode()` returns advisory/enforcing only; an unset mode is a startup refusal (exit 2), not a silent default (`soModeStartupError`, `TestGapStateSOModeStartupRefusals`).
3. Transport flags — `-transport`, `-listen`, `-upstream`, `-dashboard-listen` and `-print-client-config` are registered and honoured (`TestBootstrapPrintClientConfig`).
4. Capability opt-in — `soCapability()` always returns an empty `capabilityConfig` (all flags false, `Phase` empty); nothing in `config.txt` can fill it. A frame is in scope only when it carries `authority`, `calibrated` and `opt_in` true, method `initialize`/`tools/call`, and a non-empty `phase` that is not an after-/post-model/tool/call/response phase; the layer-0 gate additionally needs `need_label`, `no_scratch`, `safe` and `reversible` (`buildState`, `stateEnvelope`, `inScope`, `gate`); pinned by `TestConfigDeclaredCapabilityNeverBackfillsMCP`.
5. HTTP security — POST with wrong `Origin` or mismatched `Mcp-Method` to `mcpHTTPHandler()` returns non-200 (`TestAcceptanceGap5HTTPOriginAndMethod`, `TestGapTransportHTTPOriginPolicy`).
6. Smart router — `routerAllow`, `routerBudgetOK`, `routerRecord`, `routerAudit`, `routerMirrorURL`, and weighted `RunCombo` all work (`TestRouterAllowDeny`, `TestRouterBudgetSpendTable`, `TestRouterAuditRedaction`, `TestRouterMirrorURL`, `TestRtrRouteOrderMixedHealth`).
7. Per-request gating — `newDecisionBridge()` decides every frame: two distinct initialize frames each reach SO; no one-shot latch (`TestPerRequestGating`).

## Exact commands `scripts/verify.sh` runs, in order

1. `./scripts/collect-tests.sh --check` then `gofmt -l ./cmd ./internal ./scripts` — must output nothing
2. `CGO_ENABLED=0 go vet ./...`
3. `build_bin="$(mktemp "${TMPDIR:-/tmp}/walsy-system1-build.XXXXXX")"` then `GOFLAGS='-tags=' CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$build_bin" ./cmd/walsy-system1` — temp output, so the shipped `walsy-system1` artifact is never overwritten
4. `CGO_ENABLED=1 GOFLAGS='-tags=' go test -race -count=1 -timeout 60m ./...` and `GOFLAGS='-tags=' go test -tags archive ./internal/app -count=1` — race detector needs cgo; the stage also prints `app test functions: N` and `inputs sha256: <digest>`
5. Artifact digest check: stage 3's built binary is hashed directly with `sha256sum` (or `shasum -a 256`) and compared with `target.file_sha256` from `walsy-system1.digest.json` (extracted by `go run ./scripts/recondigest --manifest`). Standard tools only; no external inspector, opt-in variable, or pinned tool hash.
6. `go run ./scripts/asciiscan` over `internal/app/*.go internal/app/web/* cmd/*/*.go` plus every `*.go` under `scripts/` — stdlib non-ASCII scan, no `python3` in product verification. The quoted file count comes from the same set (`countASCIIFiles` in `scripts/verifykit/facts.go`), so a nested directory outside those globs is neither scanned nor counted
7. `CGO_ENABLED=0 GOFLAGS='-tags=' go vet ./scripts/...`
8. `sha256sum -c decision_items.json.sha256.sig` (or `shasum -a 256 -c` when `sha256sum` is absent; plain sha256 checksum despite the `.sig` suffix, it is not a signature), then the read-only `./scripts/evidence-refresh.sh` evidence-pin check
9. `go run ./scripts/releasegate -so-final-complete 0.8` — opt-in only: needs `WALSY_VERIFY_RELEASE=1`, `RELEASE_APPROVAL` equal to the config `m1_approval_owner`, a config `m1_approval_tag` equal to `release.tag`, a config `m1_approval_digest` equal to the `target.file_sha256` in `walsy-system1.digest.json`, and, on the compiled default endpoint, a provider key (`EVREN_API_KEY`, else the config `evren_api_key` in the 0600 `~/.walsy-system1/config.txt` written by the app; the gate's own reader `configValue` now applies the app's `ReadStateFile` boundary (no symlink, regular `0600`, size cap); R14 rejects malformed freshness marker lines instead of skipping the count/digest comparison; R16 checks every marker line and refuses duplicate markers so a valid line cannot hide a malformed one); subagents must not run it
10. `PASS n/10` verdict, then the script's own last line `EXIT=$status` — 0 when every stage that ran succeeded; a skipped stage still ends 0 (`SKIP 9/10` → `PASS 9/10, skipped: 9` → `EXIT=0`), so `EXIT=0` alone does not mean all ten stages ran; a transcript without that EXIT line is refused by `scripts/releasegate`

## Records to fill after the full run

- lrecon digest: historical `3568a33005c91a781f1575ec379942c0ff72369eb9a528f481164b5865d24d6d` (fix1), `30cb4b0cbff699d4803c12d67b0e5a550958ee7b01df5588c936cf35f4dff4dd` (fix2); the digest recorded for the locally built artifact (the binary is not tracked in git) is the `file_sha256` in `walsy-system1.digest.json` (`3a457f68fce064154aeae05b6178d490cccc4f3494f9ea3a8e75094f7aea2cdc`, size 15099362, `pclntab:11879`); the build is reproducible (`GOFLAGS='-tags=' CGO_ENABLED=0 go build -trimpath -buildvcs=false` produces that hash twice). The manifest's descriptive fields were generated once with `lrecon --json`, but verification has no lrecon dependency: stage 5 hashes the fresh build with standard sha256 tools and compares it with `target.file_sha256`
- Coverage limit: the 2 digest-identity tests (`TestA01DigestGitoidMatchesBinary`, `Test_w21_Q2_NoVerbatimDigest`) need a Mach-O binary at `walsy-system1` and skip when it is absent. They run here, on the machine that produced `walsy-system1.digest.json`. A darwin CI lane (`ci-macho-identity.yml`) now runs on `macos-latest`: it rebuilds from the pinned toolchain and compares sha256 and size against `walsy-system1.digest.json`. The linux lane still pins the linux build in `ci-evidence-freshness.yml` (sha256/size against `testdata/ci-linux/walsy-system1.digest.json`).
- Stage 9 (`scripts/releasegate`) is opt-in: it runs only with `WALSY_VERIFY_RELEASE=1` and needs a live System One endpoint, `RELEASE_APPROVAL` naming the M1 approval owner (config `m1_approval_owner`), a config `m1_approval_tag` equal to `release.tag`, and a config `m1_approval_digest` equal to the digest in `walsy-system1.digest.json`; the gate also refuses to run when `release.tag` is absent from `CHANGELOG.md`. Without that opt-in the script prints `SKIP 9/10` and moves to stage 10; the gate itself still fails closed rather than printing a verdict when the approval is missing, or when the compiled default endpoint is used without a key.
- agent-lsp approval: `start_lsp OK`, `blast_radius` on 26 changed Go files, `get_diagnostics` 26 files, 0 severity-1 errors
- UI check: `GET /` 200, BUILD TARGET panel with 6 cross-compile targets + NATIVE, no `#so-config` panel, no `/ui/so` form, no plaintext key values; `GET /style.css` `--bg: #E5E5E5`, no `<script>`/CDN/font/node_modules refs. SO capability is never on by default: `soCapability()` returns an empty `capabilityConfig`, and a frame reaches SO only when the client frame itself carries the full opt-in set (`explicitCaps`), advisory/fail-open mode unchanged for everything else. browse MCP paired-offline; verified by `TestJSParityNoSOConfigPanel`. Reached by `TestSOAutoOnForPlainClientFrame` (frame with explicit caps triggers SO). Platform coverage pinned by `TestE2EPlatformTargetsUIAndRoute` and `TestE2EPlatformBuildPipeline`; a Windows binary is not executed or claimed here (`GOOS=windows GOARCH=amd64|arm64 go build` now passes via the stdlib `LockFileEx` shim; Windows `os.OpenFile` maps to `FILE_FLAG_OPEN_REPARSE_POINT` via `internal/app/platform_windows.go`; the fstat regular-file check rejects symlink handles (no Windows binary executed; hardlink `Nlink` check remains Unix-only — see `docs/SURFACES.md` D5).
- client config snippet: `-print-client-config` merges into a temp `opencode.json` copy, valid JSON, `type=local`, `command[1:3]=[-transport stdio]`, binary path exists
- enforcing end-to-end: covered by passing `TestEnforcingRegistryRefusalBlocks`, `TestEnforcingBadJSONFailsOpen`, `TestPerRequestGating`, `TestGapE2EEnforcingSOOutageRefusal` (real outage blocks)
- K16 live sweep (historical): `WALSY_LIVE=1 go test -run TestEveryDecisionPointLive -count=1 -v ./internal/app` (needs a provider key). The finalgate K16 claim (`scripts/finalgate/main.go:68`) cites the recorded historical transcript `scripts/finalgate/evidence/K16.txt:55-57` (`PASS`; `Honest note | WALSY_LIVE=1 WALSY_SO_MODE=enforcing WALSY_ROUTER_LATENCY_THRESHOLD_MS=10000 against the real endpoint.`), not a current live pass; current finalgate has 24 claims at `scripts/finalgate/main.go:52-78`, and `scripts/finalgate/evidence/FINALGATE-CURRENT.txt` records the current claim text.
- current finalgate aggregate: `AGGREGATE 0.8591 mean over 24 closed claims, min 0.8079, open 0` (`scripts/finalgate/evidence/FINALGATE-CURRENT.txt`).
- live SO via Evren: historical `choice=yes` conf bucket `0.8`, key never printed; no current live SO score.
- finalgate claim grade: historical `complete`, `scripts/finalgate/evidence/FINALGATE-R9.txt` `AGGREGATE 0.8570` / `VERDICT COMPLETE 24/24`. That file is a **historical record only**: its `CLAIMTEXT 49ddb0bd…` stays bound to the round-9 claim text/inputs. `scripts/releasegate` no longer reads it as evidence; it requires `scripts/finalgate/evidence/FINALGATE-CURRENT.txt`, which binds the current claim text. The current file is a live rescore of that text: `CLAIMTEXT e9804c91555ad9bd70ea56a00dc8697ee2f5ec777708dce525a9b0bb662012e7 closed 24/24`, `AGGREGATE 0.8591 mean over 24 closed claims, min 0.8079, open 0` / `VERDICT COMPLETE 24/24`, `app test functions: 1064` and digest `3a457f68fce064154aeae05b6178d490cccc4f3494f9ea3a8e75094f7aea2cdc`. This is the K1–K24 claim grade, not stage 9: the release gate is still `SKIP 9/10` because M1 approval is pending. Credential provenance is unverified: the evidence file records scores and fingerprint but no key identity.
- The current verify transcript records `app test functions: 1064`, `ascii clean: 256 files`, and `evidence pins: OK (24 claims, fingerprint e9804c91555ad9bd70ea56a00dc8697ee2f5ec777708dce525a9b0bb662012e7)`. The current `FINALGATE-CURRENT.txt` records that same fingerprint. K15 and K12 were regenerated on this tree so their `inputs sha256` is the current `-app-input-digest` value; K16 is cited as historical live-SO evidence and its recorded `inputs sha256` stays pinned to its original live run, while releasegate tests reject a hand edit to today's digest. The digest recorded is the `file_sha256` in `walsy-system1.digest.json` (`3a457f68fce064154aeae05b6178d490cccc4f3494f9ea3a8e75094f7aea2cdc`, size 15099362). Stage 5 always hashes the freshly built binary and compares it with `walsy-system1.digest.json` using standard tools, so the run records `PASS 9/10` with only stage 9 skipped.
- To record a provider-keyed live finalgate run, use a valid key and capture stdout verbatim (no manual edits): `go run ./scripts/finalgate -so-final-complete 0.8 > scripts/finalgate/evidence/FINALGATE-CURRENT.txt`. A successful run emits `FINALGATE RUN CURRENT`, `app test functions: N`, `artifact digest: <sha256>` and `cited sha256: <sha256>` before the per-claim verdict lines, then `CLAIMTEXT <fingerprint> closed <closed>/<n>` after them and before `AGGREGATE`/`VERDICT COMPLETE`; `scripts/releasegate` rejects evidence whose fingerprint and closed-claim counts do not come from the same run (fingerprint without run counts, zero closed claims, or a mismatch against the recorded done-claim lines). `WALSY_SO_ENDPOINT` is an operator override for local mock runs only; the default endpoint is unchanged and redirects are refused. Any claim-text change invalidates `CLAIMTEXT`: the previous scores must be rescored, never reused.

Placeholders stay unfilled until the parent runs the suite.

## UI / provider-sheet rework (m04019)

- `bash scripts/verify.sh` PASS: gofmt clean; `CGO_ENABLED=0 go test -count=1 ./...`
  `ok walsy-system1 3.321s`; static build clean; lrecon kind `macho`, digest
  `3a457f68fce064154aeae05b6178d490cccc4f3494f9ea3a8e75094f7aea2cdc`;
  ascii clean 42 files. agent-lsp `get_diagnostics` reported no errors.
- ux_lint on `internal/app/web/`: score 95 (inline-style finding gone); only
  `imagery-mandatory-missing` high at `internal/app/web/index.html:1` — formally waived
  because images are forbidden by project constraints.
- Live dashboard (`127.0.0.1:8787`, new binary): `GET /` 200; two ADD PROVIDER
  posts both 303 `PROVIDER SAVED`, registry held 3 lines, API listed both new
  providers (15 total); `POST /ui/providers/endpoint` 303 `ENDPOINT SAVED` and
  changed the target base; `POST /ui/providers/reset` 303 `ENDPOINT RESET` and
  restored the built-in default. Test registry state was restored to its
  original single line, mode `0600`, after the checks.
- Rendered home page: 10 provider sheets with WALSY-SYSTEM1 CONFIG / SAVE
  ENDPOINT; one inline `<script>` (sheet-close helper), no external scripts.
  CSS locks page scroll via
  `body:has(.sheet-backdrop:target){overflow:hidden}` and scrolls only
  `.sheet-body` (`overscroll-behavior:contain`).
- browse MCP still `paired-offline` at verification time; live DOM click-through
  pending until the paired browser profile with the extension is opened.
- Real-browser visual check via headless Google Chrome (`--headless=new`,
  `--screenshot`, 1440x1100 / 1440x900): home page shows ORDERED COMBO with
  BUILD TARGET immediately below it in the right column; Evren sheet shows
  WALSY-SYSTEM1 CONFIG (DEFAULT ENDPOINT, notice, BASE URL, SAVE ENDPOINT; a
  RESET button renders only for an overridden endpoint, so a built-in sheet
  shows the "no default to reset to" note) and no key value. A worst-case sheet
  with the maximum `maxKeysPerProvider = 8` keys stayed inside the viewport
  with internal overflow; the page behind did not move. All 13 `/ui` form
  actions map to real routes (27 submit buttons in the template; 9 on the
  rendered home page). The screenshots were local artifacts of that pass and
  are not kept in the repo. Temporary probe provider/keys were removed and the
  registry restored to its original single `0600` line.

## Sheet iframes + combo POST probe (m04822/m04838)

- `bash scripts/verify.sh` PASS: gofmt clean; `CGO_ENABLED=0 go test -count=1 ./...`
  `ok walsy-system1 3.433s`; static build; lrecon digest
  `4057a58b7ccfcac20edd1afc63ac0442c0ac456ceb4963b77b0e2ea1ddc73d55`, kind
  `macho`; ascii clean 45 files.
- ux_lint on `web/`: score `100`, 2 files, 154 rules, 0 findings.
- Live dashboard (`127.0.0.1:8787`, new binary): `GET /` 200 with provider and
  combo iframe `src` values and zero `/ui/combo/run` occurrences in the home
  document. `GET /ui/providers/sheet?name=Evren+System+One` has SAVE ENDPOINT and
  ADD API KEY, no topbar, one inline `<script>` (sheet-close helper), and no
  RESET/CLEAR ALL KEYS with an empty key store. `GET /ui/combo/sheet` contains
  `action="/ui/combo/run"` only.
  `POST /ui/combo/run` (same origin) returned 200 with
  `WINNER: Evren System One/cloudflare/clef`, proving a 405 response now counts
  as reachable; the result document has no BACK link and no topbar.
- Sheet redirect: invalid endpoint POST returned 303
  `Location: /ui/providers/sheet?name=Evren+System+One&msg=ENDPOINT+REJECTED`,
  so only the iframe navigates and the parent page never reloads.
- browse MCP still `paired-offline`; no click-through. No commit/push.
- Enforcing-mode write guard (`write_guard.go`): live stdio replay blocked a
  write to a never-touched path with `-32001 blocked: write to a path this
  session never touched: /tmp/never-read.txt`, forwarded the same call after a
  `read_file`, and blocked the 9th identical `tools/call` as a repeat. Advisory
  mode (default) forwarded all three unchanged. `verify.sh` PASS, ascii clean
  59 files.
- Every registry item carries a `requirement` line (58/58); no requirement string claims "every request", which is the N3.5 check in `internal/app/sim_n2_n3_test.go` and the item count is pinned by `assertRegistryCount58` (58) in `internal/app/registry_decisions_test.go`. The 24 lines that had no user-message trace are derived from each item's own rubric, not quoted from the user; confirming them is still open.
