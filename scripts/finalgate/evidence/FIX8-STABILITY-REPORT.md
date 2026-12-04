# fix8 stability report

## Scope

Stabilize branch `fix8` for commit without starting a new grepika round first (m03215). Work covered H1 socket deadline, H2 stdio writer serialization, H3 target docs, H4 stale citations, writer-goroutine regression, and all evidence/binary pins.

## Decisions

- H2 sole main writer rejected after regression: live enforcing refusals were lost and `TestBridgeStdioDeadlineRefresh` failed.
- System One `choice writer_goroutine` id `585b838e-6da7-4e4d-a75f-2c7d57d60240`, confidence `0.853687643192824`: one goroutine owns `clientOut`; enforcing refusals and upstream replies queue through `clientReplies`; EOF closes `stopWriting` then waits `writerDone`.
- H1 test wrapper update id `8ea512d6-3a7a-4ce8-9b6a-9c582aa2db3f`, confidence `0.9126580866532534`: `uxs_trackConn` records `SetReadDeadline` as production now arms only the read side.
- Anti-shirk id `c42e848d-308f-498e-b052-34394ef37b62`, confidence `0.806588413407757`: allowed ending the turn only to await background verify.

## Applied fixes

- `internal/app/decision_bridge.go`: writer goroutine owns `clientOut`, `clientReplies` queue, `abandon`/`ready` channels, 100 ms quiet window for stream readers, read-only deadline helpers, `defer close(advCh)` by sole sender.
- `internal/app/e2e_unix_stdio_test.go`: `uxs_trackConn.SetReadDeadline` records and delegates to the connection read side.
- `internal/app/transport_unix.go`: H1 `SetReadDeadline` retained; write side stays free.
- `internal/app/build.go`, `README.md`, `internal/app/build_test.go`: H3 windows targets removed.
- Pins regenerated: binary `3dbb285b04e8e9848d62cf01fb6d03238a45587745e7e716561ccf08d0f97d79`, size `13963874`, `pclntab:11310`, `aes_sbox ... 0x8bd4a0`; `docs/VERIFY.md:30`, `scripts/finalgate/main.go:50`, `scripts/relay56/TRANSCRIPT.txt:5`, `walsy-system1.digest.json` aligned.
- `scripts/finalgate/evidence/K12.txt` replaced with the authentic final verify transcript: `app test functions: 763`, `PASS 9/10, skipped: 9`, `EXIT=0`.

## Verification

- H2 regression suite, `-race -count=3`: `TestBridgeStdioDeadlineRefresh`, `Test_w18_T3_StdioAdvisoryForwardFirst`, `Test_w18_T3_EnforcingPreForwardContrast`, `TestBridgeLogsBothDirections`, `TestRelayStdioVerbatim`, `TestSimN26N27`, `TestIdleReadDeadlineReadSetter`, `TestRelayStdioReturnsOnUpstreamEOF`, `TestUxsFramingPartialReadsAndLargeFrame`, `TestGrd`, `TestMCPDashboard` → `ok internal/app 7.250s`.
- H1 deadline suite, `-race -count=3`: `TestUxsServeUnixDeadlineArmedAfterSlot` → `ok internal/app 4.865s`.
- Live relay harness `CGO_ENABLED=0 go run ./scripts/relay56` → `RELAY-OK`, 28 PASS / 0 FAIL.
- Full `WALSY_VERIFY_LRECON=1 ... scripts/verify.sh` → `EXIT=0`, `PASS 9/10, skipped: 9`; stage 9 skipped only because `RELEASE_APPROVAL` is pending.
- Post-transcript `CGO_ENABLED=0 go test -count=1 ./scripts/releasegate ./scripts/finalgate` → both `ok`.

## Status

No MEDIUM+ finding remains open in this fix scope. LOW-only historical citation/pin leftovers from earlier rounds remain non-blocking per m02362. No commit or push performed; user authorization still required. New grepika round not started.
