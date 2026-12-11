# Dashboard surfaces

Reference instance: `http://127.0.0.1:8787/`.

Status key: `PASS` means works and verified, `GAP` means wrong and needs a fix, `UNVERIFIED` means not checked. Every row below is `PASS`. Four read-only agents checked A, B+C, D+E and G against source and httptest. One real-browser agent checked F in Chrome on an isolated `:8794` instance. Round 9 evidence was source-checked with `go test ./...` only, and rows touched then were marked `UNVERIFIED (source-checked)`. The F rows were closed by fix11 real-handler e2e; test names are cited per row.

| ID | Owner | Entrypoint | Status | Evidence and result |
| --- | --- | --- | --- | --- |
| A1 | A Providers | row link `#sheet-<name>` opens its sheet | PASS | all rows, iframe title matches (F) |
| A2 | A Providers | row `X` calls `POST /ui/providers/remove` | PASS | custom row gone; baked rows render no X; crafted POST answers `BUILT IN PROVIDER` |
| A3 | A Providers | `+ ADD PROVIDER` `<details>` | PASS | no layout shift; BUILD TARGET top stayed 293px |
| A4 | A Providers | `SAVE PROVIDER` calls `POST /ui/providers` | PASS | `PROVIDER SAVED` |
| A5 | A Providers | sheet `SAVE ENDPOINT` calls `POST /ui/providers/endpoint` | PASS | bad base gives in-sheet `ENDPOINT REJECTED: …` with no silent snap-back; success shows a home-page toast (fix 2) |
| A6 | A Providers | sheet `RESET` calls `POST /ui/providers/reset` | PASS | offered only when base diverges; restores baked base; custom provider without baked base answers `NO DEFAULT ENDPOINT TO RESET`; key file kept |
| A7 | A Providers | `ADD MODEL` and model pill `x` call `POST /ui/providers/models` | PASS | |
| A8 | A Providers | sheet `X` and backdrop | PASS | |
| A9 | A Providers | `Escape` | PASS | closes without reloading; typed form values and open `<details>` survive |
| A10 | A Providers | `GET /ui/providers/sheet?name=` | PASS | unknown name answers 303 `INVALID PROVIDER` |
| A11 | A Providers | `POST /api/providers/sheet` (JSON) | PASS | nil `Models` preserves the list |
| A12 | A Providers | `GET /api/providers` | PASS | `no-store` |
| B1 | B Keys | per-key `TEST` calls `POST /ui/providers/keys` with `action=test`; sheet `TEST` calls `POST /api/keytest` | PASS | key value never printed; status contract and retry rules in the B1 note |
| B2 | B Keys | `REMOVE` calls `POST /ui/providers/keys` | PASS | uses the `action` field; see the B keys note |
| B3 | B Keys | `ADD KEY` calls `POST /ui/providers/keys` | PASS | duplicate gives `KEY ALREADY SAVED`, 8-key cap gives `KEY LIMIT REACHED`, unknown provider gives `INVALID PROVIDER`, no orphan file |
| B4 | B Keys | `CLEAR ALL KEYS` calls `POST /ui/providers/keys` | PASS | idempotent |
| C1 | C Combo | `RUN COMBO` calls `POST /ui/combo/run` | PASS | `WINNER ON ROUND n`, `NO WINNER AFTER n ROUNDS`; full contract in the C1 note and `internal/app/combo.go:164` |
| C2 | C Combo | `+ ADD TO COMBO` calls `GET /ui/combo/add` | PASS | |
| C3 | C Combo | combo add sheet model buttons | PASS | |
| C4 | C Combo | `SEARCH` button | PASS | server-side, works without JS |
| C5 | C Combo | live search filter while typing | PASS | `input` listener hides non-matching `.model-group`; a provider-name match keeps its whole group |
| C6 | C Combo | model select calls `POST /ui/combo/add` | PASS | |
| C7 | C Combo | `DONE` link | PASS | |
| C8 | C Combo | ordered list `UP`, `DOWN` and `X` call `POST /ui/combo` | PASS | first and last disabled; invalid index refused |
| C9 | C Combo | `GET /ui/combo/sheet`, `GET /ui/combo/add/sheet` | PASS | |
| C10 | C Combo | `GET /api/combo` | PASS | |
| C11 | C Combo | `POST /api/combo` | PASS | |
| C12 | C Combo | `POST /api/combo/run` | PASS | |
| D1 | D Build | seven target buttons for darwin/arm64, darwin/amd64, linux/amd64, linux/arm64, windows/amd64, windows/arm64 and native call `POST /ui/build-target` | PASS | selection readable from `TARGET:` line only, no `aria-pressed`; `TestE2EPlatformTargetsUIAndRoute` |
| D2 | D Build | `NATIVE` calls `POST /ui/build-target` | PASS | `darwin/arm64` |
| D3 | D Build | `BUILD SELECTED TARGET` calls `POST /ui/build` | PASS | `BUILD OK: dist/…`, concurrent run gives `BUILD ALREADY RUNNING`, uncommitted tree gives `BUILD REFUSED: WORKING TREE HAS UNCOMMITTED CHANGES`; target sets `GOOS` and `GOARCH` and `.exe` naming, pinned by `TestE2EPlatformBuildPipeline` |
| D4 | D Build | build result page and `dist/` output | PASS | `dist/` gitignored |
| D5 | D Build | `GOOS=windows GOARCH=amd64\|arm64 go build` | PASS | exit 0 via stdlib `LockFileEx` and `noFollowFlag` shims; cross-build detail in the D5 note |
| E1 | E Infrastructure / global | `GET /` | PASS | |
| E2 | E Infrastructure / global | `GET /style.css` | PASS | |
| E3 | E Infrastructure / global | `GET /favicon.ico` | PASS | 204 |
| E4 | E Infrastructure / global | `GET /api/health` | PASS | |
| E5 | E Infrastructure / global | unknown route | PASS | JSON 404 for a JSON `Accept`; browser `Accept` gets the styled HTML 404 page |
| E6 | E Infrastructure / global | method and `sameOrigin` guards | PASS | dashboard answers 400 `method or origin not allowed`, with `origin not allowed` or `method not allowed` on the split-guard routes; MCP HTTP transport answers 405 wrong method, 403 cross-origin including another loopback port or a rebinding Host, and 400 malformed |
| E7 | E Infrastructure / global | loopback `Host` guard | PASS | |
| E8 | E Infrastructure / global | `Cache-Control: no-store` | PASS | documents, assets and JSON |
| E9 | E Infrastructure / global | hash navigation | PASS | back button restores closed state; combo POSTs return to `/` without the hash, accepted |
| E10 | E Infrastructure / global | MCP `-transport tools` | PASS | `system1_status`, `system1_audit`, `system1_decide` |
| F1 | F Logs and prompts | `POST /api/logs/clear` | PASS | `TestE2EFrontendLogsClearAndToast`, `TestDshClearEmptiesRingAndFile`, `TestDshClearDropsRotatedAuditTail`; same-origin POST clears the ring and `audit.jsonl` and returns `{"ok":true}`; cross-origin POST is 400; the LOGS sheet `CLEAR LOGS` button confirms first |
| F2 | F Logs and prompts | `POST /api/prompts/add` | PASS | `TestE2EFrontendPromptsTaskBoardAndJSONAdd`, `TestDshPromptAddCapBoundary`, `TestFEUXPromptsAddContract`; same-origin JSON `{name,text}` with both fields capped returns `{"ok":true}`; `ADD PROMPT` keeps its plain POST fallback |
| F3 | F Logs and prompts | LOGS sheet tail read | PASS | `TestDshLogTailNeverExceedsRingSize`, `TestDshLogRingEvictsAtDocumentedSize`, `TestDshAuditLineBytesWritten`; at most `logRingSize` newest persisted rows from the last 1 MiB; a fresh load falls back to audit rows |
| F4 | F Logs and prompts | Sheet toast forwarding | PASS | `TestE2EFrontendToastContract`, `TestE2EFrontendLogsClearAndToast`, `TestFEUXLogsClearContract`; redirect `msg` or `MsgMs` renders as a timed toast inside the LOGS iframe; `LOGS CLEARED` is `toast-ok` |

### B keys note

B2, B3 and B4 call `POST /ui/providers/keys` with the `action` field.

### B1 key test contract

Per-key `TEST` calls `POST /ui/providers/keys` with `action=test`: `KEY OK` for 2xx, `KEY REJECTED` for 401 or 403, `ENDPOINT RESPONDED` for any other status, `ENDPOINT UNREACHABLE`, `ENDPOINT INVALID`, `STATE UNAVAILABLE`, and `INVALID KEY` for a bad key index. Sheet `TEST` calls `POST /api/keytest`: `WINNER <model>` for 200, `INVALID KEY` for 401, `FORBIDDEN` for 403, `MODEL NOT FOUND` for 404, `RATE LIMITED` for 429, `BAD REQUEST` for 400 or 422, `SERVER ERROR` for 5xx, `ENDPOINT UNREACHABLE`, `ENDPOINT RESPONDED` for other statuses, `NO MODEL CONFIGURED`, `NO KEY STORED`, and `STATE UNAVAILABLE`. It probes one selected model with each stored key. A 401 or 403 retries the next stored key. A 429 backs off and retries the same key. Any other non-200 ends the run. A 404 does not retry another model. The key value is never printed.

### C1 combo run contract

`RUN COMBO` returns `WINNER ON ROUND n` or `NO WINNER AFTER n ROUNDS`. With a stored key, only a 2xx wins. A 401 or 403 gives `key rejected`. A 400, 404, 422, 429 or 5xx gives `non-2xx response` fail-over. With no key, any non-5xx status except 404 gives `endpoint reachable` (`internal/app/combo.go:164`). The probe sends the System One wire body with the step's full model id.

### D5 cross-build contract

`GOOS=windows GOARCH=amd64|arm64 go build` exits 0 through stdlib `LockFileEx` and `noFollowFlag` shims. `os.OpenFile` maps `FILE_FLAG_OPEN_REPARSE_POINT` from the high flag bits, and the fstat regular-file check rejects symlink handles. No Windows binary was executed. shortcut: the Windows shim cannot inspect `Nlink`, so the hardlink read check is Unix only. Upgrade: query `GetFileInformationByHandle`.

### Fixes after the audits

1. Success and failure toasts use distinct `toast-ok` and `toast-error` classes.
2. A sheet's success message now travels with the parent refresh as `walsy-refresh|<msg>`. `KEY ADDED`, `MODEL ADDED` and `ENDPOINT SAVED` show on the home page instead of dying with the iframe. Refusals and key tests stay inside the sheet. The PROMPTS sheet is the exception: its `PROMPT SAVED` toast stays in-sheet.
3. `Escape` sets `#providers` instead of reloading the document.
4. Add Model filters while typing. Duplicate copies of that `input` listener and of the provider-match logic were removed.
5. The dead `POST /ui/providers/sheet` route was removed. JSON errors keep their status and `no-store` applies to JSON.
6. Focus moves to the open sheet's close control. All five dialogs have `aria-modal`. The duplicate `.sheet-note` rule and dead CSS were removed.
7. Dead provider `Demo` and `Message` plumbing was removed (`ROUND5-AUDIT.md:43`, B1). No test asserts those fields.

Chrome on the rebuilt binary, with a throwaway HOME and an isolated port, rechecked C5 filtering while typing with focus kept and no reload, A9 `Escape` keeping typed values and `<details>` at hash `#providers` with no reload, A5 SAVE and RESET plus B3 ADD and REMOVE showing `toast-ok` on the home page with the sheet still open and rows already updated, and a rejected base answering in-sheet `toast-error`. All PASS.

### Accepted, not changed

- Build target buttons carry no `aria-pressed`. The `TARGET:` line states the choice.
- Combo writes redirect to `/` and drop the hash.
