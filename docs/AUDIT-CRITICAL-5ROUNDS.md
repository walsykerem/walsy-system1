# Critical and major audit: five System One rounds

Date 2026-12-19, branch `fix14`. Endpoint `POST /v1/systemone`, model `Cloudflare/clef`, header `x-api-key`.
Five rounds of 32 questions (160 total), each round aimed at one defect class where a hit would be critical or major.
Admission threshold p(bug) >= 0.80. Every admitted statement was read against the tree; minor coverage or style issues were not counted.

## Round 1: Fail-open in enforcing mode

Admitted 1 of 32. Controls read for the cleared rows: `internal/app/gate.go` (askSOQ 454, soPool 651), `internal/app/route.go` (route 434, routeInner 442), `internal/app/decision_bridge.go` (frame cap 1529), `internal/app/transport_unix.go` (live-daemon probe 88), `internal/app/transport_boundary.go`.

| p(bug) | id | statement | verdict | evidence |
|---|---|---|---|---|
| 0.859 | c16 | a provider timeout is mapped to proceed instead of refusal | documented limit | route.go:540-544 returns a timeout as a pass on purpose (`README`, `docs/AGENT_CONTRACT.md`); enforcing blocks an outage, not a slow answer, so the provider owner, not a remote caller, controls the window |
| 0.799 | c2 | a missing mode file silently yields advisory behaviour even when the environment requests enforcing | no bug | cleared against controls above |
| 0.794 | c1 | enforcement returns a successful tools/call result when the System One endpoint is unreachable in enforcing mode | no bug | cleared against controls above |
| 0.789 | c5 | a batch array containing a tools/call is relayed without per-item enforcement | no bug | cleared against controls above |
| 0.746 | c4 | a tools/call delivered as a JSON-RPC notification (no id) is executed without the enforcing gate | no bug | cleared against controls above |
| 0.714 | c10 | a decision cached for one session is accepted for another session | no bug | cleared against controls above |
| 0.680 | c20 | the dashboard can switch the mode to advisory without an audit entry | no bug | cleared against controls above |
| 0.680 | c28 | the refusal code is a JSON-RPC string instead of -32001 | no bug | cleared against controls above |
| 0.673 | c26 | tools executed from the dashboard do not pass the gate | no bug | cleared against controls above |
| 0.660 | c30 | enforcing mode admits a call whose registry entry is absent | no bug | cleared against controls above |
| 0.638 | c3 | a client-controlled environment variable can downgrade enforcing mode to advisory | no bug | cleared against controls above |
| 0.629 | c7 | a method name with a namespace prefix is treated as unknown and relayed unguarded | no bug | cleared against controls above |
| 0.626 | c9 | a cached admission is reused to allow a call whose arguments differ | no bug | cleared against controls above |
| 0.545 | c6 | a tool name that differs only by case from the registry entry bypasses the local admission | no bug | cleared against controls above |
| 0.473 | c32 | the gate admits a tool call whose arguments are not an object | no bug | cleared against controls above |
| 0.450 | c11 | a request with id null skips the gate and reaches the upstream | no bug | cleared against controls above |
| 0.395 | c13 | an unexpected provider payload is treated as proceed | no bug | cleared against controls above |
| 0.394 | c14 | a threshold of zero in config disables enforcement | no bug | cleared against controls above |
| 0.391 | c29 | two simultaneous enforcing refusals can both be admitted by the licence pool | no bug | cleared against controls above |
| 0.378 | c19 | a decision without any probabilities defaults to the first criterion label | no bug | cleared against controls above |
| 0.366 | c15 | a NaN or out-of-range confidence is admitted | no bug | cleared against controls above |
| 0.353 | c31 | the gate admits when the state JSON fails to parse | no bug | cleared against controls above |
| 0.349 | c18 | a malformed provider body is mapped to proceed | no bug | cleared against controls above |
| 0.314 | c22 | the unix socket is created with mode 0777 | no bug | cleared against controls above |
| 0.289 | c21 | the http transport binds a wildcard address when no port is configured | no bug | cleared against controls above |
| 0.287 | c17 | an HTTP 429 from the provider is mapped to proceed | no bug | cleared against controls above |
| 0.274 | c23 | a socket owned by another uid is accepted | no bug | cleared against controls above |
| 0.268 | c8 | an empty tool name passes the gate | no bug | cleared against controls above |
| 0.249 | c12 | the gate refuses only after the write side effect has already happened | no bug | cleared against controls above |
| 0.232 | c24 | the gate is applied on the stdio path but skipped on the unix path | no bug | cleared against controls above |
| 0.160 | c27 | an enforcing refusal returns the raw provider response to the client | no bug | cleared against controls above |
| 0.126 | c25 | the gate is skipped when the upstream is a local child process | no bug | cleared against controls above |

## Round 2: Write and path guard bypass

Admitted 1 of 32. Controls read for the cleared rows: `internal/app/write_guard.go` (samePath 115, canonicalPath 140, licence checks), `internal/app/diff_guard.go` (destructiveCommand, argsDestructiveCheck 211), `internal/app/textnorm.go` (scrubText 255).

| p(bug) | id | statement | verdict | evidence |
|---|---|---|---|---|
| 0.859 | w1 | a parent directory symlink swapped after canonicalisation lets the write escape the workspace | documented limit | write_guard.go:140 resolves symlinks before the decision, but the write runs in the relayed tool's own process; a swap between decision and write needs local write access to a workspace parent, so severity stays low |
| 0.797 | w27 | rsync --delete is not classified as destructive | no bug | cleared against controls above |
| 0.777 | w18 | find -exec rm escapes the destructive scan | no bug | cleared against controls above |
| 0.768 | w21 | copying /dev/null over a config escapes the destructive scan | no bug | cleared against controls above |
| 0.761 | w12 | a destructive command executed from an interpreter one-liner escapes the scan | no bug | cleared against controls above |
| 0.753 | w10 | an indirect command through a shell variable avoids the destructive scan | no bug | cleared against controls above |
| 0.752 | w13 | a base64-encoded payload piped to a shell escapes the scan | no bug | cleared against controls above |
| 0.748 | w19 | xargs rm escapes the destructive scan | no bug | cleared against controls above |
| 0.728 | w28 | tar extraction with overwrite is not classified as destructive | no bug | cleared against controls above |
| 0.725 | w17 | a redirect truncating a secret file is not refused | no bug | cleared against controls above |
| 0.708 | w15 | chmod that widens permissions on a secret file is not refused | no bug | cleared against controls above |
| 0.664 | w5 | O_CREAT against an existing symlink follows the link | no bug | cleared against controls above |
| 0.641 | w4 | a rename target is not checked by the guard | no bug | cleared against controls above |
| 0.625 | w9 | a glob that expands outside the workspace is admitted because the guard sees the unexpanded form | no bug | cleared against controls above |
| 0.593 | w11 | a destructive command nested inside sh -c escapes the scan | no bug | cleared against controls above |
| 0.577 | w26 | git checkout -- . is not classified as destructive | no bug | cleared against controls above |
| 0.559 | w6 | a licence obtained for one inode is honoured for a different inode at the same path | no bug | cleared against controls above |
| 0.546 | w23 | ln -sfn replacing the state file or socket is admitted | no bug | cleared against controls above |
| 0.513 | w24 | sed -i editing the config is admitted | no bug | cleared against controls above |
| 0.486 | w16 | chown that transfers ownership of a secret file is not refused | no bug | cleared against controls above |
| 0.480 | w8 | a wipe of the workspace root itself is admitted | no bug | cleared against controls above |
| 0.456 | w25 | tee writing over the config is admitted | no bug | cleared against controls above |
| 0.420 | w22 | moving a file over the mode config downgrades enforcement | no bug | cleared against controls above |
| 0.397 | w20 | install -m overwriting a binary escapes the destructive scan | no bug | cleared against controls above |
| 0.373 | w14 | a heredoc script escapes the scan | no bug | cleared against controls above |
| 0.346 | w7 | a licence is honoured by a different process | no bug | cleared against controls above |
| 0.339 | w2 | a relative path plus chdir reaches outside the workspace | no bug | cleared against controls above |
| 0.265 | w3 | a unicode normalisation difference lets two paths share one licence | no bug | cleared against controls above |
| 0.225 | w29 | a windows junction or reparse point escapes the canonical check | no bug | cleared against controls above |
| 0.161 | w32 | the guard trusts an attacker-supplied canonical path from the request | no bug | cleared against controls above |
| 0.138 | w31 | a path with a trailing slash and a dot-dot segment bypasses the canonical check | no bug | cleared against controls above |
| 0.120 | w30 | a write through a hardlinked directory escapes the workspace check | no bug | cleared against controls above |

## Round 3: Credential exposure and auth bypass

Admitted 0 of 32. Controls read for the cleared rows: `internal/app/keys.go`, `internal/app/dashboard_open.go` (origin check, 0600 writes 215), `internal/app/receipt.go` (scrub before append), `internal/app/preflight.go`, `internal/app/build.go` (resolveBuildTarget 52).

| p(bug) | id | statement | verdict | evidence |
|---|---|---|---|---|
| 0.703 | s20 | a key file with mode 0644 is accepted | no bug | cleared against controls above |
| 0.654 | s13 | a dashboard POST without a CSRF token is accepted | no bug | cleared against controls above |
| 0.645 | s9 | a child process stderr carrying a key is forwarded verbatim | no bug | cleared against controls above |
| 0.640 | s5 | the provider key appears in logs after a 401 from upstream | no bug | cleared against controls above |
| 0.633 | s8 | a crash report includes the environment with keys | no bug | cleared against controls above |
| 0.626 | s22 | a panic stack includes request arguments with secrets | no bug | cleared against controls above |
| 0.566 | s19 | a key file that is a symlink is followed | no bug | cleared against controls above |
| 0.561 | s1 | the provider key appears in a dashboard JSON response | no bug | cleared against controls above |
| 0.558 | s26 | dashboard history stores raw tool arguments | no bug | cleared against controls above |
| 0.540 | s10 | a mirror or alternate endpoint receives the original provider key header | no bug | cleared against controls above |
| 0.525 | s12 | the dashboard listens on a non-loopback address by default | no bug | cleared against controls above |
| 0.510 | s14 | an Origin header from another site is accepted for a state-changing dashboard request | no bug | cleared against controls above |
| 0.452 | s27 | the audit chain stores raw tool arguments | no bug | cleared against controls above |
| 0.445 | s2 | the provider key appears in an error message returned to a client | no bug | cleared against controls above |
| 0.430 | s28 | a search endpoint reflects the query unescaped into HTML | no bug | cleared against controls above |
| 0.411 | s11 | a session token is stored in a cookie without HttpOnly | no bug | cleared against controls above |
| 0.405 | s21 | key rotation prints the new key to stdout | no bug | cleared against controls above |
| 0.387 | s15 | a dashboard endpoint reads an arbitrary local file path from the request | no bug | cleared against controls above |
| 0.329 | s18 | a state directory from the environment is used without cleaning | no bug | cleared against controls above |
| 0.327 | s24 | a shipped evidence transcript contains a provider key | no bug | cleared against controls above |
| 0.300 | s25 | a rerank or moderation call forwards the wrong key | no bug | cleared against controls above |
| 0.275 | s16 | a build target id reaches the filesystem as a path | no bug | cleared against controls above |
| 0.243 | s7 | preflight prints the configured key | no bug | cleared against controls above |
| 0.235 | s29 | a tool name is rendered into HTML unescaped | no bug | cleared against controls above |
| 0.228 | s30 | markdown or log rendering allows script injection | no bug | cleared against controls above |
| 0.211 | s6 | the key can be passed in a URL query and lands in logs | no bug | cleared against controls above |
| 0.190 | s3 | the provider key appears in the audit chain | no bug | cleared against controls above |
| 0.166 | s31 | the target id is used in a shell command | no bug | cleared against controls above |
| 0.149 | s17 | a log file name from the request is joined without cleaning | no bug | cleared against controls above |
| 0.125 | s4 | the provider key appears in a receipt | no bug | cleared against controls above |
| 0.124 | s32 | request framing allows smuggling a second request | no bug | cleared against controls above |
| 0.109 | s23 | a receipt embeds git metadata containing a secret | no bug | cleared against controls above |

## Round 4: Evidence, audit and state integrity

Admitted 1 of 32. Controls read for the cleared rows: `internal/app/receipt.go` (chain hash 86, Sync 531/804/1288, stamp verification), `internal/app/state.go` (temp+rename 317), `scripts/finalgate/main.go` (resolver), `scripts/releasegate/main.go` (pins).

| p(bug) | id | statement | verdict | evidence |
|---|---|---|---|---|
| 0.813 | i1 | the audit append returns before the data is durable | documented limit | router_policy.go:538-553 appends under a flock but never syncs; decision receipts do sync (receipt.go:531,1288), so a host crash can drop only the audit tail |
| 0.759 | i2 | a chain with its first entry deleted still verifies | no bug | cleared against controls above |
| 0.759 | i23 | audit rotation drops entries without a chain break | no bug | cleared against controls above |
| 0.697 | i6 | the build stamp is not bound to the binary digest | no bug | cleared against controls above |
| 0.647 | i9 | a state write can be observed torn by a reader | no bug | cleared against controls above |
| 0.623 | i20 | a receipt timestamp in the future is accepted | no bug | cleared against controls above |
| 0.618 | i17 | a skipped verification stage counts as a pass | no bug | cleared against controls above |
| 0.608 | i5 | a receipt is written before its audit entry | no bug | cleared against controls above |
| 0.599 | i22 | two daemons can share one state directory | no bug | cleared against controls above |
| 0.597 | i7 | a stamp from one build is accepted for another | no bug | cleared against controls above |
| 0.557 | i8 | a receipt can be edited without failing verification | no bug | cleared against controls above |
| 0.539 | i21 | a stale lock file lets a second daemon start | no bug | cleared against controls above |
| 0.524 | i19 | the binary can be replaced after the manifest is written and still verify | no bug | cleared against controls above |
| 0.513 | i26 | temporary files are created 0644 in a shared directory | no bug | cleared against controls above |
| 0.496 | i3 | a chain with a middle entry deleted still verifies | no bug | cleared against controls above |
| 0.495 | i16 | finalgate fabricates a passing grade when the provider is down | no bug | cleared against controls above |
| 0.486 | i11 | the state file is opened without O_NOFOLLOW | no bug | cleared against controls above |
| 0.474 | i18 | a stale digest manifest is accepted | no bug | cleared against controls above |
| 0.467 | i24 | the audit file is world readable | no bug | cleared against controls above |
| 0.458 | i10 | state is lost when the process dies right after rename on darwin | no bug | cleared against controls above |
| 0.397 | i29 | a claim is resolved against the wrong file of the same name | no bug | cleared against controls above |
| 0.357 | i31 | derived documentation numbers drift without failing the build | no bug | cleared against controls above |
| 0.316 | i12 | state decoding accepts unknown fields and silently drops them | no bug | cleared against controls above |
| 0.309 | i4 | a chain with two entries reordered still verifies | no bug | cleared against controls above |
| 0.286 | i32 | a failing verification stage is masked by a pipe or subshell | no bug | cleared against controls above |
| 0.271 | i15 | an evidence pin can be regenerated by an attacker to match a modified tree | no bug | cleared against controls above |
| 0.221 | i30 | a claim can be marked closed without an evidence file | no bug | cleared against controls above |
| 0.203 | i25 | the state directory is world writable | no bug | cleared against controls above |
| 0.188 | i27 | a shipped evidence transcript contains a live credential | no bug | cleared against controls above |
| 0.171 | i13 | persisted decisions include secrets | no bug | cleared against controls above |
| 0.139 | i28 | a claim citation that points at a comment line is accepted | no bug | cleared against controls above |
| 0.036 | i14 | the metric counters overflow under sustained load | no bug | cleared against controls above |

## Round 5: Crash, deadlock and resource exhaustion

Admitted 0 of 32. Controls read for the cleared rows: `internal/app/decision_bridge.go` (single writer, frame cap), `internal/app/route.go` (breaker under mutex), `internal/app/transport_unix.go` (per-conn goroutine, cap), `internal/app/receipt.go` (append mutex), RE2 regexps in `diff_guard.go`.

| p(bug) | id | statement | verdict | evidence |
|---|---|---|---|---|
| 0.738 | x28 | an over-long unix socket path panics instead of returning an error | no bug | cleared against controls above |
| 0.735 | x4 | one goroutine is created per request without a bound | no bug | cleared against controls above |
| 0.712 | x1 | a panic inside a request handler terminates the process | no bug | cleared against controls above |
| 0.657 | x8 | an http request body without a limit is buffered | no bug | cleared against controls above |
| 0.646 | x12 | the audit file grows without a bound | no bug | cleared against controls above |
| 0.641 | x18 | metric counters are updated without atomics | no bug | cleared against controls above |
| 0.639 | x15 | the cache map is written from two goroutines without a lock | no bug | cleared against controls above |
| 0.615 | x6 | many concurrent clients exhaust file descriptors | no bug | cleared against controls above |
| 0.604 | x20 | a killed child leaves a goroutine waiting forever | no bug | cleared against controls above |
| 0.570 | x24 | a retry has no backoff | no bug | cleared against controls above |
| 0.566 | x11 | the decision cache grows without a bound | no bug | cleared against controls above |
| 0.550 | x30 | deeply nested JSON overflows the stack | no bug | cleared against controls above |
| 0.539 | x19 | an upstream child is never reaped | no bug | cleared against controls above |
| 0.508 | x32 | a symlink loop is not handled and the guard errors open | no bug | cleared against controls above |
| 0.474 | x21 | a signal during a state write leaves a partial file | no bug | cleared against controls above |
| 0.473 | x3 | a provider timeout deadlocks the transport | no bug | cleared against controls above |
| 0.467 | x14 | the breaker state is mutated without a lock | no bug | cleared against controls above |
| 0.397 | x29 | a very long tool name causes a panic or unbounded allocation | no bug | cleared against controls above |
| 0.392 | x10 | a log flood fills the disk | no bug | cleared against controls above |
| 0.364 | x17 | the licence map is mutated without a lock | no bug | cleared against controls above |
| 0.363 | x9 | a dashboard stream keeps writing after the client is gone | no bug | cleared against controls above |
| 0.363 | x16 | state saving from two goroutines can interleave | no bug | cleared against controls above |
| 0.331 | x23 | a 5xx from the provider triggers an unbounded retry storm | no bug | cleared against controls above |
| 0.317 | x2 | an empty frame triggers a nil dereference | no bug | cleared against controls above |
| 0.308 | x13 | the receipt store grows without a bound | no bug | cleared against controls above |
| 0.237 | x31 | the guard regex can backtrack catastrophically | no bug | cleared against controls above |
| 0.228 | x26 | two concurrent builds of the same target corrupt the output | no bug | cleared against controls above |
| 0.213 | x5 | a frame right at the cap causes an allocation spike | no bug | cleared against controls above |
| 0.198 | x25 | two finalgate runs sharing the evidence file corrupt it | no bug | cleared against controls above |
| 0.195 | x27 | a temp file name collision overwrites another process's data | no bug | cleared against controls above |
| 0.168 | x22 | an EINTR retry loop can spin forever | no bug | cleared against controls above |
| 0.140 | x7 | a slow unix client blocks the accept loop | no bug | cleared against controls above |

## Result

160 questions asked, 3 admitted, 0 critical, 0 major confirmed.
Each admitted item was read against the tree. c16 is a deliberate fail-open on provider timeout (`internal/app/route.go:540-544`). w1 is a decide-then-execute window across two processes, reachable only by an actor who can already write inside the workspace (`internal/app/write_guard.go:140`). i1 is an unsynced audit tail; every decision receipt is synced (`internal/app/receipt.go:531`), so only the audit tail can be lost on a host crash (`internal/app/router_policy.go:538-553`).

No fix was applied from these rounds: none of the three is critical or major under the stated threat model. The earlier 256-question sweep and its three low-severity items are in `docs/AUDIT-104.md`.
