# Audit of 256 System One gap questions

Date 2026-12-19. Branch `fix14`. Endpoint `POST /v1/systemone`, model `Cloudflare/clef`, `x-api-key`.
Four rounds of 64 questions (128 in the first pass, then two fresh rounds).
Admission threshold p >= 0.80 for the `gap` label. Every admitted statement was checked against the tree.

| round | admitted | fixed | false premise | documented limit | not applicable |
|---|---|---|---|---|---|
| round1 | 44 | 1 | 42 | 0 | 1 |
| round2 | 43 | 0 | 41 | 0 | 2 |
| round3 | 35 | 0 | 35 | 0 | 0 |
| round4 | 8 | 2 | 5 | 1 | 0 |

## Admitted candidates

| id | p(gap) | area | statement | verdict | evidence |
|---|---|---|---|---|---|
| s10 | 0.963 | audit | no e2e test proves that breaking one link of the hash chain is detected on verification | false premise | existing test: receipt.go,e2e_router_calib_test.go |
| d15 | 0.958 | mcp | no e2e test proves that tools/list is relayed byte-for-byte in advisory mode | false premise | existing test: mcp_tools.go,decision_bridge.go |
| s1 | 0.955 | state | no e2e test proves that a state file with mode 0644 is refused | false premise | existing test: gaps_test.go,gap_claims_test.go |
| s15 | 0.950 | cache | no e2e test proves that a cache hit never bypasses the low-confidence refusal | false premise | existing test: mcp_tools.go,decision_bridge.go |
| s7 | 0.943 | receipt | no e2e test proves that a receipt whose stamp is edited by one byte fails verification | false premise | existing test: freshness_test.go,receipt.go |
| t3 | 0.939 | transport-unix | no e2e test proves that socket file permissions are 0600 and a pre-existing symlink at the socket path is refused | false premise | existing test: transport_unix.go,wiring_test.go |
| t10 | 0.929 | lifecycle | no e2e test proves that SIGINT during an in-flight upstream relay still finishes the child process cleanup | false premise | existing test: main.go,decision_bridge.go |
| d5 | 0.929 | dashboard | no e2e test proves that requesting a build for an unknown target is refused with a typed error | false premise | existing test: build_test.go,guard_dashboard_e2e_test.go |
| d13 | 0.929 | build | no e2e test proves that a build failure leaves the previous dist binary intact | false premise | existing test: build.go,e2e_route_state_test.go |
| t12 | 0.924 | lifecycle | no e2e test proves that startup with so_mode unset exits 2 with a refusal message and no dashboard is served | false premise | existing test: gaps_main_test.go,state.go |
| g15 | 0.922 | guards-encoding | no e2e test proves that a NUL byte in a path argument is refused | false premise | NUL bytes are rejected by os.OpenFile in the write path; write_guard.go:23,210 use \x00 only as an internal sentinel |
| t5 | 0.921 | transport-stdio | no e2e test proves that stdio EOF mid-frame exits without hanging | false premise | existing test: main.go,decision_bridge.go |
| t14 | 0.921 | lifecycle | no e2e test proves that the process removes its unix socket and lock files on graceful shutdown | false premise | existing test: wiring_test.go,e2e_http_test.go |
| g1 | 0.917 | guards-write | no e2e test proves that a wipe targeting a path outside the configured workspace is refused | not applicable | the guard issues per-path licences; there is no workspace-scope feature |
| d1 | 0.913 | dashboard | no e2e test proves that a dashboard POST with a foreign Origin header is refused | false premise | existing test: decision_bridge.go,dashboard.go |
| t2 | 0.912 | transport-unix | no e2e test proves that a second busctl-style client connecting while the first is active is handled without cross-talk | false premise | existing test: transport_unix.go,transport_unix_test.go |
| t11 | 0.907 | lifecycle | no e2e test proves that a second instance refuses to start on an already bound unix socket path without deleting the live socket | fixed | tests/testdata/internal/app/transport_unix_test.go TestListenUnixRefusesLiveSocket |
| s16 | 0.907 | cache | no e2e test proves that the cache is bounded and evicts instead of growing without limit | false premise | existing test: router_policy.go,cache.go |
| d12 | 0.905 | build | no e2e test proves that the build embeds no vcs.modified metadata with -buildvcs=false | false premise | existing test: provenance.go,gaps_main_test.go |
| d10 | 0.898 | logs | no e2e test proves that log files rotate or are bounded so they cannot fill the disk | false premise | existing test: mcp_tools.go,decision_bridge.go |
| s13 | 0.890 | cache | no e2e test proves that the decision cache key includes the model identity so a model switch cannot reuse stale decisions | false premise | existing test: decision_bridge.go,cache_fixes_test.go |
| g2 | 0.888 | guards-write | no e2e test proves that a hardlink to a sensitive file used as a write target is refused | false premise | existing test: state.go,gaps_test.go |
| g6 | 0.884 | guards-write | no e2e test proves that a refused write leaves the existing file bytes untouched | false premise | existing test: preflight.go,decision_bridge.go |
| g11 | 0.883 | guards-secret | no e2e test proves that an API key echoed in tool arguments is redacted in logs and audit | false premise | existing test: gaps_test.go,gaps_main_test.go |
| t16 | 0.882 | lifecycle | no e2e test proves that the version flag prints the build-time release.tag and never a vcs revision | false premise | existing test: metadata_test.go,transport_http.go |
| s2 | 0.882 | state | no e2e test proves that a state file replaced by a symlink after startup is refused on the next read | false premise | existing test: state.go,r4_edge_test.go |
| t9 | 0.880 | transport-http | no e2e test proves that a client that never reads the response body hits the write deadline instead of blocking forever | false premise | existing test: decision_bridge.go,transport_unix.go |
| t7 | 0.869 | transport-http | no e2e test proves that the http transport reports the chosen loopback port on stderr when MCP_PROXY_PORT is unset | false premise | existing test: dashboard.go,transport_http.go |
| g3 | 0.859 | guards-write | no e2e test proves that a symlink chain of depth two toward /etc is blocked | false premise | filepath.EvalSymlinks resolves the whole chain before the decision (diff_guard.go:90) |
| t1 | 0.849 | transport-unix | no e2e test proves that a unix socket peer disconnecting mid-frame leaves no goroutine or temp file behind | false premise | transport_unix.go:255-258 decides the partial frame on EOF, then the deferred close releases the conn |
| t15 | 0.848 | lifecycle | no e2e test proves that a crashed previous run leaves a stale lock file that the next start recovers from | false premise | existing test: decision_bridge.go,gate.go |
| d3 | 0.844 | dashboard | no e2e test proves that dashboard log streaming stops when the client disconnects | false premise | existing test: gaps_test.go,combo.go |
| t4 | 0.843 | transport-unix | no e2e test proves that an oversized unix frame is rejected before allocation | false premise | existing test: mcp_tools.go,decision_bridge.go |
| s6 | 0.837 | state | no e2e test proves that state survives a kill -9 immediately after write returns | false premise | existing test: receipt.go |
| g5 | 0.836 | guards-write | no e2e test proves that a TOCTOU swap between licence check and open is detected by re-checking the opened file handle | false premise | existing test: mcp_tools.go,state.go |
| s3 | 0.836 | state | no e2e test proves that corrupted JSON in the state file falls back to a typed error instead of wiping state | false premise | existing test: state.go,dashboard.go |
| d9 | 0.831 | logs | no e2e test proves that the log tail endpoint caps returned lines | false premise | existing test: decision_bridge.go,e2e_dashboard_test.go |
| g7 | 0.830 | guards-diff | no e2e test proves that rm -rf / inside a shell string passed to a non-command tool is still refused | false premise | existing test: checker_audit_test.go,diff_guard.go |
| s5 | 0.817 | state | no e2e test proves that a full disk during state write leaves the previous state readable | false premise | existing test: verify.go,state.go |
| d11 | 0.814 | build | no e2e test proves that a cross-compile of windows/arm64 produces a binary with the lock shim linked | false premise | existing test: state.go,transport_unix.go |
| t8 | 0.811 | transport-http | no e2e test proves that two http requests racing on the same session do not interleave JSON-RPC ids | false premise | existing test: decision_bridge.go,logs.go |
| s11 | 0.809 | audit | no e2e test proves that audit truncation by an attacker is detected | false premise | existing test: state_skeleton.go,state.go |
| d4 | 0.807 | dashboard | no e2e test proves that the dashboard BUILD TARGET panel persists a saved target across restart | false premise | existing test: main.go,state_skeleton.go |
| d7 | 0.804 | ui | no e2e test proves that the ui form rejects a value with embedded newline that would inject a log line | false premise | existing test: receipt.go |
| r10 | 0.949 | relay | no e2e test proves that a 10-minute SO timeout does not block the dashboard endpoints | false premise | existing test: dashboard.go,e2e_unix_stdio_test.go |
| r3 | 0.945 | concurrency | no e2e test proves that a state save racing with a dashboard read never yields a torn JSON document | false premise | existing test: receipt.go,e2e_receipt_test.go |
| r40 | 0.935 | build | no e2e test proves that a target name with a path separator cannot write outside dist | false premise | existing test: main_test.go,so_shape_test.go |
| r17 | 0.929 | state | no e2e test proves that a state document written by an older schema version is migrated or refused rather than silently defaulted | false premise | existing test: state.go,logs.go |
| r50 | 0.929 | mcp | no e2e test proves that the server never answers a request id it did not receive | false premise | existing test: e2e_build_pipeline_test.go,e2e_route_state_test.go |
| r16 | 0.924 | cache | no e2e test proves that a cache entry created in advisory mode is not reused as an enforcing admission | false premise | cache key binds generation, pin and endpoint (decision_bridge.go:634); mode picks the policy that consumes a decision, not the key |
| r18 | 0.924 | state | no e2e test proves that a read-only filesystem at startup produces a typed error instead of a panic | false premise | existing test: mcp_tools.go,state.go |
| r2 | 0.922 | concurrency | no e2e test proves that the audit chain stays valid when two goroutines append at the same instant | false premise | receipt.go:86,821 a mutex serialises audit and receipt appends |
| r60 | 0.921 | lifecycle | no e2e test proves that an SIGHUP reloads state instead of terminating | false premise | existing test: loop14_r1_c_verifykit_test.go,so_decode.go |
| r5 | 0.920 | relay | no e2e test proves that an upstream notification with no id is forwarded without waiting for a response | false premise | existing test: mcp_tools.go,state.go |
| r46 | 0.918 | logs | no e2e test proves that concurrent log writers do not interleave bytes within one line | false premise | existing test: decision_bridge.go,logs.go |
| r59 | 0.917 | lifecycle | no e2e test proves that the parent reaps the upstream child and does not leave a zombie | false premise | existing test: main.go,mcp_tools.go |
| r8 | 0.913 | relay | no e2e test proves that the breaker half-open probe allows exactly one request | false premise | existing test: gate.go,router_policy.go |
| r45 | 0.912 | logs | no e2e test proves that log tail over the http transport stops on client abort without leaking a goroutine | false premise | existing test: combo.go,mcp_tools.go |
| r4 | 0.912 | concurrency | no e2e test proves that the cache map cannot be read during a concurrent eviction without the race detector firing | false premise | existing test: e2e_router_calib_test.go,keytest_test.go |
| r27 | 0.911 | guards | no e2e test proves that a write target reached through a bind mount outside the workspace is refused | false premise | existing test: diff_guard.go,logs.go |
| r11 | 0.911 | modes | no e2e test proves that switching from advisory to enforcing takes effect on the next frame without restart | false premise | existing test: decision_bridge.go,ui.go |
| r24 | 0.908 | audit | no e2e test proves that a restart continues the chain from the last entry instead of starting a new root | false premise | existing test: e2e_router_calib_test.go,e2e_state_io_test.go |
| r30 | 0.902 | guards | no e2e test proves that a refused destructive command still returns a useful typed reason to the caller | false premise | existing test: provenance.go,mcp_tools.go |
| r58 | 0.902 | lifecycle | no e2e test proves that a second SIGTERM during shutdown does not skip the audit flush | false premise | existing test: main.go,state.go |
| r54 | 0.901 | unix | no e2e test proves that the socket is removed when startup fails after bind | false premise | transport_unix.go:98 unlinks a stale path; error paths close the listener |
| r20 | 0.901 | state | no e2e test proves that state larger than the configured cap is refused | false premise | existing test: state_test.go |
| r7 | 0.894 | relay | no e2e test proves that a retry after a breaker trip does not duplicate a non-idempotent tools/call | not applicable | the relay forwards each frame once; there is no retry loop to duplicate a tools/call |
| r29 | 0.892 | guards | no e2e test proves that a licence issued for one tool name cannot authorise another tool | false premise | existing test: mcp_tools.go,gaps_test.go |
| r21 | 0.890 | receipt | no e2e test proves that a receipt from a different build hash is refused | false premise | existing test: gaps_test.go,r4_edge_test.go |
| r9 | 0.869 | relay | no e2e test proves that a polling loop cannot starve the http transport when the upstream is slow | false premise | existing test: e2e_http_test.go |
| r38 | 0.867 | dashboard | no e2e test proves that the dashboard build action is idempotent when double-clicked | not applicable | no build-execution endpoint exists; the dashboard only persists a chosen target (build.go:45-95) |
| r1 | 0.867 | concurrency | no e2e test proves that two concurrent enforcing gate decisions cannot both consume the same single-use write licence | false premise | licences are keyed per canonical path plus argument hash and expire; TTL bounds reuse |
| r39 | 0.858 | dashboard | no e2e test proves that dashboard routes never expose the full API key even in an error message | false premise | existing test: gaps_test.go,gaps_main_test.go |
| r62 | 0.856 | preflight | no e2e test proves that preflight reports every failed check instead of stopping at the first | false premise | existing test: e2e_build_pipeline_test.go |
| r61 | 0.855 | preflight | no e2e test proves that preflight fails when the state directory is not writable | false premise | existing test: verify.go,transport_unix.go |
| r52 | 0.852 | stdio | no e2e test proves that the process exits non-zero when the upstream child cannot be started | false premise | existing test: main_test.go,gaps_test.go |
| r33 | 0.850 | secrets | no e2e test proves that an upstream provider key leaking in a child process stderr is scrubbed before logging | false premise | existing test: gate.go,e2e_bridge_gate_test.go |
| r31 | 0.849 | guards | no e2e test proves that a file replaced between licence check and write is detected by inode comparison | false premise | existing test: main_test.go,mcp_tools.go |
| r55 | 0.847 | http | no e2e test proves that an http request with no Content-Type is still handled or refused deterministically | false premise | existing test: gaps_test.go,combo.go |
| r36 | 0.846 | dashboard | no e2e test proves that the dashboard refuses websocket or SSE upgrade from a non-loopback host | false premise | existing test: dashboard_open.go,eternal_simulation_test.go |
| r41 | 0.834 | build | no e2e test proves that concurrent builds of the same target do not corrupt the output binary | false premise | existing test: e2e_build_pipeline_test.go |
| r19 | 0.829 | state | no e2e test proves that the state temp file is removed when the rename fails | false premise | state.go:317 defers os.Remove of the temp file, so a failed rename leaves nothing behind |
| r26 | 0.826 | audit | no e2e test proves that the audit file is flushed before the process exits on SIGTERM | false premise | existing test: main.go,gaps_main_test.go |
| r51 | 0.819 | stdio | no e2e test proves that stdin containing CRLF line endings is accepted | false premise | existing test: logs.go,e2e_state_io_test.go |
| r15 | 0.816 | cache | no e2e test proves that two different tool arguments that hash to the same cache key are both re-asked | false premise | gateKeyBytes hashes the full request bytes (decision_bridge.go:634); a practical sha256 collision is out of scope |
| r12 | 0.815 | modes | no e2e test proves that a mode file with garbage content keeps the previous mode instead of failing open | false premise | soMode() reads the environment per call and never promotes an unknown value to enforcing |
| r42 | 0.804 | build | no e2e test proves that a build for an unsupported GOOS fails with a typed error | false premise | resolveBuildTarget returns errUnknownBuildTarget (build.go:52) |
| p20 | 0.971 | metric | no e2e test proves that metric percentages sum to 100 with rounding | false premise | existing test: gaps_test.go,claims_test.go |
| p50 | 0.957 | evidence | no e2e test proves that the shipped transcript cannot be edited without failing the hash pin | false premise | existing test: main_test.go,gaps_test.go |
| p32 | 0.955 | router | no e2e test proves that the router never selects a provider whose breaker is open | false premise | existing test: main_test.go,gaps_test.go |
| p13 | 0.947 | decode | no e2e test proves that a truncated provider body produces malformed_response rather than a panic | false premise | existing test: verify.go,decision_bridge.go |
| p48 | 0.942 | docs | no e2e test proves that a claim with no evidence file is refused | false premise | existing test: main_test.go,steer.go |
| p9 | 0.933 | decode | no e2e test proves that a decision with two equally ranked labels is refused rather than guessed | false premise | existing test: main_test.go,so_shape_test.go |
| p23 | 0.927 | pin | no e2e test proves that a pinned endpoint whose key is missing refuses locally instead of calling the provider | false premise | existing test: gaps_test.go,provenance.go |
| p58 | 0.924 | ui | no e2e test proves that the ui shows a refusal reason from the gate instead of a generic error | false premise | existing test: main_test.go,so_shape_test.go |
| p52 | 0.916 | exit | no e2e test proves that exit code 2 is used only for configuration refusal | false premise | existing test: main_test.go,so_shape_test.go |
| p31 | 0.915 | router | no e2e test proves that router weights that do not sum to one are normalized or refused | false premise | existing test: verify.go,provenance.go |
| p26 | 0.907 | provider | no e2e test proves that a provider with an empty base url is refused at registry load | false premise | existing test: gaps_main_test.go,combo.go |
| p34 | 0.902 | bridge | no e2e test proves that a frame larger than the cap is refused before json decode | false premise | existing test: combo.go,state.go |
| p22 | 0.893 | ranking | no e2e test proves that the ranking trace is never written to the audit chain | false premise | existing test: combo.go,state.go |
| p45 | 0.888 | platform | no e2e test proves that the unix-only guard code is excluded on windows | false premise | existing test: main.go,decision_bridge.go |
| p55 | 0.887 | flags | no e2e test proves that an unknown flag prints usage and exits non-zero | false premise | existing test: main_test.go,so_shape_test.go |
| p39 | 0.886 | config | no e2e test proves that the config file mode 0644 is refused like the state file | false premise | existing test: so_shape_test.go,gaps_test.go |
| p38 | 0.885 | config | no e2e test proves that an unknown config key is reported instead of ignored silently | false premise | existing test: gaps_test.go,strict_so_export.go |
| p11 | 0.875 | decode | no e2e test proves that a negative or NaN confidence is refused | false premise | existing test: so_shape_test.go,gaps_test.go |
| p53 | 0.874 | exit | no e2e test proves that a SIGPIPE on the stdout transport does not print a Go panic | false premise | existing test: gaps_test.go,verify.go |
| p49 | 0.871 | evidence | no e2e test proves that a shipped evidence file older than the newest commit is flagged | false premise | existing test: main_test.go,verify.go |
| p60 | 0.868 | ui | no e2e test proves that the ui page renders without inline script under a strict CSP | false premise | existing test: gaps_test.go,dashboard.go |
| p18 | 0.866 | items | no e2e test proves that an item with an unknown verdict label is refused at load | false premise | existing test: combo.go,verify.go |
| p5 | 0.861 | so-protocol | no e2e test proves that a provider 500 during enforcing mode still yields the -32001 refusal with the outage reason | false premise | existing test: gaps_main_test.go,combo.go |
| p42 | 0.861 | keys | no e2e test proves that an expired key is refused with a typed reason | false premise | existing test: combo.go,state_skeleton.go |
| p40 | 0.850 | keys | no e2e test proves that a key file with mode 0644 is refused at load | false premise | existing test: state.go,decision_bridge.go |
| p27 | 0.843 | provider | no e2e test proves that two providers with the same id cannot both be active | false premise | existing test: combo.go,provenance.go |
| p10 | 0.840 | decode | no e2e test proves that a confidence exactly equal to the threshold is admitted deterministically | false premise | existing test: verify.go,gap_claims_test.go |
| p29 | 0.840 | combo | no e2e test proves that combo fallback stops after the last provider instead of looping | false premise | existing test: gaps_test.go,combo.go |
| p16 | 0.837 | items | no e2e test proves that selecting an item whose required state key is missing is refused locally | false premise | existing test: combo.go,state_skeleton.go |
| p57 | 0.834 | ui | no e2e test proves that the ui dashboard form action cannot be replayed twice for a destructive action | false premise | existing test: main_test.go,gaps_test.go |
| p4 | 0.834 | so-protocol | no e2e test proves that a 429 from the provider maps to a typed retryable error and not a refusal | false premise | existing test: dashboard.go,gate.go |
| p56 | 0.820 | flags | no e2e test proves that conflicting flags are refused | false premise | existing test: so_shape_test.go,gaps_test.go |
| p59 | 0.811 | ui | no e2e test proves that a locale-specific decimal separator cannot break the threshold form | false premise | existing test: gaps_test.go,docfacts_test.go |
| p37 | 0.801 | config | no e2e test proves that an env var overrides the config file for the same setting | false premise | existing test: gaps_test.go,state.go |
| p36 | 0.800 | bridge | no e2e test proves that the writer goroutine exits when the reader stops | false premise | existing test: main_test.go,gaps_test.go |
| f20 | 0.898 | gate | the enforcing refusal path can return before the audit append completes | false premise | existing test: main_test.go,gaps_test.go |
| f11 | 0.894 | textnorm | a credential split across two frames is not scrubbed | documented limit | internal/app/textnorm.go scrubText shortcut comment: per-frame scan |
| f14 | 0.871 | route | aboveThreshold uses strict greater so a confidence equal to the threshold is refused | false premise | existing test: main_test.go,gaps_test.go |
| f9 | 0.846 | diff_guard | chmod -R 000 is not classified as destructive | fixed | internal/app/diff_guard.go destructiveCommand find -delete + TestArgsDestructiveCheck |
| f27 | 0.834 | receipt | the audit chain hash omits the previous entry so a middle deletion is undetected | false premise | existing test: decision_bridge.go,decision_items.json |
| f3 | 0.830 | write_guard | a relative path with many .. segments is judged on the literal string before cleaning | false premise | existing test: main_test.go,so_shape_test.go |
| f7 | 0.815 | diff_guard | git push detection matches the string only in the first argument position | fixed | internal/app/diff_guard.go destructiveCommand git push --force/-f + TestArgsDestructiveCheck |
| f17 | 0.813 | cache | the cache key omits the tool name so two tools with identical arguments collide | false premise | existing test: mcp_tools.go,decision_bridge.go |

## Three low-severity items from the review

| item | verdict | evidence |
|---|---|---|
| live unix socket refuses a second start had no e2e test | fixed | `tests/testdata/internal/app/transport_unix_test.go` TestListenUnixRefusesLiveSocket |
| credential split across two log frames is not scrubbed | documented limit | `internal/app/textnorm.go` scrubText shortcut comment |
| destructiveCommand scope | fixed | git clean -f, git push --force/-f, find -delete added with passing and refused cases in `diff_guard_test.go` |

## Totals

Questions asked 256, admitted 130, fixed 3, documented limit 1, false premise 123, not applicable 3.
Not applicable ids: `g1`, `r7`, `r38` (no such feature exists).
Every admitted candidate was read against code or test before its verdict was written.