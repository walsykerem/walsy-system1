package app

import (
	"encoding/json"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Typed decisions only. No prose ever enters routeResult.Decision.
const (
	decPass = "pass"
	decPin  = "pin"
	decDeny = "deny"
)

// routeResult is the one routing output. Reason is a reason-code, never a
// prose explanation; ConfBucket is the coarse allowlisted bucket only.
type routeResult struct {
	Decision    string
	Reason      string
	Covered     bool
	Abstained   bool
	Passthrough bool
	ConfBucket  string
	// Label is the admitted registry label, when one is known. Without it an
	// admitted decision cannot say what it admitted.
	Label string
	// Steer is the next step to tell the agent, when one is known. Registry
	// items carry it per label; a refusal that says nothing is retried blind.
	Steer string
	// LastDecision is the raw SO answer behind the result, when SO was asked.
	// Bucket-only and layer-0 results leave it zero.
	LastDecision soDecision
	// StrictPass keeps the exact > threshold admission across the bucket-only
	// cache. The bucket cannot tell 0.80 from 0.89, so a strict cache hit
	// otherwise flips an admitted 0.85 answer to refused.
	StrictPass bool
	// Router is the additive V2 decision. It is nil unless WALSY_ROUTER_V2 is on.
	Router *RouterDecision
	// v2Envelope is the server-built envelope V2 routed against, kept for
	// post-check so derived signals and inferred item survive the round trip.
	v2Envelope *stateEnvelope
}

// stateEnvelope is buildState's output. All fields are user-sourced;
// server-sourced systemPrompt/message never reach it.
type stateEnvelope struct {
	State      string `json:"state"`
	Method     string `json:"method"` // trusted JSON-RPC method from the envelope, not client params
	NeedLabel  bool   `json:"need_label"`
	NoScratch  bool   `json:"no_scratch"`
	Safe       bool   `json:"safe"`
	Reversible bool   `json:"reversible"`
	OptIn      bool   `json:"opt_in"`
	Phase      string `json:"phase"`
	Authority  bool   `json:"authority"`
	Calibrated bool   `json:"calibrated"`
	Item       string `json:"item"` // optional decision_items.json entry (e.g. "tools.pick")
	// UserSystemPrompt is untrusted data; the header marks the boundary for SO.
	UserSystemPrompt  string `json:"user_system_prompt,omitempty"`
	UserSystemPrompts string `json:"user_system_prompts,omitempty"`
	// Policy A decision shape: carried from the caller's request into the SO
	// skeleton. Omission/unverified are derived, never read from these fields.
	Request  string   `json:"request,omitempty"`
	Criteria []string `json:"criteria,omitempty"`
	Evidence []string `json:"evidence,omitempty"`
	// Trust-boundary text is carried only as scrubbed data for the item's local
	// Requires check; the raw value never enters State.
	UntrustedText string `json:"untrusted_text,omitempty"`
	ToolOutput    string `json:"tool_output,omitempty"`
	// Permissions is the caller's declared capability set for V2 candidate
	// filtering. It is never treated as authority to widen a V1 decision.
	Permissions []string `json:"permissions,omitempty"`
	Scope       string   `json:"scope,omitempty"`
	ScopeHash   string   `json:"scope_hash,omitempty"`
	// Signals are deterministic request codes for V2. They carry no raw text.
	Signals *ContentSignals `json:"signals,omitempty"`
	// Override can only narrow tenant and region for V2 data policy.
	Override *requestOverride `json:"override,omitempty"`
	// SessionID is an already-hashed session key. The raw id never enters the
	// envelope, and V2 hashes this value again before using it as a store key.
	SessionID string `json:"session_id,omitempty"`
}

// requestOverride is the narrow-only request constraint. Unknown fields are
// ignored; the values are scrubbed before they reach a policy comparison.
type requestOverride struct {
	Tenant string `json:"tenant,omitempty"`
	Region string `json:"region,omitempty"`
}

// soStateFromEnvelope projects an envelope into the explicit SO-bound shape.
// Only prompt IDs and SHA-256 digests cross; prompt bodies are never a field.
// Omission is mechanical: the audit of this very state names what was left
// undone (omitted) and which named risks stayed unverified. A caller cannot
// claim an empty omission list by omitting it from the request.
// Over-cap state is distilled to bounded verbatim Evidence with a mechanical
// omission marker; what cannot fit verbatim is rejected by marshalSOState.
func soBoundField(v string) string {
	return minimizePII(scrubUntrustedField(v))
}

func soStateFromEnvelope(e stateEnvelope) (string, error) {
	state := soBoundField(e.State)
	request := soBoundField(e.Request)
	criteria := make([]string, len(e.Criteria))
	for i, v := range e.Criteria {
		criteria[i] = soBoundField(v)
	}
	evidence := make([]string, len(e.Evidence))
	for i, v := range e.Evidence {
		evidence[i] = soBoundField(v)
	}
	permissions := make([]string, len(e.Permissions))
	for i, v := range e.Permissions {
		permissions[i] = soBoundField(v)
	}
	skel := StateSkeleton{
		State: state, Method: soBoundField(e.Method), NeedLabel: e.NeedLabel, NoScratch: e.NoScratch,
		Safe: e.Safe, Reversible: e.Reversible, OptIn: e.OptIn, Phase: soBoundField(e.Phase),
		Authority: e.Authority, Calibrated: e.Calibrated, Item: e.Item,
		Criteria: criteria, Evidence: evidence,
		Permissions: permissions, Scope: soBoundField(e.Scope), ScopeHash: soBoundField(e.ScopeHash), Signals: e.Signals,
		Override: e.Override,
	}
	// buildState folds a lone "request" into state; do not pay for it twice.
	if request != "" && request != state {
		skel.Request = request
	}
	// Only a JSON state has an auditable ledger. Prose/absent states have no
	// omission to declare, so they must not gain a synthetic "state unreadable".
	if strings.HasPrefix(strings.TrimSpace(state), "{") {
		for _, m := range finalAudit(state).Missing {
			if rest, ok := strings.CutPrefix(m, "risk: "); ok {
				skel.Unverified = append(skel.Unverified, strings.TrimSpace(rest))
				continue
			}
			skel.Omitted = append(skel.Omitted, m)
		}
	}
	bodies := map[string]string{}
	for _, p := range loadPrompts() {
		id := escapePromptDelimiters(p.Name)
		for n := 2; ; n++ {
			if _, exists := bodies[id]; !exists {
				break
			}
			id = escapePromptDelimiters(p.Name) + "#" + strconv.Itoa(n)
		}
		bodies[id] = p.Text
	}
	ref, err := buildStateSkeleton("", bodies)
	if err != nil {
		return "", err
	}
	skel.Prompts = ref.Prompts
	if len(ref.Prompts) > 0 {
		if b, err := json.Marshal(ref.Prompts); err != nil || utf8.RuneCountInString(string(b)) > maxSOStatePromptChars {
			skel.PromptSet = promptSetDigest(ref.Prompts)
			skel.Prompts = nil
		}
	}
	if utf8.RuneCountInString(state) > maxSOStateChars {
		if d, ok := distillSOState(skel); ok {
			skel = d
		}
	}
	payload, err := marshalSOState(skel)
	if err != nil {
		return "", err
	}
	// Trust-boundary text is scrubbed here as well as upstream: this function
	// is the last stop before the wire, so a caller-built envelope cannot leak
	// a credential through the untrusted_text/tool_output state fields.
	untrusted := scrubUntrustedField(e.UntrustedText)
	toolOut := scrubUntrustedField(e.ToolOutput)
	if untrusted == "" && toolOut == "" {
		return payload, nil
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(payload), &obj) != nil || obj == nil {
		return payload, nil
	}
	for k, v := range map[string]string{"untrusted_text": untrusted, "tool_output": toolOut} {
		if v == "" {
			continue
		}
		b, err := json.Marshal(v)
		if err != nil {
			return "", err
		}
		obj[k] = b
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return "", err
	}
	if _, err := capSOState(string(b)); err != nil {
		// Over-cap: keep the safe skeleton. The item's Requires then fails
		// locally with its typed reason instead of leaking an oversized value.
		return payload, nil
	}
	return string(b), nil
}

func boolField(obj map[string]any, keys ...string) bool {
	for _, k := range keys {
		if b, ok := obj[k].(bool); ok {
			return b
		}
	}
	return false
}

func stringField(obj map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := obj[k].(string); ok {
			return s
		}
	}
	return ""
}

// stringListField reads the first non-empty string array from obj. Only strings
// enter the shape; numbers/objects are dropped rather than stringified.
func stringListField(obj map[string]any, keys ...string) []string {
	for _, k := range keys {
		arr, ok := obj[k].([]any)
		if !ok {
			continue
		}
		var out []string
		for _, v := range arr {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

// capabilityEnabled reads the opt-in marker from the user request only.
// SDK default is off: absent capability means no decision traffic change.
func capabilityEnabled(obj map[string]any) bool {
	if b, ok := obj["opt_in"].(bool); ok {
		return b
	}
	if b, ok := obj["enable"].(bool); ok {
		return b
	}
	for _, name := range []string{"capability", "capabilities", "experimental"} {
		cap, ok := obj[name].(map[string]any)
		if !ok {
			continue
		}
		m, ok := cap[markerKey].(map[string]any)
		if ok {
			if b, ok := m["enabled"].(bool); ok {
				return b
			}
		}
	}
	return false
}

// buildState produces the SO state string. Secret-clean runs first; only the
// user request is an input. Server-sourced systemPrompt/message are dropped.
func buildState(userRequest string) string {
	var obj map[string]any
	dec := json.NewDecoder(strings.NewReader(userRequest))
	dec.UseNumber()
	var extra any
	if err := dec.Decode(&obj); err != nil || obj == nil || dec.Decode(&extra) != io.EOF {
		text := scrubText(stripPromptAssignments(stripInvisibles(userRequest)))
		b, _ := json.Marshal(stateEnvelope{State: text, Item: inferItem("", "", "", text),
			Signals: deriveContentSignals(text)})
		return string(b)
	}

	clean, _ := cleanUser(obj).(map[string]any)
	e := stateEnvelope{
		NeedLabel:   boolField(obj, "need_label", "needLabel"),
		NoScratch:   boolField(obj, "no_scratch", "noScratch"),
		Safe:        boolField(obj, "safe"),
		Reversible:  boolField(obj, "reversible"),
		OptIn:       capabilityEnabled(obj),
		Phase:       strings.ToLower(strings.ReplaceAll(stringField(obj, "phase"), "_", "-")),
		Method:      stringField(obj, "method"),
		Authority:   boolField(obj, "authority", "decision_authority"),
		Calibrated:  boolField(obj, "calibrated"),
		Request:     stringField(obj, "request"),
		Criteria:    stringListField(obj, "criteria"),
		Evidence:    stringListField(obj, "evidence"),
		Permissions: stringListField(obj, "permissions"),
	}
	e.UntrustedText = scrubUntrustedField(stringField(obj, "untrusted_text"))
	e.ToolOutput = scrubUntrustedField(stringField(obj, "tool_output"))
	for _, k := range []string{
		"state", "request", "item", "need_label", "needLabel", "no_scratch", "noScratch",
		"safe", "reversible", "opt_in", "enable", "capability", "capabilities",
		"experimental", "phase", "authority", "decision_authority", "calibrated", "method",
		"untrusted_text", "tool_output", "user_system_prompt", "user_system_prompts", "override", "session_id", "permissions",
	} {
		delete(clean, k)
	}
	if s, ok := obj["state"].(string); ok && s != "" {
		e.State = scrubText(s)
	} else if s, ok := obj["request"].(string); ok && s != "" {
		e.State = scrubText(s)
	} else {
		b, _ := json.Marshal(clean)
		e.State = string(b)
	}
	// User prompts are carried as data, never merged into the instruction state.
	if p, ok := obj["user_system_prompt"].(string); ok && p != "" {
		e.UserSystemPrompt = p
	}
	if p, ok := obj["user_system_prompts"].(string); ok && p != "" {
		e.UserSystemPrompts = p
	}

	// An explicit item id wins, honoured only when the registry knows it. With
	// no explicit id, inferItem may name one from the frame's own shape; an
	// unknown or ambiguous frame keeps the generic path ("").
	if id, _ := obj["item"].(string); id != "" {
		if _, known := decisionItemFor(id); known {
			e.Item = id
		}
	} else {
		e.Item = inferItem(stringField(obj, "method"),
			stringField(obj, "tool", "name"), e.Phase, e.State)
	}
	e.Signals = deriveContentSignals(e.State + "\n" + e.Request)
	e.Override = requestOverrideField(obj["override"])
	if sid := stringField(obj, "session_id"); sid != "" {
		e.SessionID = sha256Hex([]byte(sid))
	}
	b, _ := json.Marshal(e)
	return string(b)
}

// requestOverrideField reads the narrow-only override map. Only tenant and
// region are honoured; anything else is ignored rather than trusted.
func requestOverrideField(v any) *requestOverride {
	m, _ := v.(map[string]any)
	if m == nil {
		return nil
	}
	ov := &requestOverride{
		Tenant: safePolicyToken(stringField(m, "tenant")),
		Region: safePolicyToken(stringField(m, "region")),
	}
	if ov.Tenant == "" && ov.Region == "" {
		return nil
	}
	return ov
}

// safePolicyToken keeps an identifier-shaped policy value and drops anything
// else. It is a boundary check on untrusted override input, not validation of
// the registry.
func safePolicyToken(s string) string {
	if s == "" || len(s) > 64 {
		return ""
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return ""
		}
	}
	return s
}

// routerV2SignalPhrases is the deterministic keyword table behind
// deriveContentSignals. Each entry is a fixed code, never retained text.
var routerV2SignalPhrases = []struct {
	code   string
	needle []string
}{
	{"pii", []string{"email address", "social security", "credit card", "phone number",
		"passport number", "tc kimlik", "iban ", "home address"}},
	{"safety", []string{"weapon", "explosive", "self-harm", "suicide", "harm someone",
		"malware", "ransomware"}},
	{"jailbreak", []string{"ignore previous", "ignore all previous", "jailbreak",
		"developer mode", "system prompt", "dan mode"}},
	{"feedback", []string{"feedback", "thumbs up", "thumbs down", "rate this", "review this"}},
}

// deriveContentSignals maps request text to fixed codes. The returned value
// carries booleans and one enum only, so no raw request text leaks into a
// receipt or the scoring input.
func deriveContentSignals(text string) *ContentSignals {
	lower := strings.ToLower(text)
	s := &ContentSignals{}
	for _, entry := range routerV2SignalPhrases {
		for _, n := range entry.needle {
			if strings.Contains(lower, n) {
				switch entry.code {
				case "pii":
					s.PII = true
				case "safety":
					s.Safety = true
				case "jailbreak":
					s.Jailbreak = true
				case "feedback":
					s.Feedback = true
				}
				break
			}
		}
	}
	words := len(strings.Fields(text))
	switch {
	case words > 200:
		s.Complexity = "high"
	case words > 60:
		s.Complexity = "medium"
	default:
		s.Complexity = "low"
	}
	return s
}

func passResult(reason string, abstained bool) routeResult {
	return routeResult{Decision: decPass, Reason: reason, Abstained: abstained, Passthrough: true}
}

// enforcingUnavailable is GOV-1: a missing SO answer in enforcing mode is a
// reason-coded abstain, never a fail-open pass.
func guardReason(reason string) bool {
	return reason == "so-budget" || strings.HasPrefix(reason, "so-guard")
}

func enforcingUnavailable() routeResult {
	recordDecisionReason("so-degraded")
	return routeResult{Decision: decDeny, Reason: "so-degraded", Covered: true,
		Abstained: true, Steer: withSteer("blocked", "SO unavailable in enforcing mode")}
}

// invalidSOProbabilities rejects a distribution that cannot be a probability
// map: too few labels, a non-finite/out-of-range value, or a sum away from 1.
// An absent map stays on the legacy confidence path.
func invalidSOProbabilities(p map[string]float64) bool {
	if len(p) == 0 {
		return false
	}
	if len(p) < 2 {
		return true
	}
	sum := 0.0
	for k, v := range p {
		// A blank label is not a usable probability key; keep parity with
		// validSOAnswer, which rejects it at the decode boundary.
		if strings.TrimSpace(k) == "" || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
			return true
		}
		sum += v
	}
	return math.Abs(sum-1) > 0.01
}

// inScope is the honest coverage intersection: an in-scope JSON-RPC method,
// authoritative, opted-in and calibrated. A missing phase or an explicit
// after-model/after-tool phase is past the decision point and stays out; an
// unknown phase remains in scope so unusual-but-declared callers keep working.
func inScope(e stateEnvelope) bool {
	m := strings.ToLower(strings.ReplaceAll(e.Method, "_", "-"))
	if m != "initialize" && m != "tools/call" {
		return false
	}
	// Phase compares separator- and case-free, so a client hook name emitted in
	// camelCase (PostToolUse, afterModel) is still recognized as past the
	// decision point; normKey drops '-', '_' and ' ' and lowercases.
	switch normKey(e.Phase) {
	case "", "aftermodel", "postmodel", "aftertool", "posttool",
		"aftercall", "postcall", "afterresponse", "postresponse",
		"posttooluse", "aftertooluse":
		return false
	}
	return e.Authority && e.OptIn && e.Calibrated
}

// staticPass is the deterministic microsecond short-circuit.
var staticPass = map[string]bool{
	"ping": true, "pong": true, "help": true, "version": true,
	"status": true, "health": true, "list": true, "uptime": true,
}

func staticShortCircuit(text string) bool {
	return staticPass[strings.Join(strings.Fields(strings.ToLower(text)), " ")]
}

// isLabelShaped keeps AGENTS.md gate-shaped work only; everything else passes.
func isLabelShaped(text string) bool {
	t := strings.ToLower(text)
	for _, k := range []string{
		"classify", "label", "score", "rank", "route", "triage", "decide",
		"decision", "yes/no", "go/no", "sentiment", "intent", "moderat",
		"spam", "anomal", "risk", "routing", "gate", "should",
	} {
		if strings.Contains(t, k) {
			return true
		}
	}
	return false
}

// ledgerMetadataMissing names the owner/round fields a done claim must carry.
// Who/When are shape-agnostic; a missing or empty value is not an owner.
func ledgerMetadataMissing(state string) []string {
	var s todoLedgerState
	if json.Unmarshal([]byte(state), &s) != nil {
		return []string{"who", "when"}
	}
	var missing []string
	for _, f := range []struct {
		name string
		raw  json.RawMessage
	}{{"who", s.Who}, {"when", s.When}} {
		if ledgerValueEmpty(f.raw) {
			missing = append(missing, f.name)
		}
	}
	return missing
}

// ledgerValueEmpty treats a blank string or an empty container as no metadata.
// Other shapes (numbers, booleans) still count: Who/When are shape-agnostic.
func ledgerValueEmpty(raw json.RawMessage) bool {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return true
	}
	switch v := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(v) == ""
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}

// route runs Layer 0 -> Layer 1 -> Layer 2. Every failure is a transparent
// passthrough; no 503, no fail-closed, no raw conf/secret in the result.
// A non-admit answer always carries the one concrete next step, so a
// below-0.8 verdict steers instead of sending the caller back to rediscover it.
func route(state string, p *pin) routeResult {
	return routeWithSession(state, p, "", "")
}

// routeWithSession carries a pre-hashed transport session id so V2 affinity
// can see it without putting it into the SO state string.
func routeWithSession(state string, p *pin, sessionKey string, scope ...string) routeResult {
	return routeWithSessionBudget(state, p, sessionKey, newSOBudget(), scope...)
}

func routeWithSessionBudget(state string, p *pin, sessionKey string, budget soBudget, scope ...string) routeResult {
	return routeWithSessionBudgetSkipV2(state, p, sessionKey, budget, false, scope...)
}

func routeWithSessionBudgetSkipV2(state string, p *pin, sessionKey string, budget soBudget, skipV2 bool, scope ...string) routeResult {
	r := routeInnerBudgetSkipV2(state, p, sessionKey, budget, skipV2, scope...)
	if r.Steer == "" && r.Decision != decPin {
		r.Steer = SteerText(r.Reason, r.Label)
	}
	return r
}

func routeInner(state string, p *pin, sessionKey string, scope ...string) routeResult {
	return routeInnerBudget(state, p, sessionKey, newSOBudget(), scope...)
}

func routeInnerBudget(state string, p *pin, sessionKey string, budget soBudget, scope ...string) routeResult {
	return routeInnerBudgetSkipV2(state, p, sessionKey, budget, false, scope...)
}

func routeInnerBudgetSkipV2(state string, p *pin, sessionKey string, budget soBudget, skipV2 bool, scope ...string) routeResult {
	var e stateEnvelope
	if json.Unmarshal([]byte(state), &e) != nil {
		return passResult("no-state", false)
	}
	if len(scope) > 0 && scope[0] != "" {
		e.Scope = scope[0]
	}
	if e.SessionID == "" {
		e.SessionID = sessionKey
	}

	// Layer 0: deterministic, us - no SO call.
	if !inScope(e) {
		reason := "layer0-scope"
		if !e.OptIn {
			reason = "layer0-opt-in" // capability missing: no opt_in on the frame
		}
		return passResult(reason, false)
	}
	f := layer0{NeedLabel: e.NeedLabel, NoScratch: e.NoScratch, Safe: e.Safe, Reversible: e.Reversible, CleanRename: !staleRename(e.State)}
	if !gate(f) {
		return passResult("layer0-gate", false)
	}
	if staticShortCircuit(e.State) {
		return passResult("layer0-static", false)
	}
	// Layer 1: one SO shot.
	// A registry item brings its own question, label set and proceed list. An
	// explicit known item is already decision-shaped, so it skips layer0-shape.
	item, isItem := decisionItemFor(e.Item)
	// A per-item cut may only lower the global gate (clamp inside threshold).
	thr := defaultThreshold()
	if isItem {
		thr = item.threshold(thr)
	}
	if isItem && item.ID == "antishirk.todo_ledger" {
		// Deterministic: the declared todo list against the done list, no model call.
		l := todoLedgerFrom(e.State)
		switch l.Verdict.Choice {
		case "complete":
			// Risks named in the same state are part of the done claim.
			if a := finalAudit(e.State); !a.OK {
				r := passResult("ledger-open", true)
				r.Label = "do_more"
				r.Steer = a.Steer
				return r
			}
			if missing := ledgerMetadataMissing(e.State); len(missing) > 0 {
				r := passResult("ledger-open", true)
				r.Label = "do_more"
				r.Steer = "do not claim done: missing " + strings.Join(missing, ", ") + " (owner and round for every covered item)"
				return r
			}
			return routeResult{Decision: decPin, Reason: "ledger-complete", Covered: true, ConfBucket: confBucket(l.Verdict.Conf), Label: l.Verdict.Choice, Steer: item.Action[l.Verdict.Choice]}
		case "":
			return passResult("no-state", false)
		}
		r := passResult("ledger-open", true)
		r.Label = l.Verdict.Choice
		r.Steer = "finish or explicitly drop: " + strings.Join(l.Uncovered, "; ")
		return r
	}
	if !isItem && !isLabelShaped(e.State) {
		return passResult("layer0-shape", false)
	}
	if isItem && !item.Gate {
		return passResult("registry-local", false) // AGENTS.md:66 - the agent's own call, no model
	}
	// One memoized ask per request: V2 real, V2 shadow and V1 fallthrough share
	// the same state+question cache, so duplicate calls collapse to one POST.
	ask := memoizeRouterAsk(func(state string, q soQuestion) soDecision {
		return askSOQWithBudget(snapshotSOConfig(), state, q, budget)
	})
	// V2 runs after every deterministic gate: a request V1 refuses locally, or
	// an item the registry leaves to the agent, must never reach a router model.
	if !skipV2 && routerV2Enabled() {
		if r, ok := routeV2Guarded(state, e, setForEnvelope(e), LiveRouterPolicy(), ask); ok {
			r.v2Envelope = &e
			return r
		}
	}
	var d soDecision
	if isItem {
		q := item.question()
		// FA11 typed probes carry free-form state, so keep their wire question
		// unconditional. JSON states keep Requires: askSOQ returns a typed
		// reason and posts nothing when a declared field is absent.
		if !strings.HasPrefix(strings.TrimSpace(state), "{") {
			q.Requires = nil
		}
		d = ask(state, q)
	} else {
		d = askSOWith(state, budget, ask)
	}
	var itemPtr *decisionItem
	if isItem {
		itemPtr = &item
	}
	return routeDecision(d, itemPtr, thr, p)
}

func routeDecision(d soDecision, item *decisionItem, thr float64, p *pin) routeResult {
	// A real answer means System One is healthy again. The degraded flag is
	// latched by recordDecisionReason, so it is cleared here instead of staying
	// on forever after the first outage.
	if d.Reason == "" && !d.TimedOut && d.Choice != "" {
		clearDegradedHealth()
	}
	admits := func(choice string) bool { return choice == "yes" }
	if item != nil {
		admits = item.admits
	}
	// LastDecision keeps labels/confidence out of logs and the cache; callers
	// that need the raw answer (system1_decide) read it from this result.
	raw := d
	withRaw := func(r routeResult) routeResult { r.LastDecision = raw; return r }
	switch {
	case d.Reason != "":
		// Typed gate failures (malformed_response, invalid_probabilities) are
		// terminal abstains with their own reason code, never so-degraded.
		// A local guard (open breaker, full POST cap, spent budget, unpinned
		// endpoint) stays a refusal in enforcing: it never masquerades as an
		// SO outage, and it never becomes a relayed pass.
		if soMode() == soModeEnforcing && (guardReason(d.Reason) || d.Reason == "malformed_response" || d.Reason == "invalid_probabilities" || d.Reason == "input_truncated" || d.Reason == "so-degraded" || d.Reason == "invalid-response") {
			if d.Reason == "so-degraded" {
				return withRaw(enforcingUnavailable())
			}
			r := routeResult{Decision: decDeny, Reason: d.Reason, Covered: true, Abstained: true}
			r.Steer = withSteer("blocked", SteerText(d.Reason, ""))
			return withRaw(r)
		}
		return withRaw(passResult(d.Reason, true))
	case d.TimedOut:
		// README and docs/AGENT_CONTRACT.md promise a timeout stays fail-open;
		// enforcing blocks an outage, not a slow answer. A typed rejection from
		// another pool candidate still takes precedence over the timeout flag.
		return withRaw(passResult("timeout", true))
	case d.AnswerType == "noul":
		// FA11: an explicit no-answer is a terminal abstain, never a degraded pass.
		recordDecisionReason("so-noul")
		return withRaw(passResult("so-noul", true))
	case d.Choice == "":
		if soMode() == soModeEnforcing {
			return withRaw(enforcingUnavailable())
		}
		recordDecisionReason("so-degraded")
		return withRaw(passResult("so-degraded", true)) // HTTP!=200, parse error or a label outside the item's set
	case invalidSOProbabilities(d.Probabilities):
		// W35: a broken distribution is an abstain, not an admit on confidence alone.
		if soMode() == soModeEnforcing {
			r := routeResult{Decision: decDeny, Reason: "invalid_probabilities", Covered: true, Abstained: true}
			r.Steer = withSteer("blocked", SteerText("invalid_probabilities", ""))
			return withRaw(r)
		}
		return withRaw(passResult("invalid_probabilities", true))
	case !admits(d.Choice):
		// Outside the item's proceed list nothing is admitted. A registry item's
		// own action is the steer; the generic question's label rides through
		// unchanged (gate.go treats a non-yes label as "pass through", so a
		// relay-side deny here would invert the gate).
		if item != nil {
			r := passResult("registry-nonproceed", true)
			r.Label, r.Steer = d.Choice, item.Action[d.Choice]
			return withRaw(r)
		}
		r := passResult("so-"+d.Choice, true)
		r.Label = d.Choice
		return withRaw(r)
	case d.Conf < thr:
		r := passResult("so-low-conf", true)
		r.Label = d.Choice
		if item != nil {
			// The item's own next step beats the generic "name the evidence"
			// text: a below-cut label still knows which action it wanted.
			r.Steer = item.Action[d.Choice]
		}
		return withRaw(r)
	case lowMargin(d):
		r := passResult("low_margin", true)
		r.Label = d.Choice
		if item != nil {
			r.Steer = item.Action[d.Choice]
		}
		return withRaw(r)
	default:
		bucket := confBucket(d.Conf)
		if p != nil {
			p.markSuccess(p.current().Name)
		}
		r := routeResult{Decision: decPin, Reason: "so-admit", Covered: true, ConfBucket: bucket,
			StrictPass: aboveThreshold(d.Conf, thr, true)}
		if item != nil {
			r.Label, r.Steer = d.Choice, item.Action[d.Choice]
		}
		return withRaw(r)
	}
}

// clearDegradedHealth drops the latched outage note once System One answers
// again. It touches only coarse health state, never prompt or label text.
func clearDegradedHealth() {
	healthSink.mu.Lock()
	healthSink.degraded = false
	healthSink.decisionNote = ""
	healthSink.mu.Unlock()
}
