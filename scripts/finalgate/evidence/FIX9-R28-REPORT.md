# FIX9 R28 report

Fresh full-tree round on the uncommitted work above `be2c3ab` (R27 clean). It closes the remaining user-reported findings (22 + 7) covering receipt durability, state/cache identity, session pins, decisions/write deadlines, transports, audit locking and gate evidence. Three System One gate attempts were unavailable (`HTTP=000`, curl timeout); per AGENTS.md the fallback is normal reasoning, recorded here. No key was printed or persisted.

## Production changes

- `internal/app/receipt.go`: torn segment-header prefix (shorter than `{"base_seq":`) is recovered only from a verified archive + durable rotation marker (`:288-300`, `:914`, `:944-975`); `migrateOversizedReceiptStore` reconciles the head sidecar and writes the marker before `O_TRUNC` (`:1031-1079`). Missing/torn sidecar stays fail-closed. Known ceiling: an archive-name collision (`receipt.chain.<seq>.<n>.archive`) still fails closed; carry the suffix in the marker to remove it.
- `internal/app/state.go:132,139,605,636`: config snapshot cache publishes only bytes read from the same opened inode that `Lstat` stamped; read errors and unsafe shapes drop the earlier success.
- `internal/app/diff_guard.go:244`: every assignment on a line is scanned for a secret value, not just the first.
- `internal/app/gate.go:105,166-167,685`: endpoint probe cursor rotates when all candidates are bad; a remote keyless candidate is never contacted.
- `internal/app/decision_bridge.go:109,121,131,146,153,343,1449,1476`: session-id validation, bounded pin leases, identity-scoped cache, refused decisions do not prime the guard, write-deadline arming is a pure capability probe, upstream write failure interrupts the reader.
- `internal/app/transport_http.go:343`: session pin reserved after method/origin/body/frame/protocol validation, so rejected requests cannot exhaust `maxSessionPins`.
- `internal/app/transport_unix.go:151,175,196`: bounded non-blocking acceptor handoff, extra sockets closed, shutdown drains the queue.
- `internal/app/router_policy.go:462,471,488-494`: `MkdirAll` moved out of the per-row audit-lock path into `openAuditFile`; `auditDirReady` ENOENT retry retained.
- `scripts/finalgate/main.go` and `scripts/releasegate/main.go`: current-run metadata (`FINALGATE RUN CURRENT`, `app test functions: N`, `lrecon digest`, `CLAIMTEXT <fp> closed <closed>/<n>`), same-run fingerprint/verdict binding, rejection of historical evidence, K12/K17/K20/K21/K23 citations re-pinned.

## Tests and mutation proofs

- New tests: `internal/app/{decision_bridge_fix,diff_guard_secret_assignments,gate_fix,receipt_fix9,router_policy_lock,state_config_cache_stamp,transport_unix_shutdown}_test.go`, `scripts/finalgate/metadata_test.go`, `scripts/releasegate/current_evidence_test.go`, plus strengthened `e2e_http_test.go`, `sim_r8_audit_lock_test.go`, `sim_write_deadline_test.go`.
- Mutation check (`/private/var/folders/_h/qvftqp9j125dppqpdv8kyb8m0000gn/T/opencode/mutcheck.py`): 14 mutations, 13 caught; `unix-finish-skips-acceptor` is a true negative (`signalDone` only at `internal/app/transport_unix.go:170`, `defer close(acceptorDone)` at `:162`, wait at `:191` unobservable).
- Receipt migration crash windows W2/W5 and streaming archive verification each mutation-proved; stale-sidecar-with-marker stays fail closed.
- `go test ./... -count=1`: all packages ok; full `go test -race` is stage 4 of the verified transcript below.
- `WALSY_VERIFY_LRECON=1 LRECON_SHA256=ab31a21a3d94619eb34dbd8bb60f3013bf8ee072ef5f1ac9ce68225435281219 ./scripts/verify.sh`, captured verbatim into `scripts/finalgate/evidence/K12.txt`: `PASS 9/10, skipped: 9`, `EXIT=0`, `app test functions: 843`, `lrecon digest: 5b8045e8afe34aab70ef83b1e17185a23ab5df6143be99d1b186e7c0a35bb7d3`, `lrecon kind: macho`, `ascii clean: 289 files`, `internal/app/decision_items.json: OK`, every package ok under `-race`. Stage 9 skipped as designed (no RELEASE_APPROVAL). Fresh `go test ./scripts/finalgate ./scripts/releasegate -count=1` ok.
- First capture failed only `TestSimQ3`; the rebuilt binary moved `aes_sbox` to `0x8d14c0`, so `docs/RAPOR.md:15` was re-pinned; targeted `TestSimQ3|TestSimQ4` ok before the clean run.
- `scripts/relay56/TRANSCRIPT.txt` regenerated: 28 PASS / 0 FAIL, RELAY-OK; cited line numbers unchanged.

## Live checks

- Live MCP PID 89185 on 8787 never touched; `health=200` before and after. Throwaway instances only on 8790-8799.

## Not checked

- Live POST on 8787, real provider keys, real System One scoring, crash simulation via SIGKILL (torn states written directly), archive-suffix collision recovery, non-loopback bind, Windows targets.
