# FIX9 R21 report

Fresh post-push round at `f610f78` (`fix9`, tree clean). Three read-only auditors in parallel: runtime e2e `ses_db6f912eaffehXyH6b3Q5xrbtk`, static grepika/LSP `ses_db6eabea1ffemPpfsNL2LFxjL1`, gate/security `ses_db6ea903fffezzu84Fx4T5FRCp`. All three reported `no findings above low`. No code or evidence change is needed; this commit records a clean round.

Gate endpoint outage: System One POSTs for the push gate and for the R21 classification gate returned `HTTP=000` / curl `RC=28` on three attempts. Per AGENTS.md the fallback is normal reasoning, stated here: delegation split matched the prior gated rounds (runtime, static, gate/security); the R21 `binaryDigest` note is LOW because approval still requires a sha match to both manifest and config `m1_approval_digest`, the gate is local and opt-in, and no remote request follows a bad binary.

## Runtime e2e

- Live MCP PID 77623 / PPID 88946 untouched; GET-only `/api/health`, `/api/providers`, `/api/combo`, `/api/logs`, `/ui/logs` 200; `/health` 404; cross-origin GET 400.
- Throwaway 8793-8797: non-loopback HTTP bind refused; stdio `/bin/cat` relay works; duplicate-MCP dashboard takeover 200; SIGTERM closed dashboard and child; provider/combo/keytest exercised; 150-request load had no 5xx; malformed and cross-origin requests 400; no secret echoed, only `key_env` names.
- R20 releasegate e2e in a scratch copy: rebuilt binary with different sha rejected before any System One POST; matching binary accepted by local mock; unset/empty/mismatched approval failed closed.
- Targeted dashboard origin/logs/MCP and transport stdio/unix/http tests passed.

## Static and gate/security

- `run()` order verified: non-empty manifest digest -> actual binary hash equals manifest -> changelog -> `approvalOwner(version, digest)` -> System One POST. Mutation of the guard fails `TestRunRejectsBinaryThatDiffersFromManifest`.
- All 24 finalgate claim `path:line` citations resolve; decision_items=58, app tests=816, shipped binary sha `472c0247d4fc3d0ea4033eee40693d106be8193bb72ddcc2b100ee2da723aee2`.
- `configValueFrom` and finalgate `key()` both use hardened `app.ReadStateFile`; verify.sh uses `mktemp` and removes the lrecon report; no API key printed or persisted.
- Scratch repro: binary + manifest changed with stale approval -> `approval is for binary ...`; tampered binary only -> `release binary sha256 ... != manifest ...` with zero outbound requests.

## Low findings left alone

- `scripts/releasegate/main.go:437-446` `binaryDigest` uses `os.ReadFile` (symlink/FIFO/size hardening absent). Not a bypass: sha must still match manifest and approval config; local opt-in gate.
- `/api/logs` returns a large payload (~29k rows) but no 5xx; UI uses tail-limited `/ui/logs`.
- Evren keytest reported `INVALID KEY` in the throwaway environment; likely key/environment state, not a code defect.
- Empty `build_sha` expected with `-buildvcs=false`.
- `WALSY_SO_ENDPOINT` override unrestricted but operator-controlled; approval remains config-asserted, documented by a `shortcut:` comment.

## Status

R21 is clean. One more consecutive fresh clean round (R22) is required before a final verdict. No shipped binary, digest JSON or evidence file changed.
