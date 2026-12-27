# walsy-system1

![walsy-system1](docs/assets/walsysystem1.png)

## Download

```
npx walsy-system1
```

## Usage

```
npx walsy-system1 -transport dashboard -listen 5151   # http://127.0.0.1:5151
```

Default transport is `stdio`; `-help` lists all transports. `-dashboard` is an alias for `-transport dashboard`. `-version` prints the embedded `release.tag` value. With `-transport http` and empty `-listen`, the port comes from `MCP_PROXY_PORT`, otherwise the OS picks a free loopback port (`127.0.0.1:0`) reported on stderr.

The dashboard BUILD TARGET panel builds static `CGO_ENABLED=0` binaries for darwin/arm64, darwin/amd64, linux/amd64, linux/arm64, windows/amd64 and windows/arm64 into `dist/`. Until a target is saved it uses this machine's OS/architecture. Windows targets cross-compile but were not executed here; Windows `os.OpenFile` uses `FILE_FLAG_OPEN_REPARSE_POINT` and the hardlink `Nlink` check is Unix-only.

## MCP client wiring

The client must launch this binary as the local wrapper. Print the OpenCode snippet with the upstream command as arguments:

```
walsy-system1 -print-client-config npx -y @example/mcp-server --flag
```

Paste the result under `mcp` in the client config. Shape:

```json
{"mcp":{"servers":{"walsy-system1":{"type":"local","command":["/abs/path/walsy-system1","-transport","stdio","npx","-y","@example/mcp-server","--flag"]}}}}
```

The snippet contains process wiring only, never API keys or tokens.

### Dashboard with the MCP server

`-dashboard-listen <port>` serves the loopback dashboard from the same process as the MCP transport. Port `0` lets the OS pick a free loopback port:

```json
{"mcp":{"servers":{"walsy-system1":{"type":"local","command":["/abs/path/walsy-system1","-transport","tools","-dashboard-listen","0"]}}}}
```

The address is reported in `system1_status` as `dashboardAddr` and on stderr. The dashboard stays on `127.0.0.1` only. If an explicit port is taken with `EADDRINUSE`, the MCP dashboard retries every 100ms until the port frees or the process exits.

## System One mode

The mode must be selected explicitly with `WALSY_SO_MODE` or `so_mode` in `~/.walsy-system1/config.txt` (env wins). With neither set the process exits 2.

- `advisory`: fail-open. In-scope `initialize`/`tools/call` frames with explicit decision capability may ask SO; every frame is still relayed unchanged. In-scope advisory frames wait up to the 150ms advisory deadline (`soTimeout` in `gate.go`).
- `enforcing`: explicit opt-in. On an SO deny, `tools/call` stops before upstream and returns a JSON-RPC error, never HTTP 503. Real SO outages and `so-degraded` refusals block with `-32001 blocked: so-degraded`. Frames without explicit decision capability are refused with `-32001 blocked: explicit decision capability required`; `noul` abstain gets its own `so-noul` steer. Low confidence, bad JSON and timeouts stay fail-open.

Decision capability requires `authority`, `calibrated`, `opt_in` true, method `initialize` or `tools/call`, and a non-empty `phase` (not after-/post-model/tool/call/response). The layer-0 gate also needs `need_label`, `no_scratch`, `safe` and `reversible` (`inScope` in `route.go`, `preflight.go`, `decision_bridge.go`). Advisory mode sends failing in-scope frames as the FA5 calibration shadow. Audit and receipt trails carry allowlisted metadata only, never key values, prompt bodies, response bodies or raw SO answers.

## Dashboard API

- `POST /api/providers` with `{"name","base","keyEnv"}` adds a provider to `~/.walsy-system1/providers.txt` (mode `0600`). `base` must be remote HTTPS or loopback HTTP/HTTPS. Last duplicate line wins; `keyEnv` is an env var name, never a secret.
- `POST /ui/providers` and `POST /ui/providers/endpoint` save providers or one endpoint from the dashboard forms; invalid bases are rejected without echoing raw URLs. `POST /ui/providers/reset` restores the built-in default.
- `GET /ui/providers/sheet?name=<provider>` and `GET /ui/combo/sheet` render same-origin iframe forms; results stay inside the sheet and the home page never reloads. Every provider sheet has a `WALSY-SYSTEM1 CONFIG` block with endpoint, editable base URL and conditional reset, plus key test controls that never render key values.
- `POST /ui/build-target` and `POST /ui/build` select and build a target into `dist/`.
- `POST /api/combo/run` with `{"names":[...]}` probes providers in order. With a stored key only 2xx counts reachable; without one any non-5xx except 404 counts reachable. The combo sheet runs the same probe inside the home page.
- All twelve built-in providers ship default endpoints; Flide Local defaults to `http://127.0.0.1:8788/v1/systemone`.

## Docs

- [VERIFY](https://github.com/walsykerem/walsy-system1/blob/fix15/docs/VERIFY.md) how to verify a change.
- [SURFACES](https://github.com/walsykerem/walsy-system1/blob/fix15/docs/SURFACES.md) shipped HTTP/logs/prompts surfaces.
- [AGENT_CONTRACT](https://github.com/walsykerem/walsy-system1/blob/fix15/docs/AGENT_CONTRACT.md) relay and agent rules.
- [SECURITY](https://github.com/walsykerem/walsy-system1/blob/fix15/docs/SECURITY.md) security policy.
- [CHANGELOG](https://github.com/walsykerem/walsy-system1/blob/fix15/CHANGELOG.md) release history.
