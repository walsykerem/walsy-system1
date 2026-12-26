# Above-low findings (yüksek / orta şiddet konsolidasyonu)

Kaynaklar: `docs/SO_ROUTER_MUST_HAVES.md` (turlar + ek bulgular) ve `docs/E2E_AUDIT_ROUNDS.md` (Round 1). LOW şiddetli bulgular bu dosyaya alınmadı.

Toplam 75 benzersiz bulgu: 17 HIGH/MED-HIGH, 55 MEDIUM/MED, 3 LOW-MED/LOW-MEDIUM. CRITICAL: 0.

Şiddet etiketleri kaynaktaki haliyle korunmuştur. Durum (`fixed`, `open`, `unmarked`) kaynak dokümandaki ifadeden alınmıştır, bu dosya için yeniden doğrulanmadı.

## Index

| ID | Severity | Source | Status |
|---|---|---|---|
| N1 | HIGH | `docs/SO_ROUTER_MUST_HAVES.md:31` | unmarked |
| N2 | HIGH | `docs/SO_ROUTER_MUST_HAVES.md:32` | unmarked |
| N3 | HIGH | `docs/SO_ROUTER_MUST_HAVES.md:33` | unmarked |
| R1-1 | HIGH | `docs/E2E_AUDIT_ROUNDS.md:47` | fixed. |
| R1-2 | HIGH | `docs/E2E_AUDIT_ROUNDS.md:52` | fixed. |
| R1-3 | HIGH | `docs/E2E_AUDIT_ROUNDS.md:57` | open, structural. |
| R1-6 | HIGH | `docs/E2E_AUDIT_ROUNDS.md:88` | fixed. |
| R15-1 | HIGH | `docs/SO_ROUTER_MUST_HAVES.md:163` | unmarked |
| R15-2 | MED-HIGH | `docs/SO_ROUTER_MUST_HAVES.md:164` | unmarked |
| R21-1 | HIGH | `docs/SO_ROUTER_MUST_HAVES.md:202` | unmarked |
| R21-2 | HIGH | `docs/SO_ROUTER_MUST_HAVES.md:203` | unmarked |
| R22-1 | HIGH | `docs/SO_ROUTER_MUST_HAVES.md:209` | unmarked |
| R27-1 | HIGH | `docs/SO_ROUTER_MUST_HAVES.md:242` | unmarked |
| R3-H1 | HIGH | `docs/SO_ROUTER_MUST_HAVES.md:74` | unmarked |
| R3-H2 | HIGH | `docs/SO_ROUTER_MUST_HAVES.md:75` | unmarked |
| R5-1 | HIGH | `docs/SO_ROUTER_MUST_HAVES.md:93` | unmarked |
| R8-1 | HIGH | `docs/SO_ROUTER_MUST_HAVES.md:116` | unmarked |
| N10 | MED | `docs/SO_ROUTER_MUST_HAVES.md:40` | unmarked |
| N4 | MED | `docs/SO_ROUTER_MUST_HAVES.md:34` | unmarked |
| N6 | MED | `docs/SO_ROUTER_MUST_HAVES.md:36` | unmarked |
| N7 | MED | `docs/SO_ROUTER_MUST_HAVES.md:37` | unmarked |
| N9 | MED | `docs/SO_ROUTER_MUST_HAVES.md:39` | unmarked |
| R1-4 | MEDIUM | `docs/E2E_AUDIT_ROUNDS.md:78` | fixed (in tree before this round closed). |
| R1-5 | MEDIUM | `docs/E2E_AUDIT_ROUNDS.md:85` | fixed (in tree before this round closed). |
| R10-1 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:130` | unmarked |
| R10-2 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:131` | unmarked |
| R11-1 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:136` | unmarked |
| R12-1 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:140` | unmarked |
| R13-1 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:148` | unmarked |
| R13-2 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:149` | unmarked |
| R14-1 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:157` | unmarked |
| R15-3 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:165` | unmarked |
| R15-4 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:166` | unmarked |
| R16-1 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:172` | unmarked |
| R17-1 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:177` | unmarked |
| R18-1 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:186` | unmarked |
| R19-1 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:190` | closed/not reproducible. |
| R19-2 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:191` | closed/not reproducible. |
| R19-3 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:192` | closed/not reproducible. |
| R2-E1 | MED | `docs/SO_ROUTER_MUST_HAVES.md:57` | unmarked |
| R2-E2 | MED | `docs/SO_ROUTER_MUST_HAVES.md:58` | unmarked |
| R2-F1 | MED | `docs/SO_ROUTER_MUST_HAVES.md:48` | unmarked |
| R2-F2 | MED | `docs/SO_ROUTER_MUST_HAVES.md:49` | unmarked |
| R2-F3 | MED | `docs/SO_ROUTER_MUST_HAVES.md:50` | unmarked |
| R2-F4 | MED | `docs/SO_ROUTER_MUST_HAVES.md:51` | unmarked |
| R21-3 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:204` | unmarked |
| R22-2 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:210` | unmarked |
| R23-1 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:214` | unmarked |
| R23-2 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:215` | unmarked |
| R23-3 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:216` | unmarked |
| R25-1 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:230` | unmarked |
| R25-2 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:231` | unmarked |
| R26-1 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:235` | unmarked |
| R27-2 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:243` | unmarked |
| R27-3 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:244` | unmarked |
| R27-4 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:245` | unmarked |
| R27-5 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:246` | unmarked |
| R28-1 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:251` | unmarked |
| R3-H3 | MED | `docs/SO_ROUTER_MUST_HAVES.md:76` | unmarked |
| R3-H4 | MED | `docs/SO_ROUTER_MUST_HAVES.md:77` | unmarked |
| R3-H5 | MED | `docs/SO_ROUTER_MUST_HAVES.md:78` | unmarked |
| R3-H6 | MED | `docs/SO_ROUTER_MUST_HAVES.md:79` | unmarked |
| R3-J1 | MED | `docs/SO_ROUTER_MUST_HAVES.md:83` | unmarked |
| R5-2 | MED | `docs/SO_ROUTER_MUST_HAVES.md:94` | unmarked |
| R5-3 | MED | `docs/SO_ROUTER_MUST_HAVES.md:95` | unmarked |
| R5-4 | MED | `docs/SO_ROUTER_MUST_HAVES.md:96` | unmarked |
| R7-1 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:107` | unmarked |
| R7-2 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:108` | unmarked |
| R8-2 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:117` | unmarked |
| R9-1 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:121` | unmarked |
| R9-2 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:122` | unmarked |
| R9-3 | MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:123` | unmarked |
| N8 | LOW-MED | `docs/SO_ROUTER_MUST_HAVES.md:38` | unmarked |
| R10-3 | LOW-MEDIUM | `docs/SO_ROUTER_MUST_HAVES.md:132` | unmarked |
| R15-5 | LOW-MED | `docs/SO_ROUTER_MUST_HAVES.md:167` | unmarked |

## Findings

### N1 — HIGH

`docs/SO_ROUTER_MUST_HAVES.md:31` — status: unmarked

- N1 HIGH. V2 ignores the live policy. `route.go:595` passes `DefaultRouterPolicy()`. `LiveRouterPolicy()` is used at `decision_bridge.go:1190`, `router_v2_wire.go:84`, `transport_http.go:238`. `SelectRollout` returns true for mode `""` (`router_v2_policy.go:1361-1364`) and validation accepts `""` beside `off` (`:212-213`).

### N2 — HIGH

`docs/SO_ROUTER_MUST_HAVES.md:32` — status: unmarked

- N2 HIGH. `route.go:577-579` runs `_ = askSO(state)` and throws the answer away. It can run to 5 s (`gate.go:793-798`) and record a breaker failure (`gate.go:545-548`).

### N3 — HIGH

`docs/SO_ROUTER_MUST_HAVES.md:33` — status: unmarked

- N3 HIGH. Shadow mode can ask SO three times, `router_v2_wire.go:249`, `:168` and `:279`, then `route.go:643`.

### R1-1 — HIGH

`docs/E2E_AUDIT_ROUNDS.md:47` — status: fixed.

- **R1-1 high, fixed.** Evidence was red on a clean tree. `K12.txt` recorded
  `app test functions: 956`, `ascii clean: 232 files` and
  `inputs sha256: 4f80…`, while the tree has 1064, 256 and `7492…`. This made
  `go test ./scripts/finalgate` fail `TestK12ClaimQuotesLiveTestCount` and
  `go test ./scripts/releasegate` fail `TestShippedEvidencePresentAndCurrent`.

### R1-2 — HIGH

`docs/E2E_AUDIT_ROUNDS.md:52` — status: fixed.

- **R1-2 high, fixed.** `scripts/finalgate/evidence/FINALGATE-CURRENT.txt` carried
  a `cited sha256` that no longer matched the tree, so `evidencecheck` reported
  `STALE PIN` even after R1-1. Re-ran `go run ./scripts/finalgate` and replaced
  the file with the fresh transcript. `CLAIMTEXT` and every claim score are the
  ones the gate itself produced; no score was hand-edited.

### R1-3 — HIGH

`docs/E2E_AUDIT_ROUNDS.md:57` — status: open, structural.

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

### R1-6 — HIGH

`docs/E2E_AUDIT_ROUNDS.md:88` — status: fixed.

- **R1-6 high, fixed.** `walsy-system1.digest.json` pinned a binary identity that no
  build of this tree produces. A deterministic rebuild gives `3a457f68…` / size
  15099362, while the manifest still recorded `af4c5a5e…` / 14747522 and HEAD's own
  build gave yet another hash. `TestA01DigestGitoidMatchesBinary` failed on it.
  Regenerated the manifest with `go run ./scripts/recondigest --manifest
  walsy-system1.digest.json`, rebuilt `walsy-system1`, and updated every citation
  of the old digest (`scripts/finalgate/main.go`, `docs/VERIFY.md`,
  `scripts/relay56/TRANSCRIPT.txt`).

### R15-1 — HIGH

`docs/SO_ROUTER_MUST_HAVES.md:163` — status: unmarked

- R15-1 HIGH. V2 reads permissions, signals and override from a projection that drops them. `StateSkeleton` has no such fields, so on the production path `PermitsWithSignals` never sees caller capabilities, a `RequiredPermissions` policy rejects every candidate, signal allowlists never apply, and `applyRequestOverride` never narrows tenant or region. `internal/app/router_v2_wire.go:214,216,248`, `internal/app/router_v2_policy.go:975`, `internal/app/route.go:98-160`, `internal/app/decision_bridge.go:711,756`.

### R15-2 — MED-HIGH

`docs/SO_ROUTER_MUST_HAVES.md:164` — status: unmarked

- R15-2 MED-HIGH. The cache freezes degraded fallback decisions forever. `local_fallback` and no-decision results after an SO timeout are cached with `CacheTTLSeconds` 0 (no expiry), so one timeout pins the local scorer's pick until 256 newer entries evict it. `internal/app/router_v2_wire.go:182-187`, `internal/app/router_v2_runtime.go:84-121`.

### R21-1 — HIGH

`docs/SO_ROUTER_MUST_HAVES.md:202` — status: unmarked

- R21-1 HIGH. The HMAC input is not injective: fields are joined with a NUL separator and no length prefix, and empty optional fields are skipped, so `{TraceID:"abc123"}` and `{SpanID:"abc123"}` hash equal, as do `{PolicyVersion:"xyz"}` and `{TraceID:"xyz"}`. Proven against the real `receiptSignatureWithPin`. Trace/span/item/gate fields can be moved without breaking the signature. `internal/app/decision_bridge.go:1311-1329`, `:1270-1279`.

### R21-2 — HIGH

`docs/SO_ROUTER_MUST_HAVES.md:203` — status: unmarked

- R21-2 HIGH. The signature is never verified on read and the key is never persisted. `verifyReceiptChain` and `loadReceiptChainLocked` check only the unkeyed SHA-256 chain, and the HMAC key is the in-RAM pin, so no later verifier can validate a signature and anyone with write access can edit a line and recompute the chain. The ledger's tamper-evidence is that of an unkeyed chain. `internal/app/receipt.go:351,586-593,735`, `internal/app/decision_bridge.go:68,226-229`.

### R22-1 — HIGH

`docs/SO_ROUTER_MUST_HAVES.md:209` — status: unmarked

- R22-1 HIGH. `mcpCallTarget` returns `ok=false` for a plain tool name with no `/`, `:` or `server` argument, so `MCPAllowed` is never called for the standard `tools/call {"name":"delete_repo"}` and it is proxied even when `allowed_tools` lists only `read_file`. For a normal single-server upstream the bare name is the only shape that resolves, so `allowed_tools` is a no-op for ordinary clients. Distinct from R15-4 and R17-1. `internal/app/router_v2_policy.go:770-796`, `internal/app/decision_bridge.go:1490-1496`, `internal/app/mcp_tools.go:54`, `internal/app/transport_http.go:236-260`.

### R27-1 — HIGH

`docs/SO_ROUTER_MUST_HAVES.md:242` — status: unmarked

- R27-1 HIGH. `LoadRouterScopeConfig` swallows every load, validation and version error and returns the zero-value default, so a missing or empty file, one bad field or an unknown config version silently leaves RPM, TPM, concurrency, input caps and timeout unlimited with no log. `internal/app/router_v2_guards.go:64-74`, `internal/app/router_v2_scope_config.go:53-55,67,117-118,129-138`.

### R3-H1 — HIGH

`docs/SO_ROUTER_MUST_HAVES.md:74` — status: unmarked

- R3-H1 HIGH. The pin covers only the configured endpoint and key. A combo step answers first with another key or model, yet the receipt still names the pinned identity. `gate.go:717-768`, `decision_bridge.go:1500-1508`, receipt `:1274-1277`. M7.

### R3-H2 — HIGH

`docs/SO_ROUTER_MUST_HAVES.md:75` — status: unmarked

- R3-H2 HIGH. Pool dedupe ignores the key and only `keys[0]` is used, so the pinned backstop can be dropped, or a revoked first key blocks a valid later step. `gate.go:735-767`.

### R5-1 — HIGH

`docs/SO_ROUTER_MUST_HAVES.md:93` — status: unmarked

- R5-1 HIGH. The shipped `walsy-system1` and digest pin `af4c...`, but the current source rebuilds deterministically to `82cf...` with the recorded toolchain and flags, so `scripts/verify.sh` stage 5 fails. K12 records 956 app tests against 1023, and inputs `4f80...` against `fac0...`. Needs a rebuild, a re-pin and an evidence refresh.

### R8-1 — HIGH

`docs/SO_ROUTER_MUST_HAVES.md:116` — status: unmarked

- R8-1 HIGH. `strictNested` recurses once per nesting level with no depth cap. An 8,000,006-byte body of 4M nested arrays, under `maxHTTPFrame`, kills the process with stack overflow before any auth or origin decision. Measured on a verbatim copy: `fatal error: stack overflow`, exit 2, peak RSS 1.09 GB. Any local process that reaches the loopback port can do it, and `recover()` cannot catch it. `internal/app/so_decode.go:97`, `internal/app/mcp_relay.go:24`, `internal/app/transport_http.go:44,468`.

### N10 — MED

`docs/SO_ROUTER_MUST_HAVES.md:40` — status: unmarked

- N10 MED. `GuardrailCheck` has no production caller (`router_v2_policy.go:437`).

### N4 — MED

`docs/SO_ROUTER_MUST_HAVES.md:34` — status: unmarked

- N4 MED. Malformed answers get opposite enforcing outcomes. Empty gate answer denies (`gate.go:960-963` then `route.go:694-700`). Unparseable body passes as `so-degraded` (`gate.go:946-953`, `route.go:671-684`).

### N6 — MED

`docs/SO_ROUTER_MUST_HAVES.md:36` — status: unmarked

- N6 MED. Low margin is reported as invalid probabilities. `gate.go:1212-1214` vs `route.go:725-731`, which hard-denies in enforcing.

### N7 — MED

`docs/SO_ROUTER_MUST_HAVES.md:37` — status: unmarked

- N7 MED. Loopback HTTP listener has no authentication (`transport_http.go:110-181`). Unix socket is `0600`. Severity depends on multi-user host.

### N9 — MED

`docs/SO_ROUTER_MUST_HAVES.md:39` — status: unmarked

- N9 MED. V2 treats no-answer and timeout as non-terminal (`router_v2_wire.go:344-352`).

### R1-4 — MEDIUM

`docs/E2E_AUDIT_ROUNDS.md:78` — status: fixed (in tree before this round closed).

- **R1-4 medium, fixed (in tree before this round closed).** A state *read* failure
  was reported to the operator as `STATE WRITE FAILED`, which points the wrong way
  for a retry. `internal/app/dashboard.go` and `internal/app/ui.go` now answer
  `STATE UNAVAILABLE` for the combo/registry read path. Three e2e assertions in
  `tests/testdata/internal/app/e2e_ui_routes_test.go` were updated to the new
  text; each still fails if the write is performed anyway, which is the property
  the rows exist to prove.

### R1-5 — MEDIUM

`docs/E2E_AUDIT_ROUNDS.md:85` — status: fixed (in tree before this round closed).

- **R1-5 medium, fixed (in tree before this round closed).** `docs/IMPROVEMENT_MAP.md`
  cited `readBoundedRegular` at line 446, the tree has it at 453. The docfact test
  now pins 453 and fails on the old number.

### R10-1 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:130` — status: unmarked

- R10-1 MEDIUM. V2 never applies combo health. `setForEnvelope` and `FilterHealthy` read the breaker under the bare provider key, while combo writers record `provider + "/" + model`, so a dead combo member stays `Available`. Provider names with spaces cannot be tracked at all because `routerSafeField` rejects the key on write and read. `internal/app/router_v2_wire.go:59`, `internal/app/router_v2_policy.go:884-886`, `internal/app/combo.go:110,184`, `internal/app/dashboard.go:825-827`, `internal/app/router_policy.go:724-734`.

### R10-2 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:131` — status: unmarked

- R10-2 MEDIUM. The dashboard combo run has no overall deadline and ignores cancellation. `/ui/combo/run` calls `RunCombo(..., 0)` with `context.Background()`, 50 steps times three rounds times 1.2 s per hanging probe is about 180 s inside one synchronous handler, and `r.Context()` is never used. Breaker failures are written under provider/model keys, which then suppress later combo runs and the health display. `internal/app/dashboard.go:741`, `internal/app/combo.go:61-76`, `internal/app/state.go:28`.

### R11-1 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:136` — status: unmarked

- R11-1 MEDIUM. The HTTP write deadline is one shared 30 s budget, armed once when the headers finish. Body read, each enforcing SO call and the upstream call each fit their own limit, but their sum can exceed 30 s. The handler ignores the write error, so the client gets an empty reply instead of the result or the `-32000` frame, with no log. `internal/app/transport_http.go:51,720`.

### R12-1 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:140` — status: unmarked

- R12-1 MEDIUM. `scripts/verify.sh` stage 6 is red on this tree: raw non-ASCII in `internal/app/router_v2_runtime.go:500` (Turkish markers) and `internal/app/router_v2_types_test.go:376` (Cyrillic homoglyph fixture), so no PASS transcript can be produced regardless of evidence refresh.

### R13-1 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:148` — status: unmarked

- R13-1 MEDIUM. Key removal deletes by stale list position. The index comes from a page rendered earlier with no lock, and `stateMu` is process-local, so a second tab or process that adds or removes a key makes the operator delete a credential they did not select. The value is never shown and cannot be recovered. `internal/app/state.go:720`, `internal/app/ui.go:473`.

### R13-2 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:149` — status: unmarked

- R13-2 MEDIUM. The two-file prompt save is not crash-atomic. `prompts.json` is written, then `system_prompt.txt`. A crash between them leaves them split, SO reads the JSON while the dashboard textarea reads the legacy file, and an operator edit overwrites the newer prompt. The rollback error is also discarded. `internal/app/state.go:1133,1315,1341`.

### R14-1 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:157` — status: unmarked

- R14-1 MEDIUM. The post-check pending map is keyed by bare JSON-RPC id, which is unique per connection only. One bridge serves every HTTP session, so two concurrent requests with id 1 overwrite each other, and the first response records an outcome against the second request's candidate and envelope. In stdio a server-to-client frame with a matching id can swallow a client request's entry. `internal/app/decision_bridge.go:1133,1155,1409`, `internal/app/transport_http.go:535`.

### R15-3 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:165` — status: unmarked

- R15-3 MEDIUM. An expired session left in `order` evicts a live session. `Get` deletes from `entries` only, a later `Put` appends a second copy, and the next `Put` at capacity pops the stale copy and deletes the live entry. `internal/app/router_v2_runtime.go:808-839`.

### R15-4 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:166` — status: unmarked

- R15-4 MEDIUM. MCP policy resolution depends on map iteration order. When several servers permit the same bare tool or host allowlist, whichever the map yields first wins, so policy, candidate fields, snapshot hash and host restrictions change between identical requests. `internal/app/router_v2_wire.go:94-99`, `internal/app/router_v2_policy.go:743-751`.

### R16-1 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:172` — status: unmarked

- R16-1 MEDIUM. FA8 hysteresis upgrades a `so-low-conf` pass to a pin when `Conf >= 0.75` and any earlier pin above 0.8 armed the hold, skipping the confidence threshold and the margin check. The hold is keyed only by generation, so one strong admit lowers the floor to 0.75 for every later request in the process for the TTL. `internal/app/decision_bridge.go:764-767,788-798,828-838`, `tests/testdata/internal/app/e2e_cache_calib_test.go:614-637`.

### R17-1 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:177` — status: unmarked

- R17-1 MEDIUM. A single typo in the policy JSON silently removes MCP allowlisting. `json.Unmarshal` drops unknown keys, `ValidateRouterPolicy` never requires `mcp_servers` or `guardrails`, and `MCPAllowed` treats an empty map as allow-all, so `"mcp_server"` turns a restrictive policy into allow every upstream. `internal/app/router_v2_policy.go:298-300,681-682,1302`, `:238-282`, `:301-321`.

### R18-1 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:186` — status: unmarked

- R18-1 MEDIUM. Blocked rotation target erases the whole audit log. When `os.Rename(path, path+".1")` fails (`.1` is a non-empty directory), the code calls `f.Truncate(0)` and returns success, destroying every prior row with no warning and no audit row. `clearLogs` cannot repair it since `os.Remove` ignores a directory, so each later 8 MiB cycle wipes it again. Any process running as the user can create that directory. Measured: 8388609 bytes before, 97 after. `internal/app/router_policy.go:691-699`, `internal/app/logs.go:168`.

### R19-1 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:190` — status: closed/not reproducible.

- R19-1 MEDIUM. `providerSafe` returns true for any unrecognized safety name (default case), so `ProviderSafety{Name: "unchecked"}` counts as safe and `HasLocalOnlyData` trusts it for local-only routing. Latent today since every site passes a known literal. `internal/app/provider.go:36-63`, `internal/app/router_policy.go:715`.
- Closed/not reproducible: no `ProviderSafety`, `providerSafe`, or `HasLocalOnlyData` symbol exists in source or committed `internal/app` history; current provider model is `providerMeta` (`internal/app/provider.go:30-40`). No production change.

### R19-2 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:191` — status: closed/not reproducible.

- R19-2 MEDIUM. `decodeProviderLine` permits duplicate JSON keys with last-wins, so a provider line with two `"name"` fields silently uses the second. `internal/app/provider.go:143`.
- Closed/not reproducible: no `decodeProviderLine` symbol exists in source or committed history; registry lines are comma-separated text parsed by `parseRegistryLines` (`internal/app/provider.go:307-364`), and duplicate provider names across separate lines intentionally use last-wins, guarded by `TestLoadRegistryDuplicateLastWins`.

### R19-3 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:192` — status: closed/not reproducible.

- R19-3 MEDIUM. `sanitizeMessages` keeps the last N messages by raw position after dropping empties, so a system prompt near the cap can be dropped while an older user turn is kept, and a tool result can be separated from its call. `internal/app/router_policy.go:592-600`.
- Closed/not reproducible: no `sanitizeMessages` symbol or message-history trimming path exists in source or committed history.

### R2-E1 — MED

`docs/SO_ROUTER_MUST_HAVES.md:57` — status: unmarked

- R2-E1 MED. The dashboard route-test is an SO decision path outside the bridge guards. `dashboard.go:1497-1543` calls `TwoStageSelect`, `routerSOScore`, `askSOQ` directly. The per-request pin comparison (`decision_bridge.go:1500-1508`) never runs, `req.State` reaches SO without the production scrub, a caller policy with `MinConfidence > 0` is accepted (`router_v2_policy.go:134`), and the response has no mode label. Local only, same-origin gated. Touches M7, M8, M16.

### R2-E2 — MED

`docs/SO_ROUTER_MUST_HAVES.md:58` — status: unmarked

- R2-E2 MED. `/api/release` returns `stable_release` from four caller-supplied booleans (`dashboard.go:1264-1285`), and `soReleaseComplete` (`:865-973`) sends a fixed question with no evidence of them. A local caller can post four true values and get a true release signal. Advisory, writes nothing.

### R2-F1 — MED

`docs/SO_ROUTER_MUST_HAVES.md:48` — status: unmarked

- R2-F1 MED. Exit 2 is returned for `needs_confirmation` too, but the doc says 2 means `no_decision` only, so a host following the doc falls back instead of prompting. `router_v2_cli.go:101-111`, `SYSTEM_ONE_ROUTER_SKILL.md:38-42`, test `router_v2_cli_test.go:58`.

### R2-F2 — MED

`docs/SO_ROUTER_MUST_HAVES.md:49` — status: unmarked

- R2-F2 MED. Selection can pick a candidate absent from `--manifest`. `DiscoverCandidateManifest` merges `--input` candidates over the manifest and keeps their self-declared `verified`, `available` and `permissions`, while the doc requires a manifest ID. `router_v2_cli.go:57`, `router_v2_runtime.go:234-263`, `router_v2_policy.go:802-810`. No test.

### R2-F3 — MED

`docs/SO_ROUTER_MUST_HAVES.md:50` — status: unmarked

- R2-F3 MED. The select run never calls `validateRouterManifest`, so a manifest rejected by `--check` (digest mismatch, bad signer, empty items) is accepted, and an empty manifest silently falls back to `--input` candidates. `router_v2_cli.go:57` vs `:157-176`. No test.

### R2-F4 — MED

`docs/SO_ROUTER_MUST_HAVES.md:51` — status: unmarked

- R2-F4 MED. M15 downgraded. The raw payload path has only test callers (see M15 above).

### R21-3 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:204` — status: unmarked

- R21-3 MEDIUM. `ExpiresAt` is signed but never enforced: no code compares it to the current time, so a degraded exception signed for 30 minutes stays valid forever. `internal/app/decision_bridge.go:1281,1315`.

### R22-2 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:210` — status: unmarked

- R22-2 MEDIUM. The same parser takes server identity from client data: any tool name containing `/` or `:` is split as `server/tool`, and `mcp_server`/`server` is read out of the tool's own arguments. A legitimate tool named `db:query` or an argument `{"server":"prod-db"}` is refused with `-32001 mcp_policy`, and that argument also chooses which server's allowlist is consulted. `internal/app/router_v2_policy.go:780-793`.

### R23-1 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:214` — status: unmarked

- R23-1 MEDIUM. The request scope is never populated: `buildState` never sets `stateEnvelope.Scope`, so `routerV2Guarded` always normalizes it to `"public"`. Every caller shares one admission bucket and per-scope entries in `router_scope.json` (quota, timeout, input caps) never apply to a real caller; a test is the only producer. One noisy client can exhaust the shared quota. `internal/app/route.go:273-300`, `internal/app/router_v2_guards.go:11`, `internal/app/router_v2_limits_scope_test.go:124`.

### R23-2 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:215` — status: unmarked

- R23-2 MEDIUM. SO pool model resolution ignores the models registry: `soPoolWith` checks only the step model and the JEV pin, while `comboModel` checks `loadModels()` before falling back to `clef`. A combo provider with models configured and no JEV pin is probed as `"clef"`, so a live endpoint looks down and an emptied pool hard-denies in enforcing mode. `internal/app/gate.go:728-734`, `internal/app/combo.go:227-246`.

### R23-3 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:216` — status: unmarked

- R23-3 MEDIUM. `RouterKeyRefPool.Burn` has no production caller, only tests. `Select` prunes and skips burned slots, but nothing burns one, so a key returning 401/429 keeps being selected every rotation. `internal/app/router_v2_keyref.go:120-131`, `internal/app/gate.go:388`.

### R25-1 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:230` — status: unmarked

- R25-1 MEDIUM. Editing a provider endpoint silently wipes its `Meta` column (region, retention, tenant, zdr, context, signals). `saveCustomProvider` rebuilds the line as `provider{Name, Base, KeyEnv}` and carries forward only `Cost`, and `Meta` feeds every V2 candidate, so a URL edit removes the provider from region/ZDR/tenant routing (which fails closed) and clears its signals. The adjacent comment shows `Cost` was preserved on purpose; `Meta` was missed. Proven by probe: seed a meta column, edit base, reload, meta empty. `internal/app/dashboard.go:205,215-217`, `internal/app/provider.go:73`, `internal/app/router_v2_wire.go:60-70`.

### R25-2 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:231` — status: unmarked

- R25-2 MEDIUM. One unparsable `providers.txt` line wedges the repair path. `parseRegistryLines` rejects the whole file, and `removeRegistryEntryLocked` and `saveCustomProvider` both parse first, so the bad line cannot be removed or overwritten from the UI or MCP tools; only hand-editing fixes it. The comment at `provider.go:332` claims this cannot happen, which holds only for lines that parse. Proven by probe: valid line plus `bad-line`, `removeRegistryEntry("Good")` fails with `registry line needs 3 to 5 fields`. `internal/app/provider.go:307,332,465`, `internal/app/dashboard.go:215`.

### R26-1 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:235` — status: unmarked

- R26-1 MEDIUM. The local meter never decays. `Observe` only adds requests, tokens and denials, `Snapshot` returns lifetime totals, and `EnvelopeScore` divides them by a per-minute `TPM` and penalizes `Denials/Requests`, so both terms are monotonic. With `min_envelope_score` set, one burst permanently denies every later request with `routerReasonEnvelope`, and `router_scope.json` shows a lifetime total as a current window. `internal/app/router_v2_meter.go:34-64`, `internal/app/router_v2_guards.go:26-27,45-60`, `internal/app/router_v2_scope_config.go:21,171-173`.

### R27-2 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:243` — status: unmarked

- R27-2 MEDIUM. Quota is recorded before `routeV2` decides to handle the request, so rollout-skipped, empty-candidate and shadow requests burn RPM/TPM. A quota denial returns an abstain (`passResult(..., true)`) that blocks the V1 fallback even in shadow. `internal/app/router_v2_guards.go:39-58`, `internal/app/router_v2_wire.go:117-126,188-192`, `internal/app/route.go:594-598`.

### R27-3 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:244` — status: unmarked

- R27-3 MEDIUM. `pruneRouterAdmitEvents` prunes the shared event list with the requesting scope's `WindowSeconds`, so a short-window scope erases longer-window scopes' public history (a PublicRPM/TPM bypass), a long-window scope keeps stale events that deny everyone, and pruning runs even for requests that are then rejected. `internal/app/router_v2_admission.go:129-132`.

### R27-4 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:245` — status: unmarked

- R27-4 MEDIUM. Scope keys are validated after normalization but stored raw, so `"Work"` or `" work "` saves and then never matches the lowercased lookup, leaving that scope on the unlimited default. `internal/app/router_v2_scope_config.go:59-66,77-80`, `internal/app/router_v2_admission.go:78`.

### R27-5 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:246` — status: unmarked

- R27-5 MEDIUM. `json.Unmarshal` runs without strict field checking, so a typo such as `"rpm_limit"` or a scope block under the wrong key loads clean and enforces nothing. `internal/app/router_v2_scope_config.go:132-135`.

### R28-1 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:251` — status: unmarked

- R28-1 MEDIUM. Shutdown can hang. `cmd.Stderr` is a `prefixWriter`, not an `*os.File`, so `os/exec` copies through a pipe and `Cmd.Wait` waits for EOF. `cmd.WaitDelay` is never set, so after `cancel()` kills the direct child, a descendant holding stderr (a wrapper such as `npx` or a shell) or a full stderr pipe blocks `Wait` with no bound. SIGTERM and SIGINT do not end the proxy, a second Ctrl-C is swallowed while both `signal.NotifyContext` registrations stay active, and only SIGKILL stops it. `Main`'s deferred cleanup never runs. `internal/app/main.go:130-178,133,175`.

### R3-H3 — MED

`docs/SO_ROUTER_MUST_HAVES.md:76` — status: unmarked

- R3-H3 MED. N POSTs count as one attempt and one breaker record, so an early typed rejection can mask a pinned 401/500 as healthy. `gate.go:539-545`, `:823-833`.

### R3-H4 — MED

`docs/SO_ROUTER_MUST_HAVES.md:77` — status: unmarked

- R3-H4 MED. The token cap and the 5 s deadline apply per logical call, not per POST, and reask/V2 do not share them. About 4N posts, 20 s worst case. `gate.go:518-523`, `:792-816`.

### R3-H5 — MED

`docs/SO_ROUTER_MUST_HAVES.md:78` — status: unmarked

- R3-H5 MED. The pool ignores per-provider breakers, which V2 honors (`router_v2_wire.go:59`), tries the combo before the pinned oracle, and `noul` ends the sweep. `gate.go:806-821`.

### R3-H6 — MED

`docs/SO_ROUTER_MUST_HAVES.md:79` — status: unmarked

- R3-H6 MED. A keyless 401/403/400/422 counts as reachable, so a broken SO endpoint can win the combo and then close its breaker. `combo.go:176-184`.

### R3-J1 — MED

`docs/SO_ROUTER_MUST_HAVES.md:83` — status: unmarked

- R3-J1 MED. A semaphore rejection is booked as an SO health failure, so a burst of 3 parallel asks can open the breaker and deny everything for the cooldown. `gate.go:528-533`, `:544-545`, `router_policy.go:27`, `:305-317`.

### R5-2 — MED

`docs/SO_ROUTER_MUST_HAVES.md:94` — status: unmarked

- R5-2 MED. Six finalgate claims cite stale spans (`scripts/finalgate/main.go:53`, `:68`, `:70`, `:71`, `:73`, `:75`), so `TestAllClaimsResolve` fails and finalgate can never emit `VERDICT COMPLETE`.

### R5-3 — MED

`docs/SO_ROUTER_MUST_HAVES.md:95` — status: unmarked

- R5-3 MED. `docs/VERIFY.md:38`, `:40` disagrees with `FINALGATE-CURRENT.txt:2`, `:29`, `:30` (aggregate 0.8593 vs 0.8594, claimtext, 947 vs 956 tests), and the drift workflow requires the doc lines.

### R5-4 — MED

`docs/SO_ROUTER_MUST_HAVES.md:96` — status: unmarked

- R5-4 MED. `config.txt` has two readers with different semantics. `verifykit/pin.go:17` takes the first exact key. `state.go:845` trims, skips comments, keeps the last duplicate and can reject the state dir. A duplicate or spaced key can validate a different approval owner.

### R7-1 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:107` — status: unmarked

- R7-1 MEDIUM. `/ui/build` is the one mutating POST outside `stateMu`, and `buildSlot` is process-local, so two dashboard processes can build into the same fixed `dist/...tmp` and both install it. A half-written temp can be renamed over the live binary and `.prev` replaced by the other process. `internal/app/build.go:192,413-414,450`, `internal/app/dashboard.go:452`.

### R7-2 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:108` — status: unmarked

- R7-2 MEDIUM. `/api/router/v2/route-test` scans the raw JSON for secrets before unmarshal, so JSON escapes (`\u0041`, `\n` inside a PEM) hide a secret from the scan while the decoded state is sent to SO. The production path checks decoded text (`router_v2_policy.go:440-444`). `internal/app/dashboard.go:1507,1534`.

### R8-2 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:117` — status: unmarked

- R8-2 MEDIUM. In enforcing mode an out-of-shape SO answer is relayed unjudged. `d.Reason != ""` denies only `guardReason`, `malformed_response`, `invalid_probabilities`, `input_truncated`, so `invalid-response` (choice outside the criteria, wrong type, out-of-range confidence) falls through to `passResult(d.Reason, true)` and the `d.Choice == ""` deny is never reached. `internal/app/route.go:668-691`, `internal/app/gate.go:1078,1092,1106,1112`.

### R9-1 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:121` — status: unmarked

- R9-1 MEDIUM. `runHTTP` prints the `serveHTTP` error and returns, so the process exits 0 after a server that bound and then died. The listen-failure path exits 1. Supervisors and scripts read success. `internal/app/main.go:264-266`.

### R9-2 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:122` — status: unmarked

- R9-2 MEDIUM. When `claimMCPInstance` returns `errMCPInstanceLive`, Main prints and returns, so the stdio MCP process exits 0 without serving. The adjacent claim-error path exits 1. `internal/app/main.go:54-58`.

### R9-3 — MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:123` — status: unmarked

- R9-3 MEDIUM. `-print-client-config` emits configs that cannot start. With `-transport unix` it emits no `-listen`, and `-transport bogus` is emitted verbatim. The function comment promises not to print a command that dies at startup. `internal/app/bootstrap.go:28-40`, `internal/app/main.go:41-45`.

### N8 — LOW-MED

`docs/SO_ROUTER_MUST_HAVES.md:38` — status: unmarked

- N8 LOW-MED. Enforcing can be downgraded at runtime by `WALSY_SO_MODE=advisory` or `so_mode=advisory` (`state.go:976-1000`) and `WALSY_ROUTER_V2=off` (`router_v2_runtime.go:22-26`) without signed approval.

### R10-3 — LOW-MEDIUM

`docs/SO_ROUTER_MUST_HAVES.md:132` — status: unmarked

- R10-3 LOW-MEDIUM. The post-check records an empty answer as a success. `success := !sig.ToolError` while `sig.LowQuality` is set for an empty content block, so `OutcomeTable` counts a success for the member that escalates to `NextCandidate`, and adaptive outcomes reward it. `internal/app/decision_bridge.go:1198-1208`, `internal/app/router_v2_runtime.go:762-772,992-994`.

### R15-5 — LOW-MED

`docs/SO_ROUTER_MUST_HAVES.md:167` — status: unmarked

- R15-5 LOW-MED. `Decision.snapshot_hash` hashes the filtered subset, not the input snapshot, so it can never equal the cache-key hash, while the no-allowed branch uses the original set's hash. `internal/app/router_v2_wire.go:241-246`.


## Round 16 audit findings

- **R16-CLI-REPLAY MEDIUM, fixed.** Manual `walsy-router --replay` omitted confirmation candidates and used filtered snapshot identity; fixed in `internal/app/router_v2_cli.go`, regression test `TestR16RouterCLIReplayConfirmationAndSnapshot`.

## Round 17 audit findings
- **R17-POSTCHECK-ENVELOPE MEDIUM, fixed.** `decideFrameDetailedInner` stored pending router envelope from raw request params, whose `Signals` is empty because `buildState` derives content signals server-side and whose `Item` may be server-inferred. `routerPostCheck` therefore passed empty signals to `PostCheckDecisionWithSignals`, so escalation ignored request `ContentSignals` and could select a strong candidate incompatible with the request signal (live HTTP test: state `classify malware sample` escalated to `model:TypeSafe/jev-1.16.0` with provider `signals=pii`). Fixed by keeping server-built `stateEnvelope` on `routeResult.v2Envelope` in `routeInnerBudget` and using it in `observeRouterDecision`; regression `TestR17PostCheckUsesDerivedRequestSignals` passed after fix.

## Round 18 audit findings
- **R18-V2-SYSTEM1-DECIDE HIGH, fixed.** With `WALSY_ROUTER_V2=on` (active rollout, valid `router-v2-scopes.json`), the local MCP tool `system1_decide` returned `error: model unavailable or answer outside the item label set`. `routeInnerBudget` sent the tool frame through `routeV2Guarded`; V2 either failed the scope guard or returned a candidate routing decision, and `routeResult.LastDecision` stayed empty, so the item label answer never reached `toolsDecideWithBridge`. V1 (V2 off) admitted the same frame as `label=build`. Fixed by bypassing V2 for local item-question tool calls: `runToolsServer` uses `decideFrameDetailedSkipV2` for `system1_decide`, direct `toolsDecideWithBridge` uses `decideItemV1`, and `skipV2` propagates through the decision bridge and route budget (including low-confidence re-ask). One SO POST remains. Regression `TestR18System1DecideWorksWithRouterV2` failed before fix and passes after; System One finding gate fix confidence 0.9692.

## Round 19 audit findings
- **R19-ROUTETEST-SO HIGH, fixed.** `/api/router/v2/route-test` with `call_so=true` ran `TwoStageSelect` directly with candidate inputs only, dropping server-derived request `Signals` and `Permissions` from the SO prompt and bypassing `routeV2Select` fallback. After SO returned confirmation-required output, local rescore override with `!req.CallSO` replaced it. Fixed by delegating live SO selection to production `routeV2Select` on full candidate sets and preserving live SO confirmation. Regression `TestR19RouteTestLiveSOUsesProductionSelection` failed before fix and passes after; System One finding fix gate go 0.9751.

## Round 20 audit findings
- **R20-MANUAL-SIGNALS HIGH, fixed.** Manual `walsy-router` and dashboard `/api/router/v2/route-test` used only request-provided `signals`, ignoring deterministic PII/safety/complexity signals derived from state. Callers could bypass production signal filters and select restricted candidates. Fixed with `mergeRouterInputSignals` applied in CLI and route-test filters, confirmations and live SO. Regression `TestR20RouteTestDerivesSignalsFromState` passes; System One finding gate go 0.976.
## Round 21 audit findings
- **R21-SO-BEARER HIGH, fixed.** Manual provider check showed `Nace Drex` `keytest`/combo sent both `x-api-key` and `Authorization: Bearer`, but the real System One call path in `internal/app/gate.go soAskCandidateWith` sent only `x-api-key`. Remote providers that authenticate with Bearer (Nace) reject the decision call (401/422), so a configured provider works in the dashboard key test but fails actual `system1_decide` / gate calls. Regression `TestR21SOProviderSendsBearerAuth` in `tests/testdata/internal/app/fix14_test.go` failed before fix (`Authorization = ""`) and passes after.

## Round 22 audit findings
- **R22-MCP-PROXY-ALLOWLIST HIGH, fixed.** `internal/app/transport_http.go` `proxyHTTP` checked matched upstream host and auth but never that server's `AllowedTools`. In enforcing mode `enforcingGate` called `MCPAllowed("", tool)` across every configured server, so with server A allowing only `read_file` and server B allowing `delete_repo`, a `tools/call` for `delete_repo` sent to upstream A passed the gate and was forwarded. Added per-upstream tool allowlist enforcement in `proxyHTTP`; regression `TestR22ProxyHTTPMCPToolAllowlistPerUpstream` failed before fix and passes after; System One finding gate `yes` confidence `0.91`.
- **R22-SO-ECHO-FIELDS MEDIUM, fixed.** Nace Drex returned valid System One bodies containing `evaluation_time_ms` and `request_id` echo metadata. Strict field allowlists in `internal/app/combo.go validSOProbeBody` and `internal/app/gate.go soAskCandidateWith` rejected them, so combo marked the provider failed and gate calls degraded. Added both fields to both allowlists; regression `TestR22SOProviderEchoFieldsAccepted` in `tests/testdata/internal/app/fix14_test.go` failed before fix and passes after.
## Round 23 audit findings
- **R23-MCP-SINGLETON HIGH, fixed.** `internal/app/main.go` treated a live MCP owner claim as fatal for every later `-transport tools` process, so concurrent OpenCode workspaces/subagents failed to start with `another walsy-system1 MCP process is running`. Later processes now stay alive and serve stdio tools without dashboard or log clearing; first live owner keeps claim, dashboard and restart log cleanup. Regressions updated in `mcp_instance_e2e_test.go`, `r9_transport_order_test.go` and `transport_instance_e2e_test.go` pass; System One finding gate go 0.9323.

### Round 24 findings (2026-12-26)

**R24-1 [MEDIUM] MCP proxy DELETE never terminates upstream session.**
- **Evidence:** `mcpHTTPHandlerUpstream` handled `DELETE` by ending only local session pin and returning `200`; upstream HTTP endpoint received no `DELETE`, so upstream session stayed alive after client termination.
- **Impact:** Client believes session terminated while upstream retains state and resources; repeated sessions accumulate orphaned upstream sessions.
- **Fix:** Forward `DELETE` upstream in `proxyHTTPDelete` with policy/auth checks and session/protocol headers; reject policy denial `403` and upstream failure `502` before ending local pin; end local pin only after upstream succeeds.
- **Test:** `TestHTTPDeleteEndsSession` extended to assert upstream receives `DELETE` with `Mcp-Session-Id`.

### Round 25 findings (2026-12-26)

**R25-1 [HIGH] Enforcing-mode V2 router relays `tools/call` after an explicit SO no-answer.**
- **Evidence:** With `WALSY_SO_MODE=enforcing` and `WALSY_ROUTER_V2=on`, the V2 router's choice probe returned an explicit `noul` no-answer. `routeV2Select` mapped it to `RouterNeedsConfirmation` with reason `so-noul`, and `routeV2Guarded` only converted `confirmation_required` to a refusal. The result stayed a `decPass` with empty steer, so `enforcingGate` forwarded the `tools/call` upstream unjudged.
- **Impact:** Enforcing mode's explicit no-answer refusal contract (V1 `so-noul`) is bypassed when router V2 is enabled; a frame the decision model explicitly abstained on reaches the upstream tool.
- **Fix:** `routeV2Guarded` now denies every `RouterNeedsConfirmation` in enforcing mode; `so-noul` records the degraded reason and carries the `so-noul` steer so the bridge refuses it, while `confirmation_required` keeps the `router-v2-confirmation` refusal.
- **Test:** `TestR25EnforcingV2NoulDenies` in `tests/testdata/internal/app/fix14_test.go` failed before fix (`blocked=false`) and passes after.

### Round 26 findings (2026-12-26)
**R26-1 [HIGH] Enforcing-mode V2 router relays unjudged frames on RouterNoDecision.**
- **Evidence:** `WALSY_SO_MODE=enforcing`, `WALSY_ROUTER_V2=on`, policy content signals `feedback`/`complexity`, request state `classify email address request` derived PII signal, item `intake.intent`, capability fields. Isolated HTTP proxy stub observed `initialize` and `tools/call` forwarded upstream with `UPSTREAM_EXECUTED` while audit logged `router_v2 no_decision` and no SO call happened. `internal/app/router_v2_guards.go:79-90` enforcing post-check only handled `RouterNeedsConfirmation`; `internal/app/router_v2_wire.go:289-290` left `RouterNoDecision` as `decPass` with empty steer, and `internal/app/decision_bridge.go:1716-1719` relayed `decPass`.
- **Impact:** Enforcing mode's policy-refusal and explicit-no-answer contract bypassed whenever V2 router returned no candidate (content filter, invalid override, or router error); policy-filtered tool calls reached upstream unjudged.
- **Fix:** `routeV2Guarded` enforcing post-check now denies every `!r.Router.IsSelected()` outcome; `so-noul` keeps pass/steer, `RouterNeedsConfirmation` keeps `router-v2-confirmation`, and all other non-selected statuses deny with `router-v2-<status>`.
- **Test:** `TestR26EnforcingV2NoDecisionDenies` in `tests/testdata/internal/app/fix14_test.go` failed before fix and passes after.

### Round 27 (2026-12-26)
- **R27-1 (medium):** `internal/app/router_v2_guards.go` `routeV2Guarded` ran scope normalization, scope config load, and input cap checks before the shadow rollout branch. In shadow mode a guard failure returned `handled=true`, skipping V1 in advisory and denying in enforcing (`decDeny` via `routerV2GuardResult`), so a shadow rollout could alter or block live requests. Shadow guard failures now record a shadow `RouterNoDecision` and return `handled=false` so V1 runs unchanged, without observing `routerLocalMeter`.
### Round 28 findings (2026-12-27)
**R28-1 [HIGH] SO wire projection leaked credentials in permissions/scope/scopeHash.**
- **Evidence:** `internal/app/route.go` `soStateFromEnvelope` scrubbed `state`, `request`, `criteria`, `evidence`, `method`, and `phase`, but passed `Permissions`, `Scope`, and `ScopeHash` raw into `StateSkeleton`. Temporary probe with `permissions: ["Authorization: Bearer sk-perm-LEAK123", "api_key=permsecret456"]` produced SO state containing both secrets verbatim; `buildSOStateDetailed` reaches this path from caller-supplied request JSON.
- **Impact:** Caller-controlled request fields bypassed the SO secret-scrubbing boundary and sent credential-shaped strings to the external decision provider.
- **Fix:** Added `soBoundField` and applied it to all caller-visible string fields in `soStateFromEnvelope`, including `Permissions`, `Scope`, and `ScopeHash`.
- **Test:** `TestR28SOProjectionScrubsSecrets` in `tests/testdata/internal/app/fix14_test.go` asserts secrets absent and plain permissions preserved.
**R28-2 [HIGH] PII minimization missed request, criteria, evidence, and permissions.**
- **Evidence:** `internal/app/route.go` `soStateFromEnvelope` only minimized `state` (earlier in `buildSOStateDetailed`), while `Request`, `Criteria`, `Evidence`, and `Permissions` were only secret-scrubbed; probe confirmed card, phone, and email reached SO state intact.
- **Impact:** With V2 PII minimization enabled, callers could send PII in those fields to the external decision provider unminimized.
- **Fix:** `soBoundField` now runs `minimizePII(scrubUntrustedField(v))` for every free-text field projected onto the SO wire state.
- **Test:** `TestR28SOProjectionMinimizesPII` in `tests/testdata/internal/app/fix14_test.go` failed before fix and passes after, asserting `[pii:card]`, `[pii:phone]`, and `[pii:email]` markers.
