package app

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var httpGuardSeq atomic.Uint64

// mcpProtocolVersionHeader is the single home of the Streamable HTTP header
// name. No SSE: responses are one JSON body, never text/event-stream.
const mcpProtocolVersionHeader = "MCP-Protocol-Version"

// mcpSupportedProtocolVersions is the set this endpoint speaks. A client that
// sends any other revision gets 400 instead of having the unknown version
// echoed back as if it had been negotiated. An absent header is allowed: the
// client simply has not negotiated yet.
var mcpSupportedProtocolVersions = map[string]struct{}{"2025-06-18": {}}

// SEP-2243 method/name headers: when present they must match the JSON-RPC
// envelope, and the server mirrors them back on the response.
const (
	mcpMethodHeader = "Mcp-Method"
	mcpNameHeader   = "Mcp-Name"
	// mcpSessionHeader is the Streamable HTTP session handle; the relay is a
	// transparent proxy, so it forwards and mirrors it instead of inventing one.
	mcpSessionHeader = "Mcp-Session-Id"
)

// maxHTTPFrame bounds request bodies. Oversized bodies get HTTP 413 before
// being read into memory.
const maxHTTPFrame = 8 << 20 // 8 MiB

// readHeaderTimeout is the only timeout that touches the first request: it
// bounds the headers, never the response. Body/Write/Idle bounds stop a slow
// client pinning a connection; no latency is added to a normal request.
const (
	httpReadHeaderTimeout = 5 * time.Second
	httpReadTimeout       = 30 * time.Second
	httpIdleTimeout       = 60 * time.Second
)

// Write and upstream deadlines are a pair, so they are variables a test can
// shrink: the upstream call must give up strictly before the write deadline,
// or a hung upstream burns the budget needed to send the -32000 frame back.
var (
	httpWriteTimeout    = 30 * time.Second
	upstreamHTTPTimeout = 25 * time.Second
	// advisoryHTTPGrace bounds how long a reply waits for advisory SO work.
	advisoryHTTPGrace = 100 * time.Millisecond
)

// advisoryGroup guards WaitGroup Add against Wait: a handler must register its
// advisory goroutine before Wait observes zero, and Wait must not return while
// a new Add can still race it.
type advisoryGroup struct {
	mu sync.Mutex
	wg sync.WaitGroup
}

func (g *advisoryGroup) Add(d int) {
	g.mu.Lock()
	g.wg.Add(d)
	g.mu.Unlock()
}

func (g *advisoryGroup) Done() { g.wg.Done() }

func (g *advisoryGroup) Wait() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.wg.Wait()
}

// advisoryWG tracks advisory goroutines a reply no longer waits for. Reads of
// environment-derived state in those goroutines race the next request's
// per-session refresh, so a slow one must not outlive the process test that
// started it; tests drain it before switching HOME.
var advisoryWG advisoryGroup

// listenHTTP binds loopback only. Empty addr means MCP_PROXY_PORT override,
// else 127.0.0.1:0 (OS picks a free port). No port++ retry, no SSE, no
// discovery file. The chosen address is reported in the existing stderr metric.
func httpAuthToken() string { return os.Getenv("MCP_PROXY_HTTP_TOKEN") }

func requireHTTPBearer(w http.ResponseWriter, r *http.Request) bool {
	token := httpAuthToken()
	got := r.Header.Get("Authorization")
	if token == "" || subtle.ConstantTimeCompare([]byte(got), []byte("Bearer "+token)) != 1 {
		writeHTTPJSONError(w, http.StatusUnauthorized, "unauthorized")
		return false
	}
	return true
}

func listenHTTP(addr string) (net.Listener, error) {
	if httpAuthToken() == "" {
		return nil, errors.New("MCP_PROXY_HTTP_TOKEN is required")
	}
	if addr == "" {
		addr = "127.0.0.1:0"
		if p := os.Getenv("MCP_PROXY_PORT"); p != "" {
			addr = "127.0.0.1:" + p
		}
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if host == "" {
		host = "127.0.0.1"
	}
	if !isLoopbackHost(host) {
		return nil, errNonLoopback
	}
	if port != "0" {
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return nil, errInvalidPort
		}
	}
	l, err := net.Listen("tcp", net.JoinHostPort(host, port))
	if err != nil {
		return nil, err
	}
	emitMetric(metric{
		Seq:         1,
		PID:         os.Getpid(),
		Decision:    "passthrough",
		Reason:      "shadow",
		Passthrough: true,
		ListenAddr:  l.Addr().String(),
	})
	return l, nil
}

var (
	errNonLoopback = &httpListenError{"http listen host must be loopback"}
	errInvalidPort = &httpListenError{"invalid http listen port"}
)

type httpListenError struct{ s string }

func (e *httpListenError) Error() string { return e.s }

// setMCPProtocolVersion echoes the client's version on the response - the
// only place that touches the header. Absent header means absent response
// header, and an unsupported revision is never echoed (it gets 400 below).
func setMCPProtocolVersion(w http.ResponseWriter, r *http.Request) {
	if v := r.Header.Get(mcpProtocolVersionHeader); v != "" && protocolVersionSupported(r) {
		w.Header().Set(mcpProtocolVersionHeader, v)
	}
}

func protocolVersionSupported(r *http.Request) bool {
	v := r.Header.Get(mcpProtocolVersionHeader)
	if v == "" {
		return true
	}
	_, ok := mcpSupportedProtocolVersions[v]
	return ok
}

// originAllowed permits clients without Origin (non-browser) and browser
// origins from the exact request Host only, and only when that Host is a
// loopback address the listener accepts. A different origin is rejected with
// 403, including another loopback port or a rebinding hostname.
//
// Note: this is a gate, not CORS. No Access-Control-Allow-Origin is ever sent
// and OPTIONS is answered 405, so a real browser page cannot call this
// endpoint today; the check only stops a browser from sending a cross-origin
// POST through the loopback hole. Adding CORS headers would change
// client-visible routing semantics and is deliberately left out.
func originAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	return transportOriginAllowedParsed(r, u)
}

// sep2243Valid checks optional Mcp-Method/Mcp-Name headers against the frame.
func sep2243Valid(r *http.Request, f frame) bool {
	if v := r.Header.Get(mcpMethodHeader); v != "" && v != f.Method {
		return false
	}
	if v := r.Header.Get(mcpNameHeader); v != "" && v != toolName(f.Params) {
		return false
	}
	return true
}

func mirrorSEP2243(w http.ResponseWriter, r *http.Request) {
	for _, h := range []string{mcpMethodHeader, mcpNameHeader} {
		if v := r.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
}

// upstreamHTTPClient keeps idle connections per host above the 2 of
// http.DefaultTransport, which forces a handshake for almost every concurrent
// probe and collapses throughput under load.
func newUpstreamHTTPClient() *http.Client {
	t, _ := http.DefaultTransport.(*http.Transport)
	tr := t.Clone()
	tr.MaxIdleConns = 256
	tr.MaxIdleConnsPerHost = 256
	// A 30x would replay the body and Mcp-Session-Id to a host the operator
	// never approved; keep the same refusal the provider gate uses.
	return &http.Client{Timeout: upstreamHTTPTimeout, Transport: tr, CheckRedirect: transportRefuseRedirect}
}

var upstreamHTTPClient = newUpstreamHTTPClient()

type proxyResult struct {
	status  int
	body    []byte
	headers http.Header
	failed  bool
}

// requestID reads the JSON-RPC id from a frame so an error reply can echo it
// instead of answering every failure with id:null.
func requestID(body []byte) json.RawMessage {
	var f struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(body, &f) != nil {
		return nil
	}
	return f.ID
}

func proxyHTTP(ctx context.Context, upstream string, body []byte, r *http.Request) proxyResult {
	fail := proxyResult{status: http.StatusOK, body: rpcError(requestID(body), -32000, "upstream unavailable"), failed: true}
	policy := LiveRouterPolicy()
	server, allowed := policy.MCPUpstreamAllowed(upstream)
	if !allowed {
		return proxyResult{status: http.StatusOK,
			body: rpcError(requestID(body), -32001, "blocked: mcp_policy"), failed: true}
	}
	if denied := mcpAuthDenied(server, body, r); denied != nil {
		return proxyResult{status: http.StatusOK, body: denied, failed: true}
	}
	if !mcpProxyToolAllowed(server, body) {
		return proxyResult{status: http.StatusOK,
			body: rpcErrorData(requestID(body), -32001, "blocked: mcp_policy tool_denied", "mcp_policy"), failed: true}
	}
	authAllowed := server.Server != "" || len(policy.MCPServers) == 0
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, upstream, bytes.NewReader(body))
	if err != nil {
		return fail
	}
	req.Header.Set("Content-Type", "application/json")
	// Accept carries the client's response-format preference and Mcp-Session-Id
	// carries its session; dropping either turns a Streamable HTTP conversation
	// into a stream of unrelated one-shot requests.
	for _, h := range []string{mcpProtocolVersionHeader, mcpMethodHeader, mcpNameHeader, mcpSessionHeader, "Accept", "Authorization"} {
		if h == "Authorization" && !authAllowed {
			continue
		}
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	resp, err := upstreamHTTPClient.Do(req)
	if err != nil {
		return fail
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPFrame+1))
	if err != nil {
		return fail
	}
	// maxHTTPFrame+1 tells a full-cap body from a truncated one: only a body
	// past the cap was cut by LimitReader and needs an error frame.
	if int64(len(out)) > maxHTTPFrame {
		return proxyResult{status: http.StatusOK,
			body: rpcError(requestID(body), -32001, "upstream response too large"), failed: true}
	}
	// A 304 has no JSON-RPC body: forwarding it would hand the frontend an
	// empty reply with stale validators attached.
	if resp.StatusCode == http.StatusNotModified {
		return proxyResult{status: http.StatusOK,
			body: rpcError(requestID(body), -32002, "upstream conditional response"), failed: true}
	}
	// CheckRedirect stops the client from following, but the 30x response
	// itself still carries a body the frontend could replay; refuse it here so
	// no redirect target ever sees the request or its session header.
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return proxyResult{status: http.StatusOK,
			body: rpcError(requestID(body), -32003, "upstream redirect refused"), failed: true}
	}
	return proxyResult{status: resp.StatusCode, body: out, headers: resp.Header}
}

func (d *decisionBridge) advisoryHTTP(ctx context.Context, request []byte, f frame) {
	home, _ := userHomeDir()
	d.advisoryHTTPAt(home, ctx, request, f)
}

func (d *decisionBridge) advisoryHTTPAt(home string, ctx context.Context, request []byte, f frame) {
	d.advisoryHTTPAtWithIdentity(home, ctx, request, f, nil)
}

func (d *decisionBridge) advisoryHTTPAtWithIdentity(home string, ctx context.Context, request []byte, f frame, ident *sessionIdentity) {
	if ctx.Err() != nil {
		return
	}
	withGoroutineHome(home, func() {
		var r routeResult
		if ident != nil {
			r, _ = d.decideFrameDetailedChecked(request, *ident)
		} else {
			r, _ = d.decideFrameDetailed(request)
		}
		if ctx.Err() != nil {
			return
		}
		d.advisoryHooks(request)
		recordDecisionReason(r.Reason)
		// Outbound (server -> client) mirror: the HTTP response is already written
		// and flushed, so chain the decision for this direction without delaying it.
		det := receiptDetails{Event: "outbound_response", Force: true,
			FrameID:  safeReceiptField(receiptFrameID(f)),
			TS:       time.Now().UTC().Format(time.RFC3339),
			Identity: ident}
		d.emitReceiptDetailed(r, "response", "", det)
	})
}

// mcpHTTPHandler is the Streamable HTTP JSON-RPC endpoint. With no upstream it
// echoes frames byte-for-byte; with an upstream it proxies. Either way advisory
// decisions run after response flush, never blocking or logging payloads.
func mcpHTTPHandler() http.Handler { return mcpHTTPHandlerUpstream("") }

// rpcErrorData is rpcError with the data object the MCP policy refusal carries.
func rpcErrorData(id json.RawMessage, code int, msg, reason string) []byte {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	p := struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Data    struct {
				Reason string `json:"reason"`
			} `json:"data"`
		} `json:"error"`
	}{JSONRPC: "2.0", ID: id}
	p.Error.Code, p.Error.Message = code, msg
	p.Error.Data.Reason = reason
	b, _ := json.Marshal(p)
	return append(b, '\n')
}

// mcpAuthDenied refuses a policy-matched server that requires Authorization
// when the client sent none. The upstream never sees the request.
func mcpAuthDenied(server MCPPolicy, body []byte, r *http.Request) []byte {
	if !server.RequireAuth || r.Header.Get("Authorization") != "" {
		return nil
	}
	return rpcErrorData(requestID(body), -32001, "blocked: mcp_policy auth_required", "mcp_policy")
}

// mcpProxyToolAllowed enforces the matched upstream server's AllowedTools.
// MCPAllowed in the gate only sees a bare tool name and passes if any
// configured server allows it, so the upstream-bound proxy must check the
// server it is actually about to contact.
func mcpProxyToolAllowed(server MCPPolicy, body []byte) bool {
	if server.Server == "" {
		return true
	}
	f, err := decodeFrame(body)
	if err != nil || !strings.EqualFold(f.Method, "tools/call") {
		return true
	}
	_, tool, ok := mcpCallTarget(f.Params)
	if !ok {
		return false
	}
	if server.permitsTool(tool) {
		return true
	}
	for _, sep := range []string{"/", ":"} {
		prefix := server.Server + sep
		if strings.HasPrefix(tool, prefix) && server.permitsTool(strings.TrimSpace(tool[len(prefix):])) {
			return true
		}
	}
	return false
}

// endHTTPSession retires a Streamable HTTP session. The pin slot keeps an
// invalid identity until the idle TTL prunes it, so a later request with the
// same Mcp-Session-Id is refused as unknown instead of pinning a new identity.
func (d *decisionBridge) endHTTPSession(sid string) bool {
	if !validSessionID(sid) {
		return false
	}
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pruneSessionPins(now)
	if _, ok := d.sessionPins[sid]; !ok {
		return false
	}
	d.sessionPins[sid] = pinnedSession{identity: sessionIdentity{valid: false}, lastSeen: now}
	return true
}

func (d *decisionBridge) sessionActive(sid string) bool {
	if sid == "" {
		return false
	}
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pruneSessionPins(now)
	p, ok := d.sessionPins[sid]
	return ok && p.identity.valid
}

func (d *decisionBridge) sessionEnded(sid string) bool {
	if sid == "" {
		return false
	}
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pruneSessionPins(now)
	p, ok := d.sessionPins[sid]
	return ok && !p.identity.valid
}

var errMCPDeleteBlocked = errors.New("mcp_policy")

// proxyHTTPDelete forwards the client's session termination upstream so the
// upstream session does not outlive the local pin.
func proxyHTTPDelete(ctx context.Context, upstream string, r *http.Request) error {
	policy := LiveRouterPolicy()
	server, allowed := policy.MCPUpstreamAllowed(upstream)
	if !allowed || (server.RequireAuth && r.Header.Get("Authorization") == "") {
		return errMCPDeleteBlocked
	}
	authAllowed := server.Server != "" || len(policy.MCPServers) == 0
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, upstream, nil)
	if err != nil {
		return err
	}
	for _, h := range []string{mcpProtocolVersionHeader, mcpSessionHeader, "Authorization", "Accept"} {
		if h == "Authorization" && !authAllowed {
			continue
		}
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	resp, err := upstreamHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxHTTPFrame+1))
	if resp.StatusCode >= 500 {
		return errors.New("upstream delete failed")
	}
	return nil
}

// writeHTTPJSONError keeps the JSON-RPC endpoint's content type and no-store
// policy consistent on rejection paths too.
func writeHTTPJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func mcpHTTPHandlerUpstream(upstream string) http.Handler {
	d := newDecisionBridge()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w = &httpDeadlineWriter{ResponseWriter: w}
		started := time.Now()
		// A SO mode flip must reach an already-bound handler without a restart
		// (no-restart config contract; soMode() itself is read per request). The
		// oracle pin is re-read at each session start, so a key or endpoint
		// rotated between sessions takes effect without a restart while a
		// rotation inside one session still trips the drift guard.
		enforcing := soMode() == "enforcing"
		// Reply bodies are state snapshots: no heuristic cache may reuse them,
		// including on the error paths below.
		w.Header().Set("Cache-Control", "no-store")
		// MCP requires the negotiated version on every response, not only the
		// ones that carry a frame: mirror it on the rejections below too.
		setMCPProtocolVersion(w, r)
		// The legacy echo endpoint is POST only; a proxied MCP endpoint owns
		// the Streamable HTTP session a DELETE terminates.
		if r.Method == http.MethodDelete && upstream != "" {
			if !originAllowed(r) {
				writeHTTPJSONError(w, http.StatusForbidden, "origin forbidden")
				return
			}
			if !requireHTTPBearer(w, r) {
				return
			}
			sid := r.Header.Get(mcpSessionHeader)
			if !validSessionID(sid) {
				writeHTTPJSONError(w, http.StatusBadRequest, "invalid session")
				return
			}
			if !d.sessionActive(sid) {
				writeHTTPJSONError(w, http.StatusNotFound, "unknown session")
				return
			}
			if err := proxyHTTPDelete(r.Context(), upstream, r); err != nil {
				if errors.Is(err, errMCPDeleteBlocked) {
					writeHTTPJSONError(w, http.StatusForbidden, "blocked: mcp_policy")
					return
				}
				writeHTTPJSONError(w, http.StatusBadGateway, "upstream delete failed")
				return
			}
			d.endHTTPSession(sid)
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Method != http.MethodPost {
			allow := http.MethodPost
			if upstream != "" {
				allow += ", " + http.MethodDelete
			}
			w.Header().Set("Allow", allow)
			writeHTTPJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if !originAllowed(r) {
			writeHTTPJSONError(w, http.StatusForbidden, "origin forbidden")
			return
		}
		if !requireHTTPBearer(w, r) {
			return
		}
		ref, seenRef, refErr := RouterKeyRefFromHeaders(r.Header)
		if refErr != nil {
			writeHTTPJSONError(w, http.StatusBadRequest, "invalid key ref")
			return
		}
		scope := "public"
		if seenRef {
			scope = ref.Scope
		}
		r.Body = boundTransportBody(w, r, maxHTTPFrame)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeHTTPJSONError(w, http.StatusRequestEntityTooLarge, "request too large")
				return
			}
			// A truncated or aborted body used to return without writing a
			// status, which the net/http server answers as 200 with no frame.
			writeHTTPJSONError(w, http.StatusBadRequest, "request unreadable")
			return
		}
		relayLog("client", body)
		f, derr := decodeFrame(body)
		if derr != nil {
			writeHTTPJSONError(w, http.StatusBadRequest, "invalid JSON-RPC")
			return
		}
		if !sep2243Valid(r, f) {
			writeHTTPJSONError(w, http.StatusBadRequest, "invalid MCP headers")
			return
		}
		if !protocolVersionSupported(r) {
			writeHTTPJSONError(w, http.StatusBadRequest, "unsupported MCP protocol version")
			return
		}
		// A terminated session must not pin a fresh identity or reach an
		// upstream after its DELETE.
		sid := r.Header.Get(mcpSessionHeader)
		if d.sessionEnded(sid) {
			writeHTTPJSONError(w, http.StatusNotFound, "unknown session")
			return
		}
		// Auth policy is checked before the session pin and upstream spend.
		if upstream != "" {
			if server, allowed := LiveRouterPolicy().MCPUpstreamAllowed(upstream); allowed {
				if denied := mcpAuthDenied(server, body, r); denied != nil {
					routerAudit("gate", "reason", "mcp-auth-required", "method", f.Method)
					mirrorSEP2243(w, r)
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("X-Content-Type-Options", "nosniff")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(denied)
					return
				}
			}
		}
		// Same runtime guardrail boundary as the bridge, applied to the HTTP
		// body before a session pin or an SO call is spent on it.
		if enforcing {
			policy := LiveRouterPolicy()
			v := policy.GuardrailCheck(guardrailText(body))
			if !v.Refuse {
				v = policy.GuardrailModeration(guardrailText(body), askSOQ)
			}
			if v.Refuse {
				routerAudit("guardrail", "source", "http", "reason", v.Code, "method", f.Method)
				recordDenial("guardrail-" + v.Code)
				setMCPProtocolVersion(w, r)
				mirrorSEP2243(w, r)
				if f.ID == nil {
					w.WriteHeader(http.StatusAccepted)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Content-Type-Options", "nosniff")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(rpcError(f.ID, -32001, "blocked: "+v.Steer))
				return
			}
		}

		// Reserve the session pin only now: a request refused above (method,
		// origin, body, frame, protocol version, auth) must not consume one of
		// the maxSessionPins slots that legitimate sessions need.
		identity, pinned, fresh := d.sessionIdentityForRequest(sid, scope)
		if pinned && !identity.valid {
			writeHTTPJSONError(w, http.StatusNotFound, "unknown session")
			return
		}
		guardKey := ""
		if enforcing {
			guardKey = "http:" + strconv.FormatUint(httpGuardSeq.Add(1), 10)
			if !pinned {
				routerAudit("gate", "reason", "session-pin-unavailable", "method", f.Method)
				recordDenial("http-enforcing")
				mirrorSEP2243(w, r)
				writeHTTPJSONError(w, http.StatusServiceUnavailable, "decision unavailable (session pin)")
				return
			}
			// E1: case-insensitive method, matching enforcingGate's lowercased
			// decision path so an uppercase tools/call cannot skip promotion.
			// promotionOK runs the same bounded SO probe as the bridge guard.
			if strings.EqualFold(f.Method, "tools/call") && !promotionOK() {
				routerAudit("gate", "reason", "promotion-missing", "status", "denied")
				recordDenial("promotion-missing")
				setMCPProtocolVersion(w, r)
				mirrorSEP2243(w, r)
				if f.ID == nil {
					w.WriteHeader(http.StatusAccepted)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Content-Type-Options", "nosniff")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(rpcError(f.ID, -32001, "blocked: promotion preconditions missing"))
				return
			}
			if resp, blocked := d.enforcingGateScoped(guardKey, body, identity); blocked {
				recordDenial("http-enforcing")
				setMCPProtocolVersion(w, r)
				mirrorSEP2243(w, r)
				// Streamable HTTP: a gated notification (no id, no reply) is a 202
				// with no body. Answering 200 + empty JSON body is unparseable.
				if len(resp) == 0 {
					w.WriteHeader(http.StatusAccepted)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Content-Type-Options", "nosniff")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(resp)
				return
			}
		}
		if fresh && !d.commitSessionIdentity(sid, identity) && enforcing {
			d.guard.resolveRead(guardKey, nil)
			routerAudit("gate", "reason", "session-pin-unavailable", "method", f.Method)
			recordDenial("http-enforcing")
			mirrorSEP2243(w, r)
			writeHTTPJSONError(w, http.StatusServiceUnavailable, "decision unavailable (session pin)")
			return
		}

		out := proxyResult{status: http.StatusOK, body: body}
		if upstream != "" {
			out = proxyHTTP(r.Context(), upstream, body, r)
			d.guard.resolveRead(guardKey, out.body)
		} else if enforcing {
			d.guard.resolveRead(guardKey, nil)
		}
		if enforcing && !out.failed {
			policy := LiveRouterPolicy()
			var v GuardrailVerdict
			out.body, v = PostResponseDecision(policy, out.body)
			if v.Refuse {
				routerAudit("guardrail", "source", "http-response", "reason", v.Code, "tool", toolName(f.Params))
			}
			if schema, ok := guardrailSchemaForArgs(toolArgs(f.Params)); ok {
				if rf, derr := decodeFrame(out.body); derr == nil && len(rf.Result) > 0 {
					if sv := policy.GuardrailStructured(schema, guardrailResultText(rf.Result)); sv.Refuse {
						routerAudit("guardrail", "source", "http-response", "reason", sv.Code, "tool", toolName(f.Params))
						if len(f.ID) > 0 {
							out.body = rpcError(f.ID, -32001, "blocked: "+sv.Steer)
						}
					}
				}
			}
		}
		// A notification has no id and expects no reply. Streamable HTTP answers
		// 202 with no body; echoing the frame - or a fabricated {"id":null,...}
		// error - would be an unparseable reply to nobody.
		upstreamFailed := out.failed
		if f.ID == nil {
			var hdr http.Header
			if !out.failed {
				hdr = out.headers.Clone()
				if hdr != nil {
					hdr.Del("Content-Type")
				}
			}
			out = proxyResult{status: http.StatusAccepted, headers: hdr}
		}

		// Only our own frames and JSON bodies are JSON. An upstream HTML error
		// page keeps its own content type instead of being mislabelled.
		contentType := out.headers.Get("Content-Type")
		if out.failed || json.Valid(out.body) {
			contentType = "application/json"
		}
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		setMCPProtocolVersion(w, r)
		mirrorSEP2243(w, r)
		if v := out.headers.Get(mcpSessionHeader); v != "" {
			w.Header().Set(mcpSessionHeader, v)
		}
		for _, h := range []string{mcpMethodHeader, mcpNameHeader} {
			if r.Header.Get(h) != "" {
				continue
			}
			v := out.headers.Get(h)
			if h == mcpMethodHeader && v != f.Method {
				continue
			}
			if h == mcpNameHeader && v != toolName(f.Params) {
				continue
			}
			if v != "" {
				w.Header().Set(h, v)
			}
		}
		// FA14.1: decision outcome headers. The advisory result is not consulted
		// here, so report mode and unknown cache/confidence rather than a
		// fabricated raw confidence number.
		w.Header().Set("X-Decision-Backend", soMode())
		w.Header().Set("X-Decision-Cache", "unknown")
		w.Header().Set("X-Decision-Confidence", "unknown")
		writesBody := out.status >= 200 && out.status != http.StatusNoContent
		w.Header().Set("X-Decision-Elapsed-MS", strconv.FormatInt(time.Since(started).Milliseconds(), 10))
		w.WriteHeader(out.status)
		if writesBody && len(out.body) > 0 {
			relayLog("server", out.body)
		}
		// 1xx and 204 carry no body; net/http drops a write after those
		// statuses, so skip it instead of relying on that silent discard.
		if writesBody {
			_, _ = w.Write(out.body)
		}
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		// The frame is already on the wire, so advisory work never delays the
		// client, but it still runs inside the handler: a caller that reads the
		// receipt chain or audit trail right after the body must find it. Wait
		// at most advisoryHTTPGrace, then cancel so a blocked SO cannot pin the
		// connection.
		if !enforcing && !upstreamFailed {
			ctx, cancel := context.WithCancel(r.Context())
			done := make(chan struct{})
			home, _ := userHomeDir()
			var advIdent *sessionIdentity
			if pinned {
				advIdent = &identity
			}
			advisoryWG.Add(1)
			go func() {
				defer close(done)
				defer cancel()
				defer advisoryWG.Done()
				defer func() { _ = recover() }()
				d.advisoryHTTPAtWithIdentity(home, ctx, body, f, advIdent)
			}()
			select {
			case <-done:
			case <-time.After(advisoryHTTPGrace):
				cancel()
			}
		}
		// Response already delivered: post-check and outcome recording are
		// metadata only and can never rewrite the body.
		d.routerPostCheck(identity.transportKey, out.body, time.Since(started))
	})
}

// serveHTTP runs the loopback HTTP server with explicit timeouts so a slow
// client cannot pin a connection forever. Optional upstream enables proxy mode;
// empty keeps the legacy echo endpoint used by existing tests.
func serveHTTP(l net.Listener, upstream ...string) error {
	handler := mcpHTTPHandler()
	if len(upstream) > 0 && upstream[0] != "" {
		handler = mcpHTTPHandlerUpstream(upstream[0])
	}
	srv := newTransportServer("", handler, 0)
	return srv.Serve(l)
}
