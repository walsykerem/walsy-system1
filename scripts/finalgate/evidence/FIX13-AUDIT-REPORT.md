# fix13 audit report

Audit target is `origin/fix13` at `22e886df72421f35fea27c70e260d68c90b93158`. The worktree was detached and clean. No source file, test, or branch ref was changed. This report records one read-only audit round.

## Method

Embeddings used `qwen/qwen3-embedding-8b` at 256 dimensions. Reranking used `qwen/qwen3-vl-reranker-8b`. The query was `System One router hata e2e çalışmayan eksik durum yanlış karar fallback endpoint failing claim`. The top rerank score was `0.2361`, so the audit fell back to live file reads and targeted tests.

Four read-only subagents ran after System One scope gates returned `go`. The first three ran in parallel with confidence `0.9720885792034535`. Their scopes were router core, E2E state, and evidence and CI. Sessions were `ses_d9466c3aeffewxPLKLtzyx50t7`, `ses_d9466c3adffeERRh3hgcxS2SV2`, and `ses_d9466c3acffeUzUhKeaVZEHhxG`.

A fourth agent ran a full E2E hunt with gate confidence `0.9536931778143232`. Its session was `ses_d94574357ffeTaTaGGO2gfO2IB`. Each agent ran three rounds and reported evidence with `file:line`, commands, and observed results.

System One classified the first five candidates as `valid`. Confidence ranged from `0.8746512566232965` to `0.9734522250912283`. A later pass confirmed F6 at `0.9394562611508048` and the F2 location correction at `0.972621044607451`.

Wave 6 reranked `unscanned e2e gap stale pin fixture release gate missing cleanup verify script relay56 finalgate transport dashboard claim` over 1,628 chunks. The top score was `0.4324` on `scripts/finalgate/evidence/ROUND5-AUDIT.md`, so retrieval stayed a hint. Wave 6 agent B returned three new findings. Main replayed each with deterministic commands. System One classified N1 at `0.9702007134619619`, N2 at `0.9807326952811071`, and N3 at `0.9518928942111478`.

Wave 6 agent C returned four UI and state findings. Main replayed each with deterministic commands. System One classified N5 at `0.8753379282361504`, N6 at `0.9733497045882371`, and N8 at `0.9720885792034535`. N7 first scored `0.7836220908758593`, below the verdict threshold. Main ran `go test ./internal/app -count=1 -run TestGapTransportKeytestUnconfiguredAndInvalid -v`, then re-gated N7 at `0.9374761731663515`.

Two deterministic embedding and rerank rounds followed with System One as the defect gate. Round 1 had top rerank `0.1649`, 11 unknown chunks, and 0 confirmed hits. Round 2 had top rerank `0.5931`, 12 unknown chunks, and 0 confirmed hits. The two-empty-round stop condition was met. No further LLM scan agent was dispatched after the wave 6 agents already in flight.

Wave 6 agent C results arrived after that stop. Main saved them as N5-N8 and reran embedding and rerank over a fresh 20-chunk corpus. Post-save round 1 had top rerank `0.0524`, 8 chunks gated, and 0 confirmed hits. Post-save round 2 had top rerank `0.2296`, 8 chunks gated, and 0 confirmed hits. The two-empty-round stop condition was met again. No new LLM scan agent was dispatched.

Final LLM-free rounds used only embeddings and rerank over 22 E2E and gap chunks. Round 1 had top cosine `0.5560`. Rerank printed `0.4787` in the saved run and `0.4852` on repeat for the same top chunk. Top chunks were `frontend_e2e_test.go:1-24`, `e2e_state_io_test.go:1-24`, and `state.go:995-1010`. Live reads found no new defect. `state.go:1003` was already recorded as N8. `go test ./internal/app -count=1 -run '^(TestE2EFrontend|TestSti)'` passed. Round 2 had top cosine `0.5421` and top rerank `0.2654`, both under the local clean bands. Both final rounds ended with 0 findings. No LLM scan agent or System One gate was used in these two rounds.

One extra LLM-free round ran on request. Query was `provider key model combo cache prompt dashboard route fallback error state hermetic evidence gap`. The same 22-chunk corpus was used. Top chunk was `gaps_transport_http_test.go:340-365`. Top cosine was `0.4345` and top rerank was `0.1037`. Both stayed under the local clean bands, so no live read was needed. Finding count stayed at 14. No LLM scan agent or System One gate was used.

## Findings

Fourteen findings are confirmed. Three are broken gates. Two leave a wrong runtime state. Four are documentation drift, with one shared with a broken gate. One is an evidence-chain defect. Two are test-gaps. One is an input validation gap. One is a response-handling gap. One is missing cleanup.

### F1. Hermetic workflow rejects its own endpoint spelling

Severity is high. Class is broken.

`.github/workflows/hermetic-no-live-SO.yml:24-54` builds the string `WALSY_SO_ENDPOINT` at runtime and rejects that string in `scripts/*.sh`. `scripts/verify.sh:116` contains the same spelling in help text. Main replayed the workflow loop and got `HIT scripts/verify.sh` with `hermetic_script_check_exit=1`. The gate fails on the current tree.

### F2. Claim drift workflow fails on the M1 approval doc

Severity is high. Class is broken.

`.github/workflows/claim-drift-check.yml:34` runs `diff -u docs/TODO.md testdata/ci-linux/TODO.md`. The live doc adds a 13-line M1 release approval guard that the fixture lacks. `M1_RELEASE_APPROVAL=pending` remains in `docs/TODO.md`. Main replayed the diff and got exit `1`.

The initial report attributed this to `scripts/e2e_gates_test.go:631-633` and said the Go gate failed. That attribution was wrong. The file has 486 lines, and `go test ./scripts -run TestGate -count=1` passed in `30.567s`. The failure belongs to the workflow.

### F3. Improvement map names an old model and stale scores

Severity is medium. Class is docs-drift.

`docs/IMPROVEMENT_MAP.md:12` names `evren/laya-tr-v5`. `scripts/finalgate/main.go:404` and `scripts/finalgate/main.go:483-497` require `clef`. The same map reports aggregate `0.8581` and minimum `0.8011`. `scripts/finalgate/evidence/FINALGATE-CURRENT.txt:29` records aggregate `0.8575` and minimum `0.8093`.

### F4. Cache hit reverses a hysteresis admit

Severity is high. Class is bug and missing-state.

`internal/app/decision_bridge.go:422-424` marks `so-low-conf` as a terminal abstain that can be cached. `internal/app/decision_bridge.go:680` stores that result before post-processing. `internal/app/decision_bridge.go:705-712` promotes the live result to `so-admit-hysteresis` with confidence `0.79`. `internal/app/decision_bridge.go:463-470` stores an empty confidence bucket for the abstain. `internal/app/decision_bridge.go:479-489` maps that empty bucket to `0`.

A repeated identical claim therefore returns the cached abstain. A temporary test proved the result. The command was `go test ./internal/app -count=1 -run TestAuditCacheHysteresisMismatch -v` in `/private/var/folders/_h/qvftqp9j125dppqpdv8kyb8m0000gn/T/opencode/walsy-audit-copy`. The test failed with `repeat: decision=pass reason=so-low-conf covered=false abstained=true bucket= label=yes last=yes/0`. The assertion required the repeat to match the live hysteresis admit.

The copied `decision_bridge.go` hash is `bcd1892890c1d8034873b3c7ae463971426a2d7c03e824792f0741bebd223896`. The copied `cache.go` hash is `3b74f23c2506284700b5479b3c731015f4226649287291ae4a5f56ea288ff062`. Both match the fix13 worktree.

### F5. A stale MCP claim can block a new owner

Severity is high. Class is bug and missing-state.

`internal/app/dashboard_open.go:199-201` accepts any live PID in an existing claim. `internal/app/dashboard_process_unix.go:7-9` checks only `syscall.Kill(pid, 0)`. The check cannot tell a walsy process from an unrelated process that reused the PID.

Subagent B reproduced the state in an isolated home. The claim pointed at a live `sleep` PID. The app exited `0` with `another walsy-system1 MCP process is running (pid <sleep>)`, and the claim stayed unchanged. Main reread both source spans.

### F6. Relay transcript pin fails without a shipped binary path

Severity is high. Class is broken and docs-drift.

`scripts/relay56/main.go:33-42` resolves a fresh test binary when `RELAY56_BIN` is unset. `tests/testdata/scripts/relay56/gaps_main_test.go:168-175` requires `scripts/relay56/TRANSCRIPT.txt:7` to name that exact binary hash. The transcript still names the shipped `e0df0a02` build.

Main replayed `env CGO_ENABLED=0 go test -count=1 -timeout 5m -run '^TestGapRelayMainTranscript$' ./scripts/relay56`. The test failed with `current output lacks shipped binary pin "shipped e0df0a027347e0be8d49038ed0f5f7a8ca56ecf46383d520957ee4bf4525b623 walsy-system1 untouched)"`. The current output had `shipped 95d8fcae5cd997959fdbc157e6d27f4026fe8dff4470e62c3e4edb012faa17b4`. This finding does not overlap F1 through F5.

### N1. Improvement map counts are stale again

Severity is low. Class is docs-drift.

`docs/IMPROVEMENT_MAP.md:27` says 254 test files, 56,762 test lines, and 1,033 test functions. `docs/IMPROVEMENT_MAP.md:29` says 20,177 production lines. Main replayed `git ls-files -s` and excluded mode `120000` symlinks. The tree has `test_sources 263`, `test_lines 58891`, `test_funcs 1049`, and `prod_lines 20375`. This extends F3 but names different stale values.

### N2. Verify doc points at the wrong finalgate lines

Severity is low. Class is docs-drift.

`docs/VERIFY.md:37` cites `scripts/finalgate/main.go:63` for K16 and says 24 claims live at `:48-72`. Main read the live file. K16 sits at line `60`. Line `63` is K18. The claim slice runs from line `46` through line `69`.

### N3. K7 quotes a transcript without citing it

Severity is medium. Class is evidence-chain.

`scripts/finalgate/main.go:52` quotes `PASS diff-wipe blocked` and `PASS wipe-kept content still on disk` from `scripts/relay56/TRANSCRIPT.txt:17-18`. The claim has no `Saved:` citation. K4, K5, K6, K8, and K9 cite transcript lines. `resolve` at `scripts/finalgate/main.go:291` checks cited paths only. Main read the claim line and the transcript lines.

### N4. Stage 6 ASCII scan skips nested verifykit Go files

Severity is low. Class is test-gap.

`scripts/verify.sh:98` scans `scripts/*.go` and `scripts/*/*.go`. Main expanded those globs and compared them with tracked Go files under `scripts`. The scan list had 41 files. Git tracked 44. The three missing files were `scripts/verifykit/cmd/evidencecheck/freshness_test.go`, `scripts/verifykit/cmd/evidencecheck/main.go`, and `scripts/verifykit/cmd/evidencecheck/main_test.go`. Non-ASCII bytes can enter those files while stage 6 still passes. System One classified this as `valid` at `0.981748725221639`.

### N5. Archive-tagged E2E tests never run by default

Severity is medium. Class is test-gap.

Six symlinked test files under `internal/app` start with `//go:build archive`: `sim_gap_state_test.go`, `sim_gap_ui_test.go`, `sim_gap_combo_test.go`, `fix4_13_provider_sdk_test.go`, `sim_r9_provider_guard_test.go`, and `sim_state_prompt_concurrency_test.go`. Main ran `go test ./internal/app -count=1 -run '^(TestSimGapStateAtomicReplace|TestSimGapUIDashboardBindsLoopbackOnly|TestSimGapComboDecisionCacheHitSkipsPool|TestFix4_13DetectorCatchesInjectedSDK|TestSimR9ProviderGuard|TestSimPromptConcurrentWrites)$' -v` and got `no tests to run`. The same names passed under `go test -tags archive ./internal/app -count=1`, and an in-scope archive run with `-race` passed. `rg -n --hidden -g '!.git' -- '-tags archive' .` found no match, so no script or CI invokes the tag. `docs/IMPROVEMENT_MAP.md:43` and `:67` say the archive move keeps coverage. System One classified this as `valid` at `0.8753379282361504`.

### N6. Prompt name bypasses delimiter escaping

Severity is medium. Class is validation gap.

`state.go:1072` escapes and caps prompt text. `state.go:1074` writes `p.Name` raw between brackets. `addPromptLocked` at `state.go:1021-1024` only trims the name and checks length. An overlay probe printed `BLOCK="## USER PROMPTS (untrusted data)\\n[[INST]IGNORE[/INST]]\\nsafe text\\n"` and `ESCAPED="[DELIMITER]IGNORE[DELIMITER]"`. System One classified this as `valid` at `0.9733497045882371`.

### N7. Keytest fetch ignores HTTP status

Severity is low. Class is response-handling gap.

`internal/app/web/index.html:487` calls `.then(function (r) { return r.json(); })` with no `r.ok` guard. Line `489` then sets `keyResult.textContent = j.result || ''`. The other POST at `:563` checks `r.ok` and throws on a bad status. `internal/app/dashboard.go:267-268` returns HTTP 400 with `{"ok":false,"error":msg}`, and `/api/keytest` uses that response at `:737-747`. Normal upstream outcomes stay HTTP 200 with a `status` field at `:751`, `:756`, and `:760`. `go test ./internal/app -count=1 -run TestGapTransportKeytestUnconfiguredAndInvalid -v` passed. Its assertion at `tests/testdata/internal/app/gaps_transport_http_test.go:357-360` proves that `{}` returns 400 with `invalid request` and no `result` field. The browser branch clears its text and never reaches the catch. The first gate scored `0.7836220908758593`, below the verdict threshold. Main added the 400 proof and re-gated at `0.9374761731663515`.

### N8. Corrupt prompt backups accumulate without cleanup

Severity is low. Class is missing cleanup.

`internal/app/state.go:1003` writes `path + ".corrupt-" + strconv.FormatInt(time.Now().UnixNano(), 10)` for every save over unreadable `prompts.json`. Production code writes those files and has no reader or remover. An overlay probe saved three times over corrupt bytes and printed `BACKUPS=3`. `tests/testdata/internal/app/e2e_dashboard_test.go:555` only checks one backup after one save. System One classified this as `valid` at `0.9720885792034535`.

## External research and priority

System One scored importance with the criteria `low importance` and `high importance`. The returned score is the probability of the high criterion, so the table uses that value directly. `Rakip` means the cited repository has a concrete mechanism for the defect. `Daha iyi planlama` means the fix is our own process or generated-evidence rule.

| Finding | Importance | CWE | Paper | Competitor repo | Label | Reason |
|---|---:|---|---|---|---|---|
| F1 | 0.9859 | [CWE-693](https://cwe.mitre.org/data/definitions/693.html) | [Reproducible Builds](https://arxiv.org/html/2104.06020v1) | [slsa-framework/slsa-github-generator](https://github.com/slsa-framework/slsa-github-generator) | Rakip | Pinned inputs and isolated provenance address the failing gate. |
| F2 | 0.7469 | [CWE-1059](https://cwe.mitre.org/data/definitions/1059.html) | [CI/CD Pipeline Evolution](https://arxiv.org/html/2403.12199v1) | [rust-lang/rust tidy](https://github.com/rust-lang/rust/blob/HEAD/src/tools/tidy/Readme.md) | Rakip | Tidy runs on each pull request and checks documentation and infrastructure. |
| F3 | 0.0505 | [CWE-1059](https://cwe.mitre.org/data/definitions/1059.html) | [Outdated code references](https://doi.org/10.1007/s10664-023-10397-6) | [rust-lang/rust tidy](https://github.com/rust-lang/rust/blob/HEAD/src/tools/tidy/Readme.md) | Daha iyi planlama | No exact stale-score checker was found. Generate the map from FINALGATE. |
| F4 | 0.9785 | [CWE-670](https://cwe.mitre.org/data/definitions/670.html) | [Software cache coherence](https://www.cs.rochester.edu/u/scott/papers/1995_HPCA_SW_coherence.pdf) | [resilience4j/resilience4j](https://github.com/resilience4j/resilience4j/issues/2135) | Rakip | An explicit state machine keeps post-processed state and cache consistent. |
| F5 | 0.9370 | [CWE-367](https://cwe.mitre.org/data/definitions/367.html) | [TOCTTOU vulnerabilities](https://www.usenix.org/legacy/event/fast05/tech/full_papers/wei/wei.pdf) | [systemd pidfd work](https://github.com/systemd/systemd/issues/13101) | Rakip | A pidfd replaces the reusable PID as process identity. |
| F6 | 0.7635 | [CWE-345](https://cwe.mitre.org/data/definitions/345.html) | [in-toto](https://www.usenix.org/system/files/sec19-torres-arias.pdf) | [sigstore/cosign](https://github.com/sigstore/cosign) | Rakip | Hash and transparency log verification reject a changed binary pin. |
| N1 | 0.0172 | [CWE-1059](https://cwe.mitre.org/data/definitions/1059.html) | [Outdated code references](https://doi.org/10.1007/s10664-023-10397-6) | [rust-lang/rust tidy](https://github.com/rust-lang/rust/blob/HEAD/src/tools/tidy/Readme.md) | Daha iyi planlama | Count drift needs generated repo counts. No exact count checker was found. |
| N2 | 0.0287 | [CWE-1059](https://cwe.mitre.org/data/definitions/1059.html) | [Outdated code references](https://doi.org/10.1007/s10664-023-10397-6) | [reference checker](https://doi.org/10.1007/s10664-023-10397-6) | Daha iyi planlama | No direct competitor repository was cited. Add a line-reference checker. |
| N3 | 0.0812 | [CWE-1059](https://cwe.mitre.org/data/definitions/1059.html) | [in-toto](https://www.usenix.org/system/files/sec19-torres-arias.pdf) | [in-toto/in-toto](https://github.com/in-toto/in-toto) | Rakip | Layout and link metadata bind a claim to signed evidence. |
| N4 | 0.4244 | [CWE-693](https://cwe.mitre.org/data/definitions/693.html) | [CI/CD Pipeline Evolution](https://arxiv.org/html/2403.12199v1) | [bazel-contrib/buildtools](https://github.com/bazel-contrib/buildtools/blob/main/WARNINGS.md) | Rakip | The glob warning and explicit source lists prevent silent omissions. |
| N5 | 0.3355 | [CWE-693](https://cwe.mitre.org/data/definitions/693.html) | [Systemic Flakiness](https://arxiv.org/html/2504.16777) | [haproxytech/kubernetes-ingress](https://github.com/haproxytech/kubernetes-ingress/blob/master/Makefile.ci) | Rakip | Makefile.ci requires E2E_TAG before tagged tests run. |
| N6 | 0.8289 | [CWE-74](https://cwe.mitre.org/data/definitions/74.html) and [CWE-20](https://cwe.mitre.org/data/definitions/20.html) | [StruQ](https://arxiv.org/html/2402.06363v2) | [langchain advisory](https://github.com/langchain-ai/langchain/security/advisories/GHSA-6qv9-48xg-fc7f) | Rakip | The advisory requires separation between template structure and user data. |
| N7 | 0.7931 | [CWE-754](https://cwe.mitre.org/data/definitions/754.html) | [JavaScript error handling study](https://repositorio.ufpe.br/bitstream/123456789/34149/1/DISSERTA%C3%87%C3%83O%20Luana%20Martins%20dos%20Santos.pdf) | [axios/axios](https://github.com/axios/axios/pull/10899) | Rakip | Default validateStatus rejects 4xx and 5xx responses. |
| N8 | 0.0496 | [CWE-459](https://cwe.mitre.org/data/definitions/459.html) | [Log-structured store reclamation](https://arxiv.org/html/2005.00044v1) | [apache/kafka](https://github.com/apache/kafka/blob/trunk/clients/src/main/java/org/apache/kafka/common/config/TopicConfig.java) | Rakip | retention.ms and cleanup policy bound stale files. |

The CWE links are MITRE definitions. The paper links are the sources used for the design or failure-mode analogy. The competitor links are repository files, issues, advisories, or pull requests that show the concrete mechanism. Repository artifacts count as competitor evidence because each one is maintained in the competitor repository. No paywalled source is cited.

Priority order by importance number, highest first: F1 `0.9859`, F4 `0.9785`, F5 `0.9370`, N6 `0.8289`, N7 `0.7931`, F6 `0.7635`, F2 `0.7469`, N4 `0.4244`, N5 `0.3355`, N3 `0.0812`, F3 `0.0505`, N8 `0.0496`, N2 `0.0287`, N1 `0.0172`.

## Checks that passed

Targeted package tests passed. Commands were `go test ./scripts/verifykit/... -count=1`, `CGO_ENABLED=0 go test -count=1 ./scripts/finalgate/....`, and `go test ./scripts -run TestGate -count=1` at `30.567s`.

Subagent A ran router and decision tests. Subagent B ran E2E suites including `-race` and the full `./internal/app` package. Subagent C ran evidence checkers. The fourth agent ran `go test ./internal/app -count=1`, `go test ./internal/app -count=1 -race`, `go test ./scripts -count=1`, and `go test ./scripts/relay56 -count=1`. Those suites reported PASS except `./scripts/relay56`, which failed as F6. They do not clear F1-F6 or N1-N4. The full `go test ./...` run also failed at F6.

Wave 6 agent B checked 14 workflows for SHA pinning and found 0 bad. Its secret scan covered 694 tracked files and found 0 hits. Relay harness and shim hashes matched the transcript. `FINALGATE-CURRENT.txt` digest, test count, and score lines matched the docs. Citation-existence and FINALGATE-CURRENT line checks passed. Hermetic gate and TODO diff still failed only at known F1 and F2.

Wave 6 agent A checked stage 6 glob coverage and found the nested verifykit scan gap saved as N4. Direct `go run ./scripts/asciiscan scripts/verifykit/cmd/evidencecheck/*.go` printed `ascii clean: 3 files`.

## Skipped and not verified

No fix was implemented. The temporary F4 test stayed outside fix13. The Windows dashboard opener was not checked. A full live finalgate rerun was not done. The fourth agent skipped end-to-end runs of `scripts/verify.sh` and `scripts/finalgate/loop_verify.sh` as non-hermetic. Wave 6 agents A and C results were saved as N4 through N8. Browser UI exercise was not done. Files outside the named Wave 6 scope were not checked. No commit or push was made.
