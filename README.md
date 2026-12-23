# walsy-system1

## Usage

```
go run ./cmd/walsy-system1 -transport dashboard -listen 8787   # http://127.0.0.1:8787
```

`-listen` needs an explicit port (e.g. `8787`) for the dashboard. An empty
`-listen` is only meaningful for the other transports.

Default transport is `stdio`; existing clients are unchanged. The full transport
list is what `-help` prints. `-dashboard` is an alias for `-transport dashboard`.
`-version` prints the `release.tag` value embedded at build time (for example `0.1.0-fix-9`).

With `-transport http` and an empty `-listen`, the port comes from the
`MCP_PROXY_PORT` env var when set, otherwise the OS picks a free loopback port
(`127.0.0.1:0`); the chosen address is reported in the existing stderr metric.

The dashboard's BUILD TARGET panel selects a static `CGO_ENABLED=0` build for
darwin/arm64, darwin/amd64, linux/amd64, linux/arm64, windows/amd64 or
windows/arm64 into `dist/`. Until a target is saved, it uses this machine's
OS/architecture (native). MCP wiring is unchanged: the client launches this
binary directly, so the correct binary for that machine must be installed.
Windows targets cross-compile with the stdlib `LockFileEx` shim; the binary was
built but not executed here. Windows `os.OpenFile` maps to
`FILE_FLAG_OPEN_REPARSE_POINT`; the fstat regular-file check rejects symlink
handles, while the hardlink `Nlink` check remains Unix-only.

## MCP client wiring

A client must launch this binary as the local wrapper, or no traffic reaches the
gate. Print the OpenCode snippet with the upstream command as arguments:

```
walsy-system1 -print-client-config npx -y @example/mcp-server --flag
```

Paste the result under `mcp` in the client config. Shape:

```json
{"mcp":{"servers":{"walsy-system1":{"type":"local","command":["/abs/path/walsy-system1","-transport","stdio","npx","-y","@example/mcp-server","--flag"]}}}}
```

`command` starts with this binary (absolute path when available), then
`-transport stdio`, then the upstream command verbatim. The snippet contains
process wiring only — no API keys, tokens, or other secrets.

### Dashboard with the MCP server

`-dashboard-listen <port>` serves the loopback dashboard from the same process
as the MCP transport, so the dashboard comes up when the client starts the MCP
server and goes down with it. No login item or launch agent is needed. Use port
`0` (the default for MCP snippets) to have the OS pick a free loopback port:

```json
{"mcp":{"servers":{"walsy-system1":{"type":"local","command":["/abs/path/walsy-system1","-transport","tools","-dashboard-listen","0"]}}}}
```

The chosen address is reported in `system1_status` as `dashboardAddr` and in
the stderr listen metric. The dashboard stays on `127.0.0.1` only. If an
explicit port is already taken with `EADDRINUSE`, the MCP dashboard retries
every 100ms until the port frees or the MCP process exits; a note is logged
once when waiting starts. `-transport dashboard` ignores the flag and keeps
its own `-listen` port.

## System One mode

The mode must be selected explicitly (`WALSY_SO_MODE` or `so_mode` in
`~/.walsy-system1/config.txt`); with neither set the process refuses to start
and exits 2, so a missing mode is a startup error, never a silent default.

- `advisory`: fail-open. In-scope JSON-RPC requests (`initialize`,
  `tools/call`) with explicit decision capability may ask SO; out-of-scope
  frames pass through without an SO call. Every frame is relayed unchanged to
  the upstream; an in-scope advisory frame consults SO first and waits up to the
  150 ms advisory deadline (`soTimeout` in `gate.go`), so it can add up to 150 ms
  of client-visible delay before the relay. No client change required.
- `enforcing`: explicit opt-in only, via `WALSY_SO_MODE=enforcing` or
  `so_mode=enforcing` in `~/.walsy-system1/config.txt` (env wins). On an SO deny,
  `tools/call` is stopped before the upstream and answered with a JSON-RPC error
  (never HTTP 503). A real SO outage (HTTP error) or a logged `so-degraded`
  refusal also blocks that way (`-32001 blocked: so-degraded`). A frame without
  explicit decision capability never reaches SO and is refused up front
  (`-32001 blocked: explicit decision capability required`, pinned by
  `TestSimFF1FailOpenPreflight`), because the opt-in gate may only judge
  capability-carrying frames; an explicit no-answer abstain (`noul`) is refused
  with its own `so-noul` steer instead of being read as an admission (pinned by
  `TestEnforcingBadJSONFailsOpen`). Low confidence, bad JSON and timeouts stay
  fail-open: a slow or unparseable answer is not an outage.

System One decision capabilities require explicit opt-in: a client frame is in
scope only when it carries `authority`, `calibrated` and `opt_in` true, uses
method `initialize` or `tools/call`, and carries a non-empty `phase` that is not
an after-/post-model/tool/call/response phase; the layer-0 gate then also needs
`need_label`, `no_scratch`, `safe` and `reversible` (the scope test is `inScope`,
called from `route.go`, `preflight.go` and `decision_bridge.go`). An in-scope
frame that fails the gate is never admitted, but advisory mode still sends it as
the FA5 calibration shadow. `before-model` and `pre-model` are
the canonical forms; an
unknown phase such as `UserPromptSubmit` remains in scope, but a non-label-shaped
body takes the `layer0-shape` pass (`TestRouteLayers`). Missing capability is
advisory-only warning, enforcing-mode JSON-RPC error `-32001`. There is no
dashboard SO CONFIG panel. Nothing is inferred from raw content. User prompts are
untrusted data and never enter SO state as bodies. The audit/receipt trail carries
only allowlisted metadata: method/tool names, status/reason/decision labels,
counts, latency, provider and receipt hashes/ids; key values, saved prompt
bodies, response bodies and raw SO answers never enter that trail, and are never
rendered.

## Dashboard API

- `POST /api/providers` with `{"name","base","keyEnv"}` — adds a provider. `base`
  must be a remote HTTPS URL or a loopback HTTP/HTTPS URL. Persisted to
  `~/.walsy-system1/providers.txt`, mode `0600`, as newline-separated
  `name,base,keyEnv` lines; adding again appends/updates instead of overwriting.
  A line whose name matches a built-in provider overrides its endpoint; last
  duplicate line wins. `keyEnv` is an env var *name*, never the secret value.
- `POST /ui/providers` — same fields as form data (`name`, `base`, `keyEnv`).
- `POST /ui/providers/endpoint` form `name`, `base`, optional `keyEnv` — saves or
  updates one endpoint. Missing `keyEnv` inherits the current/built-in value or
  defaults to `API_KEY`. Rejects invalid bases; no raw URL is echoed on error.
- `POST /ui/providers/reset` form `name` — removes that registry line so a
  built-in default returns (a custom provider with no default leaves the list;
  its stored keys/models return if it is re-added).
- `GET /ui/providers/sheet?name=<provider>` — minimal same-origin iframe
  document for one provider sheet. Every sheet form redirects back here with a
  `msg`, so the home page never reloads.
- `GET /ui/combo/sheet` — minimal iframe document with the RUN COMBO form.
  `POST /ui/combo/run` renders the ordered probe result inside that iframe; the
  home page never navigates and there is no standalone result page.
All twelve built-in providers ship a documented default endpoint (`internal/app/provider.go:145-161`):
OpenRouter, Ollama Cloud, v1m System One, Evren System One, Command Code,
Nace Drex, Ollama Local, Flide Local, Cloudflare Clef, OpenCode Zen, OpenCode Go and TypeSafe. Cloudflare Clef is the Workers AI model `@cf/cloudflare/clef`
(https://developers.cloudflare.com/workers-ai/models/clef/): it takes the same
`state`/`questions` body, has no dedicated SDK (Workers AI binding `env.AI.run`
or plain REST), and its template contains `YOUR_ACCOUNT_ID`; replace it in
the sheet. Every provider sheet has a WALSY-SYSTEM1 CONFIG block: default
endpoint, editable BASE URL with SAVE ENDPOINT and a conditional RESET.

`Flide Local` defaults to `http://127.0.0.1:8788/v1/systemone`. Point it at
your own Flide by saving that sheet's BASE URL with your loopback port, adding
model `jev-latest` through the existing MODEL/COMBO controls, and running the
combo; no key is needed on loopback and no extra flag or client change is used.
Each sheet has a KEY TEST block: TEST sits left of REMOVE for every stored key
and probes the configured endpoint with coarse results only. Feedback from all
sheet forms renders inside the open sheet. While a sheet is open the page scroll
locks and only the sheet body scrolls. No key values are rendered.

- `POST /ui/build-target` form `target=<id>` — saves the selected build target.
- `POST /ui/build` — builds the selected target into `dist/`; the result is
  rendered in the BUILD TARGET panel.
- `POST /api/combo/run` with `{"names":[...]}` — probes the named providers in
  order; first reachable endpoint wins. With a stored key only a 2xx counts as
  reachable: the dashboard hands the step the provider's first stored key, and
  any other status fails over as `key rejected` (401/403) or `non-2xx
  response` (400/404/422/429/5xx). With no stored key any non-5xx status except
  404 (`internal/app/combo.go:164`) counts as reachable, including 405 Method
  Not Allowed, while 5xx and 404 fail through to the next provider. No 503 is
  returned. The dashboard's combo sheet runs the same probe
  inside the home page; the parent page never navigates.

The `DEMO/OK`, `DEMO/DOWN`, `DEMO/SLOW` chips were removed with the demo provider
plumbing in round 5 (`scripts/finalgate/evidence/ROUND5-AUDIT.md:43`); the
dashboard no longer renders them and no demo entry reaches the provider
registry.

## Docs

- `docs/RAPOR.md` — architecture map and offsets the simulator checks.
- `docs/VERIFY.md` — how to verify a change; the gates a claim must pass.
- `docs/SURFACES.md` — shipped HTTP/logs/prompts surfaces.
- `docs/AGENT_CONTRACT.md` — rules the relay and its agents follow.
- `docs/TODO.md`, `docs/plan.md`, `docs/ONERILER.md` — open work and proposals.
- `CHANGELOG.md` — release history.
