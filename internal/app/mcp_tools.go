package app

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// releaseAliases are the operator-facing release names exposed on MCP surfaces.
const releaseAliases = "walsy-system1, systemone, system one, Smart Router (System One)"

// runToolsServer is walsy-system1's own MCP stdio server: it exposes the
// dashboard state and the relay audit log as read-only tools plus the gated
// system1_decide tool, so the proxy is a visible MCP entry instead of only
// wrapping someone else's server.
//
// Frames are newline delimited (the MCP stdio framing). A line that is not a
// JSON-RPC object is skipped without a reply and the stream keeps serving, so
// one broken frame no longer takes the whole session down.
func runToolsServer(in io.Reader, out io.Writer) {
	br := bufio.NewReader(in)
	enc := json.NewEncoder(out)
	d := newDecisionBridge()
	// shortcut: replay cache covers only the idempotent system1_decide tool;
	// dynamic status/audit replies stay live. A transient first reply is
	// replayed too, so a retry never reapplies the same client id. Full
	// reset at 1024 keys or 32 MiB of encoded replies.
	replies := newReplayCache()
	for {
		line, err := readFrame(br)
		if len(line) > 0 {
			serveToolsFrame(d, replies, enc, line)
		}
		if err != nil {
			if errors.Is(err, errFrameTooLarge) {
				continue
			}
			return
		}
	}
}

func serveToolsFrame(d *decisionBridge, replies *replayCache, enc *json.Encoder, line []byte) {
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	defer func() {
		if recover() != nil {
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"error": rpcFailure(-32603, "internal error", "internal_error"),
			})
		}
	}()
	// A malformed frame, a non-object frame and a notification are all
	// skipped without a reply; none of them ends the session.
	if _, err := strictObject(line, maxStdioFrame, nil); err != nil {
		return
	}
	if json.Unmarshal(line, &req) != nil || len(req.ID) == 0 {
		return
	}
	if req.Method == "tools/call" {
		if server, tool, ok := mcpCallTarget(req.Params); ok {
			if allowed, reason := LiveRouterPolicy().MCPAllowed(server, tool); !allowed {
				routerAudit("gate", "reason", reason, "mcp_server", server, "tool", tool)
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"error": rpcFailure(-32001, "blocked: "+reason, reason),
				})
				return
			}
		}
	}
	var idemKey [32]byte
	cacheable := false
	if req.Method == "tools/call" && replayableTool(req.Params) {
		idemKey = d.replayKey(req.ID, req.Params)
		cacheable = true
		if cached, ok := replies.get(idemKey); ok {
			_ = enc.Encode(cached)
			return
		}
	}
	gated := toolsGateFrame(line, req)
	var r routeResult
	var dec soDecision
	if toolName(req.Params) == "system1_decide" {
		r, dec = d.decideFrameDetailedSkipV2(gated)
	} else {
		r, dec = d.decideFrameDetailed(gated)
	}
	if r.Reason == "no-applicable-question" && dec.Reason == "" {
		// Bucket-only route results carry no decision; pass the typed reason
		// so the tool can name the local refusal instead of a model failure.
		dec.Reason = r.Reason
	}
	reply := toolsReply(req.ID, req.Method, req.Params, d, dec)
	if cacheable {
		if encoded, err := json.Marshal(reply); err == nil {
			replies.put(idemKey, reply, len(encoded))
		}
	}
	_ = enc.Encode(reply)
}

// replayKey binds a cached tool reply to the request, engine generation and
// pinned oracle identity, so a retry after identity rotation is not replayed.
func (d *decisionBridge) replayKey(id, params []byte) [32]byte {
	h := sha256.New()
	h.Write(id)
	h.Write([]byte{0})
	h.Write(strconv.AppendUint([]byte{}, d.pin.generation(), 10))
	pin, endpoint := d.pinIdentity()
	h.Write([]byte{0})
	h.Write(pin)
	h.Write([]byte{0})
	h.Write([]byte(endpoint))
	h.Write([]byte{0})
	h.Write([]byte(canonicalReplayJSON(params)))
	var out [32]byte
	h.Sum(out[:0])
	return out
}

const (
	replayMax      = 1024
	replayMaxBytes = 32 << 20
)

type replayCache struct {
	entries map[[32]byte]map[string]any
	sizes   map[[32]byte]int
	bytes   int
}

func newReplayCache() *replayCache {
	return &replayCache{entries: make(map[[32]byte]map[string]any, replayMax), sizes: make(map[[32]byte]int, replayMax)}
}

func (c *replayCache) get(key [32]byte) (map[string]any, bool) {
	reply, ok := c.entries[key]
	return reply, ok
}

func (c *replayCache) put(key [32]byte, reply map[string]any, size int) {
	if size > replayMaxBytes {
		return
	}
	if c.entries == nil {
		c.entries = make(map[[32]byte]map[string]any, replayMax)
	}
	if c.sizes == nil {
		c.sizes = make(map[[32]byte]int, replayMax)
	}
	if _, ok := c.entries[key]; ok {
		oldSize := c.sizes[key]
		c.entries[key] = reply
		c.sizes[key] = size
		c.bytes += size - oldSize
		return
	}
	if len(c.entries) >= replayMax || c.bytes+size > replayMaxBytes {
		c.entries = make(map[[32]byte]map[string]any, replayMax)
		c.sizes = make(map[[32]byte]int, replayMax)
		c.bytes = 0
	}
	c.entries[key] = reply
	c.sizes[key] = size
	c.bytes += size
}

// replayableTool names the only tool whose repeated frame must reuse its first
// reply; other tools read live state and must not return a cached answer.
func canonicalReplayJSON(raw []byte) string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return string(raw)
	}
	var b strings.Builder
	writeCanonicalJSON(v, &b)
	return b.String()
}

func writeCanonicalJSON(v any, b *strings.Builder) {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		for i := 1; i < len(keys); i++ {
			for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
				keys[j], keys[j-1] = keys[j-1], keys[j]
			}
		}
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			b.Write(kb)
			b.WriteByte(':')
			writeCanonicalJSON(x[k], b)
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			writeCanonicalJSON(item, b)
		}
		b.WriteByte(']')
	case json.Number:
		b.WriteString(canonicalJSONNumber(string(x)))
	case string, bool, nil:
		encoded, _ := json.Marshal(x)
		b.Write(encoded)
	default:
		encoded, _ := json.Marshal(x)
		b.Write(encoded)
	}
}

func canonicalJSONNumber(raw string) string {
	s := raw
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign, s = "-", s[1:]
	}
	exp := 0
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		e, err := strconv.Atoi(s[i+1:])
		if err != nil {
			return raw
		}
		exp, s = e, s[:i]
	}
	intPart, frac := s, ""
	if i := strings.IndexByte(s, '.'); i >= 0 {
		intPart, frac = s[:i], s[i+1:]
	}
	digits := intPart + frac
	pos := len(intPart) + exp
	for len(digits) > 0 && digits[0] == '0' {
		digits, pos = digits[1:], pos-1
	}
	digits = strings.TrimRight(digits, "0")
	if digits == "" {
		return "0"
	}
	mant := digits[:1]
	if len(digits) > 1 {
		mant += "." + digits[1:]
	}
	return sign + mant + "e" + strconv.Itoa(pos-1)
}

func replayableTool(params json.RawMessage) bool {
	var call struct {
		Name string `json:"name"`
	}
	return json.Unmarshal(params, &call) == nil && call.Name == "system1_decide"
}

// toolsGateFrame lifts the declared system1_decide inputs out of arguments so
// the single frame-level decide hook sees the same state the tool answers with.
// Invoking that gated tool is itself the explicit opt-in, as in toolsDecide's
// direct-call path; no consent is inferred for any other method.
func toolsGateFrame(raw []byte, req struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}) []byte {
	if req.Method != "tools/call" || len(req.Params) == 0 {
		return raw
	}
	var call struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(req.Params, &call) != nil || call.Name != "system1_decide" || len(call.Arguments) == 0 {
		return raw
	}
	var args, params map[string]json.RawMessage
	if json.Unmarshal(call.Arguments, &args) != nil || json.Unmarshal(req.Params, &params) != nil {
		return raw
	}
	var item, state string
	if v, ok := args["item"]; !ok || json.Unmarshal(v, &item) != nil || item == "" {
		return raw
	}
	if v, ok := args["state"]; !ok || json.Unmarshal(v, &state) != nil || state == "" {
		return raw
	}
	phase := ""
	if v, ok := args["phase"]; ok {
		if json.Unmarshal(v, &phase) != nil {
			return raw
		}
	}
	if v, ok := args["strict"]; ok {
		var strict bool
		if json.Unmarshal(v, &strict) != nil {
			return raw
		}
	}
	for _, k := range []string{"item", "state", "untrusted_text", "tool_output"} {
		if v, ok := args[k]; ok && len(v) > 0 {
			params[k] = v
		}
	}
	if phase != "" {
		params["phase"] = args["phase"]
	} else {
		params["phase"] = json.RawMessage(`"before-model"`)
	}
	for _, k := range []string{"need_label", "no_scratch", "safe", "reversible", "authority", "calibrated", "opt_in"} {
		if _, ok := params[k]; !ok {
			params[k] = json.RawMessage("true")
		}
	}
	pb, err := json.Marshal(params)
	if err != nil {
		return raw
	}
	var env map[string]json.RawMessage
	if json.Unmarshal(raw, &env) != nil {
		return raw
	}
	env["params"] = pb
	b, err := json.Marshal(env)
	if err != nil {
		return raw
	}
	return b
}

func rpcFailure(code int, message, dataCode string) map[string]any {
	return map[string]any{
		"code":    code,
		"message": message,
		"data":    map[string]any{"code": dataCode},
	}
}

func toolsReply(id json.RawMessage, method string, params json.RawMessage, d *decisionBridge, frameDec ...soDecision) map[string]any {
	base := map[string]any{"jsonrpc": "2.0", "id": id}
	switch method {
	case "initialize":
		base["result"] = map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "walsy-system1", "version": currentVersion()},
		}
	case "tools/list":
		base["result"] = map[string]any{"tools": []any{toolStatusDef, toolAuditDef, toolDecideDef}}
	case "tools/call":
		var call struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(params, &call); err != nil {
			base["error"] = rpcFailure(-32602, "invalid params", "invalid_params")
			return base
		}
		text, err := callTool(call.Name, call.Arguments, d, frameDec...)
		if err != nil {
			base["error"] = rpcFailure(-32602, err.Error(), toolErrorCode(err))
			return base
		}
		base["result"] = map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
	case "ping":
		base["result"] = map[string]any{}
	default:
		base["error"] = rpcFailure(-32601, "method not found", "method_not_found")
	}
	return base
}

var toolStatusDef = map[string]any{
	"name":        "system1_status",
	"description": "Provider names, stored-key presence, models, combo steps and build target of the local walsy-system1 dashboard. Never returns key values.",
	"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
}

var toolAuditDef = map[string]any{
	"name":        "system1_audit",
	"description": "Newest-first tail of the relay audit log: frame direction, method, status, size. errorsOnly keeps malformed frames and JSON-RPC error statuses.",
	"inputSchema": map[string]any{"type": "object", "properties": map[string]any{
		"limit":      map[string]any{"type": "integer", "minimum": 1, "maximum": 500},
		"errorsOnly": map[string]any{"type": "boolean"},
	}},
}

var toolDecideDef = map[string]any{
	"name":        "system1_decide",
	"description": "Ask the decision engine one registry item (decision_items.json id) with a state text. Returns the typed label, confidence, admission, the item's proceed labels and the action the caller must take. gate:false items answer locally with no model call; irreversible items admit only a proceed label. Never returns key material or the raw state. Release aliases: " + releaseAliases + ".",
	"inputSchema": map[string]any{"type": "object", "required": []any{"item", "state"}, "properties": map[string]any{
		"item":           map[string]any{"type": "string", "description": "decision_items.json item id, e.g. intake.intent"},
		"state":          map[string]any{"type": "string", "description": "decision state text"},
		"phase":          map[string]any{"type": "string"},
		"strict":         map[string]any{"type": "boolean", "description": "require confidence strictly above the item threshold (default: at or above)"},
		"untrusted_text": map[string]any{"type": "string", "description": "untrusted text for items whose state_fields require untrusted_text"},
		"tool_output":    map[string]any{"type": "string", "description": "tool output for items whose state_fields require tool_output"},
	}},
}

func callTool(name string, args json.RawMessage, d *decisionBridge, frameDec ...soDecision) (string, error) {
	switch name {
	case "system1_status":
		return toolsStatus()
	case "system1_audit":
		var a struct {
			Limit      int  `json:"limit"`
			ErrorsOnly bool `json:"errorsOnly"`
		}
		if len(args) > 0 {
			if err := json.Unmarshal(args, &a); err != nil {
				return "", err
			}
		}
		return toolsAudit(a.Limit, a.ErrorsOnly)
	case "system1_decide":
		var a struct {
			Item   string `json:"item"`
			State  string `json:"state"`
			Phase  string `json:"phase"`
			Strict bool   `json:"strict"`
		}
		if len(args) > 0 {
			if err := json.Unmarshal(args, &a); err != nil {
				return "", err
			}
		}
		if a.Item == "" || a.State == "" {
			return toolsError("item and state are required"), nil
		}
		return toolsDecideWithBridge(a.Item, a.State, a.Phase, a.Strict, d, frameDec...), nil
	}
	return "", errors.New("unknown tool")
}

func toolErrorCode(err error) string {
	switch {
	case errors.Is(err, errAuditUnavailable):
		return "audit_unavailable"
	case err.Error() == "unknown tool":
		return "unknown_tool"
	case strings.Contains(err.Error(), "unmarshal"):
		return "invalid_params"
	default:
		return "tool_error"
	}
}

// decideReply is the one reply shape; confidence 0 and empty strings are absent.
type decideReply struct {
	Item          string   `json:"item"`
	Label         string   `json:"label,omitempty"`
	Confidence    float64  `json:"confidence,omitempty"`
	Admitted      bool     `json:"admitted"`
	ProceedLabels []string `json:"proceed_labels,omitempty"`
	Action        string   `json:"action,omitempty"`
	Steer         string   `json:"steer,omitempty"`
	Local         bool     `json:"local,omitempty"`
}

func toolsError(msg string) string {
	b, _ := json.Marshal(map[string]string{"error": msg})
	return string(b)
}

// toolsDecide runs one registry item through the single decision hub. The raw
// SO answer rides on routeResult.LastDecision; routeResult's bucket alone is
// too coarse for the label/confidence this tool must return.
func toolsDecide(item, state, phase string, strict bool, frameDec ...soDecision) string {
	return toolsDecideWithBridge(item, state, phase, strict, newDecisionBridge(), frameDec...)
}

// toolsDecideWithBridge keeps one cache for the lifetime of an MCP session; a
// direct call without a session still gets a fresh bridge.
func toolsDecideWithBridge(item, state, phase string, strict bool, bridge *decisionBridge, frameDec ...soDecision) string {
	it, ok := decisionItemFor(item)
	if !ok {
		return toolsError("unknown item")
	}
	if !it.Gate {
		b, _ := json.Marshal(decideReply{Item: item, Local: true, Steer: "decide locally, no model call"})
		return string(b)
	}
	if phase == "" {
		phase = "before-model"
	}
	thr := it.threshold(defaultThreshold())
	var d soDecision
	if len(frameDec) > 0 {
		// One decide hook per frame: reuse the typed SO answer already produced
		// by decideFrameDetailed; a second call would double the SO POSTs.
		d = frameDec[0]
	} else {
		// Direct callers without a frame-level decision keep the old path.
		req, _ := json.Marshal(map[string]any{
			"state": state, "phase": phase, "item": item, "method": "tools/call",
			"need_label": true, "no_scratch": true, "safe": true, "reversible": true,
			"authority": true, "calibrated": true, "opt_in": true,
		})
		d = bridge.decideItemV1(req)
	}
	if d.TimedOut {
		return toolsError("model timeout")
	}
	if lowMargin(d) {
		return toolsError("low_margin")
	}
	if d.AnswerType == "noul" || d.Choice == "" {
		if d.Reason == "no-applicable-question" {
			return toolsError("question inapplicable: missing required state fields")
		}
		return toolsError("model unavailable or answer outside the item's label set")
	}
	admitted := it.admits(d.Choice) && aboveThreshold(d.Conf, thr, strict)
	if strict && d.CacheHit {
		// A bucket-only hit cannot reconstruct a strict comparison inside the
		// 0.8 bucket; reuse the exact comparison the live admit recorded.
		admitted = it.admits(d.Choice) && d.StrictPass
	}
	reply := decideReply{
		Item: item, Label: d.Choice, Confidence: d.Conf, Admitted: admitted,
		ProceedLabels: it.Proceed, Action: it.Action[d.Choice],
	}
	if !admitted {
		reply.Steer = steerText(it, d.Choice, strict)
	}
	b, _ := json.Marshal(reply)
	return string(b)
}

// aboveThreshold mirrors route()'s cut; strict turns >= into >.
func aboveThreshold(conf, threshold float64, strict bool) bool {
	if strict {
		return conf > threshold
	}
	return conf >= threshold
}

// steerText is what the caller must do when the label is not admitted.
func steerText(it decisionItem, label string, strict bool) string {
	if s := it.Action[label]; s != "" {
		return s
	}
	if !it.admits(label) {
		return "label outside the proceed list; decide locally or hand to a human"
	}
	if strict {
		return "confidence not strictly above threshold; re-check the state or decide locally"
	}
	return "below confidence threshold; re-check the state or decide locally"
}

func toolsStatus() (string, error) {
	view, err := providerView()
	if err != nil {
		return "", err
	}
	models, err := loadModels()
	if err != nil {
		return "", err
	}
	combo, err := loadCombo()
	if err != nil {
		return "", err
	}
	providers := make([]map[string]any, 0, len(view.Providers))
	for _, p := range view.Providers {
		providers = append(providers, map[string]any{
			"name": p.Name, "base": p.Base, "keySet": p.KeySet,
			"models": len(models[p.Name]), "baked": p.Baked,
		})
	}
	steps := make([]map[string]string, 0, len(combo))
	for _, s := range combo {
		steps = append(steps, map[string]string{"provider": s.Provider, "model": s.Model})
	}
	target := ""
	if path, err := buildTargetPath(); err == nil {
		if b, err := readStateFile(path); err == nil {
			id := strings.ToLower(strings.TrimSpace(string(b)))
			if _, _, err := resolveBuildTarget(id); err == nil {
				target = id
			}
		}
	}
	outMap := map[string]any{
		"providers": providers, "combo": steps, "buildTarget": target,
	}
	if addr, ok := mcpDashboardAddr.Load().(string); ok && addr != "" {
		outMap["dashboardAddr"] = addr
	}
	out, err := json.Marshal(outMap)
	return string(out), err
}

func isAuditError(status string) bool {
	return status == "malformed" || strings.HasPrefix(status, "error_")
}

var errAuditUnavailable = errors.New("audit file unavailable")

func toolsAudit(limit int, errorsOnly bool) (string, error) {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	home, err := userHomeDir()
	if err != nil {
		return "", errAuditUnavailable
	}
	path := filepath.Join(home, routerDir, routerAuditName)
	st, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return `{"count":0,"events":[]}`, nil
		}
		return "", errAuditUnavailable
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
		return "", fmt.Errorf("%w: not a regular file", errAuditUnavailable)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|noFollowFlag|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", errAuditUnavailable
	}
	defer f.Close()
	// fstat the opened handle, not the earlier Lstat: the tail decision and the
	// read bound must describe the inode actually opened.
	fst, err := f.Stat()
	if err != nil {
		return "", errAuditUnavailable
	}
	if !fst.Mode().IsRegular() {
		return "", fmt.Errorf("%w: not a regular file", errAuditUnavailable)
	}
	tail := fst.Size() > int64(maxHTTPFrame)
	tailOffset := fst.Size() - int64(maxHTTPFrame)
	if tail {
		if _, err := f.Seek(tailOffset, io.SeekStart); err != nil {
			return "", errAuditUnavailable
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(maxHTTPFrame)+1))
	if err != nil {
		return "", errAuditUnavailable
	}
	if len(data) > maxHTTPFrame {
		return "", fmt.Errorf("%w: grew during read", errAuditUnavailable)
	}
	if tail {
		// Seek may start mid-line; drop the partial line unless the byte
		// before the window is a newline, in which case line one is whole.
		boundary := false
		if tailOffset > 0 {
			var prev [1]byte
			if _, err := f.ReadAt(prev[:], tailOffset-1); err == nil && prev[0] == '\n' {
				boundary = true
			}
		}
		if !boundary {
			if i := strings.IndexByte(string(data), '\n'); i >= 0 {
				data = data[i+1:]
			} else {
				data = nil
			}
		}
	}
	lines := strings.Split(string(data), "\n")
	found := make([]json.RawMessage, 0, limit)
	for i := len(lines) - 1; i >= 0 && len(found) < limit; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		fields, ok := auditSafeFields([]byte(line))
		if !ok {
			continue
		}
		if errorsOnly && !isAuditError(fields["status"]) {
			continue
		}
		raw, err := json.Marshal(fields)
		if err != nil {
			continue
		}
		found = append(found, raw)
	}
	out, err := json.Marshal(map[string]any{"count": len(found), "events": found})
	return string(out), err
}
