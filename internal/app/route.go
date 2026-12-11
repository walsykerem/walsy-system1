package app

import (
	"encoding/json"
	"math"
	"strings"
	"unicode"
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
}

// soStateFromEnvelope projects an envelope into the explicit SO-bound shape.
// Only prompt IDs and SHA-256 digests cross; prompt bodies are never a field.
// Omission is mechanical: the audit of this very state names what was left
// undone (omitted) and which named risks stayed unverified. A caller cannot
// claim an empty omission list by omitting it from the request.
// Over-cap state is distilled to bounded verbatim Evidence with a mechanical
// omission marker; what cannot fit verbatim is rejected by marshalSOState.
func soStateFromEnvelope(e stateEnvelope) (string, error) {
	state := scrubUntrustedField(e.State)
	request := scrubUntrustedField(e.Request)
	criteria := make([]string, len(e.Criteria))
	for i, v := range e.Criteria {
		criteria[i] = scrubUntrustedField(v)
	}
	evidence := make([]string, len(e.Evidence))
	for i, v := range e.Evidence {
		evidence[i] = scrubUntrustedField(v)
	}
	skel := StateSkeleton{
		State: state, Method: scrubUntrustedField(e.Method), NeedLabel: e.NeedLabel, NoScratch: e.NoScratch,
		Safe: e.Safe, Reversible: e.Reversible, OptIn: e.OptIn, Phase: scrubUntrustedField(e.Phase),
		Authority: e.Authority, Calibrated: e.Calibrated, Item: e.Item,
		Criteria: criteria, Evidence: evidence,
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
		bodies[p.Name] = p.Text
	}
	ref, err := buildStateSkeleton("", bodies)
	if err != nil {
		return "", err
	}
	skel.Prompts = ref.Prompts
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

// droppedKeys are normalized key names removed recursively, before assembly.
// Includes MRTR input_required server content (systemPrompt/message) and every
// raw secret/conf field. normKey is defined in cache.go.
var droppedKeys = map[string]bool{
	"systemprompt": true, "usersystemprompt": true, "usersystemprompts": true, "message": true, "messages": true,
	"tooloutput": true, "toolresult": true, "toolcallid": true,
	"token": true, "tokens": true, "apikey": true, "authorization": true,
	"auth": true, "header": true, "headers": true, "env": true,
	"conf": true, "confidence": true, "cost": true, "key": true,
	"secret": true, "password": true, "email": true, "phone": true,
	"ssn": true, "pii": true,
}

// dropKey reports whether a key name is server-sourced or secret-shaped. The
// key is folded first so Cyrillic/Greek/fullwidth lookalikes cannot smuggle a
// credential field past the dropped-key set.
func dropKey(k string) bool { return droppedKeys[normKey(foldKey(k))] }

// homoglyphs maps the Cyrillic, Greek and Latin-script lookalikes used to spell
// credential key names to their ASCII letter. Only key tokens are folded, so
// ordinary non-ASCII prose is never rewritten.
var homoglyphs = map[rune]rune{
	'\u0430': 'a', '\u0432': 'b', '\u0435': 'e', '\u0451': 'e', '\u043a': 'k', '\u043c': 'm', '\u043d': 'h',
	'\u043e': 'o', '\u0440': 'p', '\u0441': 'c', '\u0442': 't', '\u0443': 'y', '\u0445': 'x', '\u0455': 's',
	'\u0456': 'i', '\u0458': 'j', '\u0501': 'd', '\u0261': 'g', '\u04cf': 'l', '\u043f': 'n', '\u0433': 'r',
	'\u0475': 'v', '\u0461': 'w',
	'\u0410': 'a', '\u0412': 'b', '\u0415': 'e', '\u0401': 'e', '\u041a': 'k', '\u041c': 'm', '\u041d': 'h',
	'\u041e': 'o', '\u0420': 'p', '\u0421': 'c', '\u0422': 't', '\u0423': 'y', '\u0425': 'x', '\u0405': 's',
	'\u0406': 'i', '\u0408': 'j', '\u04c0': 'l',
	'\u03b1': 'a', '\u03b2': 'b', '\u03b5': 'e', '\u03b7': 'n', '\u03b9': 'i', '\u03ba': 'k', '\u03bd': 'v',
	'\u03bf': 'o', '\u03c1': 'p', '\u03c3': 'o', '\u03c4': 't', '\u03c5': 'u', '\u03c7': 'x', '\u03b3': 'y',
	'\u03c9': 'w', '\u03c2': 's', '\u03b8': 'o',
	'\u0391': 'a', '\u0392': 'b', '\u0395': 'e', '\u0397': 'n', '\u0399': 'i', '\u039a': 'k', '\u039d': 'v',
	'\u039f': 'o', '\u03a1': 'p', '\u03a3': 'o', '\u03a4': 't', '\u03a5': 'u', '\u03a7': 'x', '\u0393': 'y',
	'\u03a9': 'w',
	'\u0131': 'i', '\u217c': 'l', '\u01c0': 'l', '\u01c3': 'i',
}

// forbiddenRune marks runes that must not survive the scrub boundary: C0/C1
// controls (whitespace excepted), DEL, zero-width and bidi-override marks.
// shortcut: only the known confusable ranges are covered, not all Unicode Cf;
// extend the switch if a new evasion family appears.
func forbiddenRune(r rune) bool {
	if unicode.IsControl(r) && !unicode.IsSpace(r) {
		return true
	}
	switch r {
	case '\u200b', '\u200c', '\u200d', '\ufeff', '\u200e', '\u200f':
		return true
	}
	return (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}

// stripInvisibles removes the forbidden runes from state text. Whitespace is
// kept so strings.Fields still splits tokens, and real letters are untouched.
func stripInvisibles(s string) string {
	if !strings.ContainsFunc(s, forbiddenRune) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if !forbiddenRune(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// foldKey strips invisibles and folds fullwidth ASCII plus the homoglyph map so
// credential key names compare as ASCII.
func foldKey(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if forbiddenRune(r) {
			continue
		}
		if r >= 0xFF01 && r <= 0xFF5E {
			r -= 0xFEE0
		} else if r == 0x3000 {
			r = ' '
		}
		if a, ok := homoglyphs[r]; ok {
			r = a
		}
		b.WriteRune(r)
	}
	return b.String()
}

// cleanUser removes server-sourced and secret keys at every depth. It runs
// before any field is combined into the state envelope.
func cleanUser(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if dropKey(k) {
				continue
			}
			out[k] = cleanUser(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = cleanUser(e)
		}
		return out
	case string:
		return stripInvisibles(x)
	default:
		return v
	}
}

// credentialWithheld is the only replacement written to outbound text; the
// raw shape never survives, and no secret is echoed.
const credentialWithheld = "[withheld: credential]"

// scrubText handles non-JSON user text: strip key=value secrets and Bearer
// tokens, then replace credential-shaped spans with the write gate's own
// matchers (diffSecretPatterns), never guess at structure.
func scrubText(s string) string {
	s = stripInvisibles(s)
	fields := strings.Fields(s)
	out := make([]string, 0, len(fields))
	skipNext := false
	for _, f := range fields {
		if skipNext {
			skipNext = false
			// A header value starting with a scheme word (Authorization: Bearer x)
			// hides the secret one token further along, so keep skipping.
			if strings.ToLower(strings.Trim(f, ":,;\"'")) == "bearer" {
				skipNext = true
			}
			continue
		}
		lower := strings.ToLower(strings.Trim(f, ":,;\"'"))
		if lower == "bearer" {
			// Bare "Bearer" hides its value in the next token.
			skipNext = true
			continue
		}
		if strings.HasPrefix(lower, "bearer=") {
			// The value rides in this same token, so nothing follows to skip.
			continue
		}
		if i := strings.IndexByte(f, '='); i >= 0 && dropKey(f[:i]) {
			continue
		}
		if strings.HasSuffix(f, ":") && dropKey(strings.TrimSuffix(f, ":")) {
			skipNext = true
			continue
		}
		out = append(out, f)
	}
	joined := strings.Join(out, " ")
	// Redact every credential assignment independently. A placeholder or short
	// first assignment must not hide a later real one; scrubUntrustedField
	// relies on this for its second pass to be idempotent.
	joined = diffSecretAssign.ReplaceAllString(joined, credentialWithheld)
	for _, re := range diffSecretPatterns {
		joined = re.ReplaceAllString(joined, credentialWithheld)
	}
	return joined
}

// scrubUntrustedField also removes quoted/JSON-shaped credential assignments
// that scrubText's token pass cannot see, before trust-boundary text goes out.
func scrubUntrustedField(s string) string {
	s = diffSecretAssign.ReplaceAllString(scrubText(s), credentialWithheld)
	for _, re := range diffSecretPatterns {
		s = re.ReplaceAllString(s, credentialWithheld)
	}
	return s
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
	if err := dec.Decode(&obj); err != nil || obj == nil {
		text := scrubText(userRequest)
		b, _ := json.Marshal(stateEnvelope{State: text, Item: inferItem("", "", "", text)})
		return string(b)
	}

	clean, _ := cleanUser(obj).(map[string]any)
	e := stateEnvelope{
		NeedLabel:  boolField(obj, "need_label", "needLabel"),
		NoScratch:  boolField(obj, "no_scratch", "noScratch"),
		Safe:       boolField(obj, "safe"),
		Reversible: boolField(obj, "reversible"),
		OptIn:      capabilityEnabled(obj),
		Phase:      strings.ToLower(strings.ReplaceAll(stringField(obj, "phase"), "_", "-")),
		Method:     stringField(obj, "method"),
		Authority:  boolField(obj, "authority", "decision_authority"),
		Calibrated: boolField(obj, "calibrated"),
		Request:    stringField(obj, "request"),
		Criteria:   stringListField(obj, "criteria"),
		Evidence:   stringListField(obj, "evidence"),
	}
	e.UntrustedText = scrubUntrustedField(stringField(obj, "untrusted_text"))
	e.ToolOutput = scrubUntrustedField(stringField(obj, "tool_output"))
	for _, k := range []string{
		"state", "request", "item", "need_label", "needLabel", "no_scratch", "noScratch",
		"safe", "reversible", "opt_in", "enable", "capability", "capabilities",
		"experimental", "phase", "authority", "decision_authority", "calibrated", "method",
		"untrusted_text", "tool_output",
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
	b, _ := json.Marshal(e)
	return string(b)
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
	r := routeInner(state, p)
	if r.Steer == "" && r.Decision != decPin {
		r.Steer = SteerText(r.Reason, r.Label)
	}
	return r
}

func routeInner(state string, p *pin) routeResult {
	var e stateEnvelope
	if json.Unmarshal([]byte(state), &e) != nil {
		return passResult("no-state", false)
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
		// FA5: an ambiguous shadow verdict still reaches SO for calibration.
		// The admission outcome is unchanged: this stays a layer-0 pass.
		if p := preflightFromState(state); p.Ambiguous {
			_ = askSO(state)
		}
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
	admits := func(choice string) bool { return choice == "yes" }
	if isItem {
		admits = item.admits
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
		d = askSOQ(state, q)
	} else {
		d = askSO(state)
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
		if soMode() == soModeEnforcing && guardReason(d.Reason) {
			r := routeResult{Decision: decDeny, Reason: d.Reason, Covered: true, Abstained: true}
			r.Steer = withSteer("blocked", SteerText(d.Reason, ""))
			return withRaw(r)
		}
		return withRaw(passResult(d.Reason, true))
	case d.AnswerType == "noul":
		// FA11: an explicit no-answer is a terminal abstain, never a degraded pass.
		recordDecisionReason("so-noul")
		return withRaw(passResult("so-noul", true))
	case d.TimedOut:
		// README and docs/AGENT_CONTRACT.md promise a timeout stays fail-open;
		// enforcing blocks an outage, not a slow answer.
		return withRaw(passResult("timeout", true))
	case d.Choice == "":
		if soMode() == soModeEnforcing {
			return withRaw(enforcingUnavailable())
		}
		recordDecisionReason("so-degraded")
		return withRaw(passResult("so-degraded", true)) // HTTP!=200, parse error or a label outside the item's set
	case invalidSOProbabilities(d.Probabilities):
		// W35: a broken distribution is an abstain, not an admit on confidence alone.
		return withRaw(passResult("invalid_probabilities", true))
	case !admits(d.Choice):
		// Outside the item's proceed list nothing is admitted. A registry item's
		// own action is the steer; the generic question's label rides through
		// unchanged (gate.go treats a non-yes label as "pass through", so a
		// relay-side deny here would invert the gate).
		if isItem {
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
		if isItem {
			// The item's own next step beats the generic "name the evidence"
			// text: a below-cut label still knows which action it wanted.
			r.Steer = item.Action[d.Choice]
		}
		return withRaw(r)
	default:
		bucket := confBucket(d.Conf)
		if p != nil {
			p.markSuccess(p.current().Name)
		}
		r := routeResult{Decision: decPin, Reason: "so-admit", Covered: true, ConfBucket: bucket}
		if isItem {
			r.Label, r.Steer = d.Choice, item.Action[d.Choice]
		}
		return withRaw(r)
	}
}
