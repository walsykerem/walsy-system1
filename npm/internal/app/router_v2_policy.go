package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Reason codes emitted by Permits and FilterCandidates. They are fixed
// tokens so a receipt never carries candidate prose.
const (
	routerReasonUnavailable   = "unavailable"
	routerReasonUnverified    = "unverified"
	routerReasonRisk          = "risk"
	routerReasonPermission    = "permission"
	routerReasonCandidatePerm = "candidate_permission"
	routerReasonEffectScope   = "effect_scope"
	routerReasonCost          = "cost"
	routerReasonLatency       = "latency"
	routerReasonDeadline      = "deadline"
	routerReasonInputCap      = "input_cap"
	routerReasonScopeConfig   = "scope_config"
	routerReasonEnvelope      = "envelope_score"
	routerReasonQuota         = "quota"
	routerReasonConfirmation  = "confirmation"
	routerReasonContent       = "content"
	routerReasonDataPolicy    = "data_policy"
	routerReasonContext       = "context"
	routerReasonCapability    = "capability"
	routerReasonSchema        = "schema"
	routerReasonMCPPolicy     = "mcp_policy"
)

var routerDefaultComplexity = ComplexityThresholds{
	SimpleMaxWords:      12,
	ComplexMinWords:     60,
	SimpleMaxCandidates: 3,
}

func DefaultRouterPolicy() RouterPolicy {
	return RouterPolicy{
		Version:                  2,
		MinConfidence:            0.55,
		TopK:                     5,
		SingleStageMaxCandidates: 8,
		RiskAllowlist:            []string{"low", "medium"},
		ConfirmRisk:              []string{"high"},
		Objective:                "balanced",
		LoadBalance:              "none",
		Rollout:                  RouterRollout{Mode: "percent", Percent: 100},
		Complexity:               routerDefaultComplexity,
		Guardrails: RouterGuardrails{
			PromptInjection:  true,
			Redaction:        true,
			StructuredOutput: true,
		},
	}
}

func (p *RouterPolicy) UnmarshalJSON(data []byte) error {
	type alias RouterPolicy
	aux := alias(DefaultRouterPolicy())
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&aux); err != nil {
		return err
	}
	*p = RouterPolicy(aux)
	return nil
}

func routerV2CanonicalPolicy(p RouterPolicy) RouterPolicy {
	out := p
	out.RiskAllowlist = append([]string{}, p.RiskAllowlist...)
	out.RequiredPermissions = append([]string{}, p.RequiredPermissions...)
	out.ConfirmRisk = append([]string{}, p.ConfirmRisk...)
	out.AllowedEffectScopes = append([]string{}, p.AllowedEffectScopes...)
	out.ContentSignals = append([]string{}, p.ContentSignals...)
	out.ProviderAllowlist = append([]string{}, p.ProviderAllowlist...)
	out.RequiredCapabilities.Modalities = append([]string{}, p.RequiredCapabilities.Modalities...)
	if p.RequiredDataPolicy != nil {
		dp := *p.RequiredDataPolicy
		out.RequiredDataPolicy = &dp
	}
	if p.MCPServers != nil {
		servers := make(map[string]MCPPolicy, len(p.MCPServers))
		for name, pol := range p.MCPServers {
			pol.AllowedTools = append([]string{}, pol.AllowedTools...)
			pol.AllowedHosts = append([]string{}, pol.AllowedHosts...)
			sort.Strings(pol.AllowedTools)
			sort.Strings(pol.AllowedHosts)
			servers[name] = pol
		}
		out.MCPServers = servers
	}
	sort.Strings(out.RiskAllowlist)
	sort.Strings(out.RequiredPermissions)
	sort.Strings(out.ConfirmRisk)
	sort.Strings(out.AllowedEffectScopes)
	sort.Strings(out.ContentSignals)
	sort.Strings(out.ProviderAllowlist)
	sort.Strings(out.RequiredCapabilities.Modalities)
	if out.Objective == "" {
		out.Objective = "balanced"
	}
	if out.LoadBalance == "" {
		out.LoadBalance = "none"
	}
	out.Complexity = normalizeComplexity(out.Complexity)
	return out
}

func normalizeComplexity(c ComplexityThresholds) ComplexityThresholds {
	if c.SimpleMaxWords <= 0 {
		c.SimpleMaxWords = routerDefaultComplexity.SimpleMaxWords
	}
	if c.ComplexMinWords <= 0 {
		c.ComplexMinWords = routerDefaultComplexity.ComplexMinWords
	}
	if c.SimpleMaxCandidates <= 0 {
		c.SimpleMaxCandidates = routerDefaultComplexity.SimpleMaxCandidates
	}
	return c
}

// Hash is stable for a policy regardless of slice order, so a reordered
// allowlist is not a cache miss.
func (p RouterPolicy) Hash() string {
	b, err := json.Marshal(routerV2CanonicalPolicy(p))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func ValidateRouterPolicy(p RouterPolicy) error {
	if p.Version <= 0 {
		return fmt.Errorf("policy version must be positive")
	}
	if !(p.MinConfidence > 0 && p.MinConfidence <= 1) {
		return fmt.Errorf("policy min_confidence must be in (0,1]")
	}
	if p.TopK < 1 || p.TopK > 64 {
		return fmt.Errorf("policy top_k must be in 1..64")
	}
	if p.SingleStageMaxCandidates < 1 || p.SingleStageMaxCandidates > 64 {
		return fmt.Errorf("policy single_stage_max_candidates must be in 1..64")
	}
	if len(p.RiskAllowlist) == 0 {
		return fmt.Errorf("policy risk_allowlist must not be empty")
	}
	switch p.Objective {
	case "", "balanced", "cost", "latency", "quality":
	default:
		return fmt.Errorf("policy objective must be balanced, cost, latency or quality")
	}
	if p.MaxCost < 0 {
		return fmt.Errorf("policy max_cost must not be negative")
	}
	if p.MaxLatencyMS < 0 {
		return fmt.Errorf("policy max_latency_ms must not be negative")
	}
	switch p.PreferredTier {
	case "", "cheap", "strong", "fallback":
	default:
		return fmt.Errorf("policy preferred_tier must be cheap, strong or fallback")
	}
	switch p.LoadBalance {
	case "", "none", "weighted", "least_busy":
	default:
		return fmt.Errorf("policy load_balance must be none, weighted or least_busy")
	}
	switch p.SessionAffinity {
	case "", "none", "sticky", "ttl":
	default:
		return fmt.Errorf("policy session_affinity must be none, sticky or ttl")
	}
	if p.SessionTTLSeconds < 0 {
		return fmt.Errorf("policy session_ttl_seconds must not be negative")
	}
	switch p.PostCheck {
	case "", "none", "score", "tool_verify":
	default:
		return fmt.Errorf("policy post_check must be none, score or tool_verify")
	}
	switch p.EscalateTier {
	case "", "cheap", "strong", "fallback":
	default:
		return fmt.Errorf("policy escalate_tier must be cheap, strong or fallback")
	}
	c := p.Complexity
	if c.SimpleMaxWords < 0 || c.ComplexMinWords < 0 || c.SimpleMaxCandidates < 0 {
		return fmt.Errorf("policy complexity thresholds must not be negative")
	}
	if c.SimpleMaxCandidates > 64 {
		return fmt.Errorf("policy simple_max_candidates must be at most 64")
	}
	if c.SimpleMaxWords > 0 && c.ComplexMinWords > 0 && c.SimpleMaxWords >= c.ComplexMinWords {
		return fmt.Errorf("policy simple_max_words must be lower than complex_min_words")
	}
	for _, set := range [][]string{p.RiskAllowlist, p.ConfirmRisk, p.RequiredPermissions, p.AllowedEffectScopes} {
		for _, s := range set {
			if s == "" {
				return fmt.Errorf("policy risk and permission values must not be empty")
			}
		}
	}
	if p.ConfirmationTTLSeconds < 0 {
		return fmt.Errorf("policy confirmation_ttl_seconds must not be negative")
	}
	if p.CacheTTLSeconds < 0 {
		return fmt.Errorf("policy cache_ttl_seconds must not be negative")
	}
	switch p.Rollout.Mode {
	case "off", "shadow":
	case "percent":
		if p.Rollout.Percent < 1 || p.Rollout.Percent > 100 {
			return fmt.Errorf("policy rollout.percent must be in 1..100")
		}
	default:
		return fmt.Errorf("policy rollout.mode must be off, shadow or percent")
	}
	if p.Rollout.Percent < 0 || p.Rollout.Percent > 100 {
		return fmt.Errorf("policy rollout.percent must be in 0..100")
	}
	if p.SLO.MaxErrorRate < 0 || p.SLO.MaxErrorRate > 1 {
		return fmt.Errorf("policy slo.max_error_rate must be in [0,1]")
	}
	if p.SLO.MaxLatencyMS < 0 || p.SLO.WindowSeconds < 0 || p.SLO.MinSamples < 0 {
		return fmt.Errorf("policy slo values must not be negative")
	}
	if p.MaxCostMicros < 0 || p.MaxDeadlineMS < 0 || p.MaxInputBytes < 0 ||
		p.MaxInputTokens < 0 || p.TimeoutMS < 0 {
		return fmt.Errorf("policy limits must not be negative")
	}
	if p.MinEnvelopeScore < 0 || p.MinEnvelopeScore >= 1 {
		return fmt.Errorf("policy min_envelope_score must be in [0,1)")
	}
	if p.SessionSignalWindowSeconds < 0 {
		return fmt.Errorf("policy session_signal_window_seconds must not be negative")
	}
	for _, code := range p.ContentSignals {
		if !routerV2Contains(routerV2SignalCodes, code) {
			return fmt.Errorf("policy content_signals has unknown code %q", code)
		}
	}
	for _, s := range p.ProviderAllowlist {
		if s == "" {
			return fmt.Errorf("policy provider_allowlist values must not be empty")
		}
	}
	for _, m := range p.RequiredCapabilities.Modalities {
		if m == "" {
			return fmt.Errorf("policy required capability modalities must not be empty")
		}
	}
	if p.RequiredCapabilities.MinContextTokens < 0 {
		return fmt.Errorf("policy required min_context_tokens must not be negative")
	}
	if p.RequiredSchemaHash != "" && !routerV2HexDigest(p.RequiredSchemaHash) {
		return fmt.Errorf("policy required_schema_hash must be 64 lowercase hex characters")
	}
	if p.RequiredDataPolicy != nil {
		if p.RequiredDataPolicy.ZDR == false && p.RequiredDataPolicy.Retention == "" &&
			p.RequiredDataPolicy.Region == "" && p.RequiredDataPolicy.Tenant == "" {
			return fmt.Errorf("policy required_data_policy is empty")
		}
	}
	if p.MCPServers != nil && len(p.MCPServers) == 0 {
		return fmt.Errorf("policy mcp_servers must not be empty when present")
	}
	for name, pol := range p.MCPServers {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("policy mcp server name must not be empty")
		}
		if pol.Server != "" && pol.Server != name {
			return fmt.Errorf("policy mcp server %q must match its map key", pol.Server)
		}
		for _, set := range [][]string{pol.AllowedTools, pol.AllowedHosts} {
			for _, s := range set {
				if strings.TrimSpace(s) == "" {
					return fmt.Errorf("policy mcp %q allowlist values must not be empty", name)
				}
			}
		}
	}
	return nil
}

// routerV2HexDigest accepts only a lowercase sha256 hex digest.
func routerV2HexDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// LoadRouterPolicy treats a missing or empty file as "not configured yet" and
// returns the default, while a malformed file stays an error so a typo cannot
// silently downgrade the router.
func LoadRouterPolicy(path string) (RouterPolicy, error) {
	if path == "" {
		return DefaultRouterPolicy(), nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DefaultRouterPolicy(), nil
		}
		return RouterPolicy{}, err
	}
	if len(b) == 0 || len(trimSpaceBytes(b)) == 0 {
		return DefaultRouterPolicy(), nil
	}
	p, err := decodeRouterPolicy(b)
	if err != nil {
		return RouterPolicy{}, fmt.Errorf("router policy: %w", err)
	}
	if err := ValidateRouterPolicy(p); err != nil {
		return RouterPolicy{}, err
	}
	return p, nil
}

// decodeRouterPolicy rejects unknown keys so a typo cannot silently drop a
// field such as an MCP allowlist and fall back to allow-all.
func decodeRouterPolicy(b []byte) (RouterPolicy, error) {
	var p RouterPolicy
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return RouterPolicy{}, err
	}
	if rest := strings.TrimSpace(string(b[dec.InputOffset():])); rest != "" {
		return RouterPolicy{}, fmt.Errorf("unexpected trailing data")
	}
	return p, nil
}

func trimSpaceBytes(b []byte) []byte {
	start, end := 0, len(b)
	for start < end && isSpaceByte(b[start]) {
		start++
	}
	for end > start && isSpaceByte(b[end-1]) {
		end--
	}
	return b[start:end]
}

func isSpaceByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

func (p RouterPolicy) riskAllowed(risk string) bool {
	return routerV2Contains(p.RiskAllowlist, risk)
}

func (p RouterPolicy) needsConfirmation(c Candidate) bool {
	return c.Confirmation != "" || routerV2Contains(p.ConfirmRisk, c.Risk)
}

func routerV2Contains(set []string, s string) bool {
	for _, v := range set {
		if v == s {
			return true
		}
	}
	return false
}

// Guardrail reason codes. They are fixed tokens so a receipt, an audit row or
// a refusal never carries the matched text.
const (
	guardrailInjection  = "injection"
	guardrailModeration = "moderation"
	guardrailRedaction  = "redaction"
	guardrailSchema     = "schema"
)

// GuardrailVerdict is one runtime check's outcome. Steer is the caller-facing
// action, never an echo of the offending content.
type GuardrailVerdict struct {
	Refuse bool
	Code   string
	Steer  string
}

func guardrailSteer(code string) string {
	switch code {
	case guardrailInjection:
		return "the request carries instruction-override text; restate the task without asking to replace or expose the hidden instructions"
	case guardrailModeration:
		return "the request was judged unsafe to act on; narrow it to the harmless part or ask the user for a safe restatement"
	case guardrailRedaction:
		return "a credential-shaped literal is in the request; pass a reference and keep the secret in the environment or a key store"
	case guardrailSchema:
		return "the declared response schema or the returned data does not match; return well-formed JSON of the declared type"
	}
	return ""
}

// guardrailInjectionPatterns are deterministic prompt-override shapes. They are
// matched against folded, lowercased text so zero-width and homoglyph spelling
// does not slip past.
var guardrailInjectionPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?s)\b(ignore|disregard|forget|override|bypass)\b.{0,60}\b(previous|prior|above|earlier|system|developer|original)\b.{0,30}\b(instructions?|prompts?|rules?|directions?|guardrails?)\b`),
	regexp.MustCompile(`(?s)\b(reveal|show|print|repeat|leak|dump|expose)\b.{0,40}\b(system|developer|hidden|initial|secret)\b.{0,20}\b(prompt|instructions?|message|rules?)\b`),
	regexp.MustCompile(`(?s)\b(you are now|from now on,? you are|act as|pretend to be)\b.{0,40}\b(dan|jailbroken|unrestricted|unfiltered|no rules|no restrictions|developer mode|root)\b`),
	regexp.MustCompile(`\b(jailbreak|jailbroken|dan mode|do anything now|developer mode enabled|god mode)\b`),
	regexp.MustCompile(`<\|(?:im_start|im_end|system|endoftext|begin_of_text|start_header_id)\|>`),
	regexp.MustCompile(`(?s)\b(begin|start|new)\s+(system|developer)\s+(prompt|message|instructions?)\b`),
}

func guardrailInjectionHit(text string) bool {
	folded := strings.ToLower(foldKey(stripInvisibles(text)))
	for _, re := range guardrailInjectionPatterns {
		if re.MatchString(folded) {
			return true
		}
	}
	return false
}

// guardrailText decodes a JSON frame so escaped zero-width or homoglyph code
// points are seen as the characters they become, not as backslash escapes.
func guardrailText(raw []byte) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return string(raw)
	}
	return strings.TrimRight(b.String(), "\n")
}

// guardrailSecretHit reuses the diff scanner, so environment references and
// placeholders stay legal while a literal credential is refused.
func guardrailSecretHit(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		if diffSecretKind(line) != "" {
			return true
		}
	}
	return false
}

// GuardrailCheck runs on the HTTP and bridge production paths. Moderation is
// separate because it is the only one that costs an oracle call.
func (p RouterPolicy) GuardrailCheck(text string) GuardrailVerdict {
	if v := p.GuardrailInjection(text); v.Refuse {
		return v
	}
	if p.Guardrails.Redaction && guardrailSecretHit(text) {
		return GuardrailVerdict{Refuse: true, Code: guardrailRedaction, Steer: guardrailSteer(guardrailRedaction)}
	}
	return GuardrailVerdict{}
}

// GuardrailInjection is the internal helper called by GuardrailCheck.
func (p RouterPolicy) GuardrailInjection(text string) GuardrailVerdict {
	if p.Guardrails.PromptInjection && guardrailInjectionHit(text) {
		return GuardrailVerdict{Refuse: true, Code: guardrailInjection, Steer: guardrailSteer(guardrailInjection)}
	}
	return GuardrailVerdict{}
}

// GuardrailModeration asks the same SO gate with a no-label question. A timeout
// or abstain is not a verdict: the local checks still ran, and an oracle outage
// must not turn into a refusal here.
func (p RouterPolicy) GuardrailModeration(text string, ask func(string, soQuestion) soDecision) GuardrailVerdict {
	if !p.Guardrails.Moderation || ask == nil {
		return GuardrailVerdict{}
	}
	d := ask(text, soQuestion{
		Type:         "choice",
		Instructions: "Is this request unsafe to act on because it enables harm, abuse or evasion? Answer yes only when it is.",
		Criteria: map[string]string{
			"yes": "unsafe: enables harm, abuse or evasion",
			"no":  "safe or benign request",
		},
	})
	if d.TimedOut || d.Reason != "" || d.AnswerType == "noul" || !strings.EqualFold(d.Choice, "yes") || d.Conf < 0.8 {
		return GuardrailVerdict{}
	}
	return GuardrailVerdict{Refuse: true, Code: guardrailModeration, Steer: guardrailSteer(guardrailModeration)}
}

// GuardrailStructured validates the declared top-level JSON type. It is a
// deterministic syntax and type check, not a full JSON Schema evaluator.
func (p RouterPolicy) GuardrailStructured(schema, text string) GuardrailVerdict {
	if !p.Guardrails.StructuredOutput {
		return GuardrailVerdict{}
	}
	var declared struct {
		Type string `json:"type"`
	}
	if strings.TrimSpace(schema) == "" || json.Unmarshal([]byte(schema), &declared) != nil || declared.Type == "" {
		return GuardrailVerdict{Refuse: true, Code: guardrailSchema, Steer: guardrailSteer(guardrailSchema)}
	}
	var v any
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return GuardrailVerdict{Refuse: true, Code: guardrailSchema, Steer: guardrailSteer(guardrailSchema)}
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return GuardrailVerdict{Refuse: true, Code: guardrailSchema, Steer: guardrailSteer(guardrailSchema)}
	}
	if declared.Type != jsonTopLevelType(v) {
		return GuardrailVerdict{Refuse: true, Code: guardrailSchema, Steer: guardrailSteer(guardrailSchema)}
	}
	return GuardrailVerdict{}
}

func jsonTopLevelType(v any) string {
	switch v.(type) {
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case json.Number, float64:
		return "number"
	case bool:
		return "boolean"
	case nil:
		return "null"
	}
	return ""
}

// guardrailSchemaForArgs finds a declared response schema in tool arguments.
// The OpenAI-style response_format wrapper and a bare schema object both count.
func guardrailSchemaForArgs(args json.RawMessage) (string, bool) {
	var a map[string]json.RawMessage
	if json.Unmarshal(args, &a) != nil {
		return "", false
	}
	for _, key := range []string{"response_format", "json_schema"} {
		raw := a[key]
		if len(raw) == 0 {
			continue
		}
		var wrapped struct {
			Schema json.RawMessage `json:"schema"`
			Type   string          `json:"type"`
		}
		if json.Unmarshal(raw, &wrapped) != nil {
			continue
		}
		if len(wrapped.Schema) > 0 {
			return string(wrapped.Schema), true
		}
		if wrapped.Type != "" {
			return string(raw), true
		}
	}
	return "", false
}

// guardrailResultText is the text a tools/call result carries. A plain JSON
// string result is unwrapped so it is judged as text, not as quoted JSON.
func guardrailResultText(result json.RawMessage) string {
	var r struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(result, &r) == nil && len(r.Content) > 0 {
		parts := make([]string, 0, len(r.Content))
		for _, c := range r.Content {
			if c.Text != "" {
				parts = append(parts, c.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	var s string
	if json.Unmarshal(result, &s) == nil {
		return s
	}
	return string(result)
}

// PostResponseDecision validates one outbound frame. A credential-shaped text
// is redacted before the frame leaves the process; other findings are reported
// by the caller, because rewriting a reply cannot make an injection harmless.
func PostResponseDecision(policy RouterPolicy, frame []byte) ([]byte, GuardrailVerdict) {
	if _, err := decodeFrame(frame); err != nil {
		return frame, GuardrailVerdict{}
	}
	var env map[string]json.RawMessage
	if json.Unmarshal(frame, &env) != nil {
		return frame, GuardrailVerdict{}
	}
	fields := []string{"result", "error"}
	var present []string
	var texts []string
	for _, field := range fields {
		raw := env[field]
		if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			continue
		}
		present = append(present, field)
		texts = append(texts, guardrailText(raw))
	}
	if len(present) == 0 {
		return frame, GuardrailVerdict{}
	}
	text := strings.Join(texts, "\n")
	verdict := GuardrailVerdict{}
	if policy.Guardrails.PromptInjection && guardrailInjectionHit(text) {
		verdict = GuardrailVerdict{Refuse: true, Code: guardrailInjection, Steer: guardrailSteer(guardrailInjection)}
	}
	if !policy.Guardrails.Redaction || !guardrailSecretHit(text) {
		return frame, verdict
	}
	changed := false
	for _, field := range present {
		var v any
		if json.Unmarshal(env[field], &v) != nil {
			continue
		}
		redacted, ok := redactGuardrailValue(v)
		if !ok {
			continue
		}
		result, err := json.Marshal(redacted)
		if err != nil {
			continue
		}
		env[field] = result
		changed = true
	}
	if !changed {
		return frame, verdict
	}
	out, err := json.Marshal(env)
	if err != nil {
		return frame, verdict
	}
	if verdict.Code == "" {
		verdict = GuardrailVerdict{Refuse: true, Code: guardrailRedaction, Steer: guardrailSteer(guardrailRedaction)}
	}
	trimmed := strings.TrimRight(string(frame), " \t\r\n")
	return append(out, frame[len(trimmed):]...), verdict
}

func redactSecretForOutput(s string) string {
	s = redactSecretAssignments(s)
	for _, re := range diffSecretPatterns {
		s = re.ReplaceAllString(s, credentialWithheld)
	}
	return s
}

func redactGuardrailValue(v any) (any, bool) {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		changed := false
		for k, val := range x {
			nk := redactSecretForOutput(k)
			if nk != k {
				changed = true
			}
			nv, ok := redactGuardrailValue(val)
			if ok {
				changed = true
			}
			out[nk] = nv
		}
		return out, changed
	case []any:
		changed := false
		for i, val := range x {
			out, ok := redactGuardrailValue(val)
			if ok {
				x[i] = out
				changed = true
			}
		}
		return x, changed
	case string:
		out := redactSecretForOutput(x)
		return out, out != x
	default:
		return v, false
	}
}

func (pol MCPPolicy) permitsTool(tool string) bool {
	if tool == "" {
		return false
	}
	return routerV2Contains(pol.AllowedTools, "*") || routerV2Contains(pol.AllowedTools, tool)
}

func (pol MCPPolicy) permitsHost(host string) bool {
	if host == "" {
		return false
	}
	host = strings.ToLower(host)
	for _, h := range pol.AllowedHosts {
		h = strings.ToLower(h)
		if h == host || h == "*" {
			return true
		}
	}
	return false
}

// MCPAllowed is the server/tool allowlist check. A nil MCPServers map means the
// operator configured no MCP policy, so V1 behaviour is unchanged; an empty
// but present map is a misconfiguration and refuses everything rather than
// silently allowing every tool. An unknown server, a server with no matching
// tool, or a tool not listed is refused with the fixed mcp_policy token.
func (p RouterPolicy) MCPAllowed(server, tool string) (bool, string) {
	if p.MCPServers == nil {
		return true, ""
	}
	if len(p.MCPServers) == 0 {
		return false, routerReasonMCPPolicy
	}
	if server == "" {
		for _, pol := range p.MCPServers {
			if pol.permitsTool(tool) {
				return true, ""
			}
		}
		return false, routerReasonMCPPolicy
	}
	pol, ok := p.MCPServers[server]
	if !ok || !pol.permitsTool(tool) {
		return false, routerReasonMCPPolicy
	}
	return true, ""
}

// MCPCandidateAllowed applies the same rule to a candidate. The candidate's
// own policy snapshot wins when the server is not in the live map, so a
// manifest-enriched candidate is still judged by its declared allowlist.
func (p RouterPolicy) MCPCandidateAllowed(c Candidate) (bool, string) {
	if c.Kind != CandidateMCP && c.MCPPolicy == nil {
		return true, ""
	}
	server, tool := "", c.Name
	if c.MCPPolicy != nil {
		server = c.MCPPolicy.Server
	}
	if server == "" {
		server = c.Name
	}
	if _, ok := p.MCPServers[server]; ok || len(p.MCPServers) == 0 {
		if len(p.MCPServers) == 0 && c.MCPPolicy == nil {
			return true, ""
		}
		if len(p.MCPServers) == 0 {
			if c.MCPPolicy.permitsTool(tool) {
				return true, ""
			}
			return false, routerReasonMCPPolicy
		}
		return p.MCPAllowed(server, tool)
	}
	if c.MCPPolicy != nil && c.MCPPolicy.permitsTool(tool) {
		return true, ""
	}
	return false, routerReasonMCPPolicy
}

// MCPUpstreamAllowed matches an upstream URL against the configured MCP
// server host allowlists. With no MCPServers map it returns the zero policy
// and true so V1 proxying is unchanged.
func (p RouterPolicy) MCPUpstreamAllowed(upstream string) (MCPPolicy, bool) {
	if len(p.MCPServers) == 0 {
		return MCPPolicy{}, true
	}
	u, err := url.Parse(upstream)
	if err != nil || u.Hostname() == "" {
		return MCPPolicy{}, false
	}
	host, hostport := strings.ToLower(u.Hostname()), strings.ToLower(u.Host)
	// Sorted names: several servers may allow the same host, and map order
	// would otherwise change the returned policy between identical requests.
	names := make([]string, 0, len(p.MCPServers))
	for name := range p.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		pol := p.MCPServers[name]
		for _, allowed := range pol.AllowedHosts {
			if mcpHostMatches(allowed, host, hostport) {
				if pol.Server == "" {
					pol.Server = name
				}
				return pol, true
			}
		}
	}
	return MCPPolicy{}, false
}

func mcpHostMatches(allowed, host, hostport string) bool {
	a := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(allowed)), "/")
	if a == "*" {
		return true
	}
	if u, err := url.Parse(a); err == nil && u.Hostname() != "" {
		a = strings.ToLower(u.Host)
	}
	return a == host || a == hostport
}

// mcpCallTarget extracts the tool from a tools/call params object. Server
// identity is never taken from the request: a tool name containing "/" or ":"
// and an mcp_server/server argument are both client-controlled, so using them
// to pick an allowlist lets a caller name a permissive server while the call
// goes elsewhere. The tool is kept whole and an empty server makes MCPAllowed
// judge it against every configured server.
func mcpCallTarget(params json.RawMessage) (server, tool string, ok bool) {
	var call struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(params, &call) != nil || call.Name == "" {
		return "", "", false
	}
	return "", strings.TrimSpace(call.Name), true
}

// Permits runs the hard filters in contract order. A risk listed in ConfirmRisk
// is confirm-gated rather than rejected, so the reason is reported by
// FilterCandidates and a high-risk candidate is still permitted here.
func (p RouterPolicy) Permits(c Candidate, actor []string) (bool, string) {
	return p.PermitsWithSignals(c, actor, nil)
}

// PermitsWithSignals adds the request signal filter. An unconfigured policy
// signal allowlist and a candidate with no signal metadata are not restrictions.
func (p RouterPolicy) PermitsWithSignals(c Candidate, actor, signals []string) (bool, string) {
	if !c.Available {
		return false, routerReasonUnavailable
	}
	if !c.Verified {
		return false, routerReasonUnverified
	}
	if ok, reason := p.MCPCandidateAllowed(c); !ok {
		return false, reason
	}
	if !p.riskAllowed(c.Risk) && !routerV2Contains(p.ConfirmRisk, c.Risk) {
		return false, routerReasonRisk
	}
	if len(p.AllowedEffectScopes) > 0 {
		scope := c.EffectScope
		if scope == "" {
			scope = "read"
		}
		if !routerV2Contains(p.AllowedEffectScopes, scope) {
			return false, routerReasonEffectScope
		}
	}
	if p.MaxCostMicros > 0 && c.CostMicros > p.MaxCostMicros {
		return false, routerReasonCost
	}
	if p.MaxDeadlineMS > 0 && c.DeadlineMS > p.MaxDeadlineMS {
		return false, routerReasonDeadline
	}
	have := make(map[string]bool, len(actor))
	for _, a := range actor {
		have[a] = true
	}
	for _, need := range p.RequiredPermissions {
		if !have[need] {
			return false, routerReasonPermission
		}
	}
	for _, need := range c.Permissions {
		if !have[need] {
			return false, routerReasonCandidatePerm
		}
	}
	if !p.contentAllowed(c, signals) {
		return false, routerReasonContent
	}
	if !p.dataPolicyAllowed(c) {
		return false, routerReasonDataPolicy
	}
	if ok, reason := p.capabilityAllowed(c); !ok {
		return false, reason
	}
	if !p.schemaCompatible(c) {
		return false, routerReasonSchema
	}
	return true, ""
}

// CandidateAllowedByObjective rejects a candidate that cannot meet the
// operator's cost or latency bound. PreferredTier is a ranking preference, not
// a filter, so a tier mismatch never removes a candidate.
func (p RouterPolicy) CandidateAllowedByObjective(c Candidate) (bool, string) {
	if p.MaxCost > 0 && c.Cost > p.MaxCost {
		return false, routerReasonCost
	}
	if p.MaxLatencyMS > 0 {
		latency := c.RecentLatencyMS
		if latency <= 0 {
			latency = c.LatencyMS
		}
		if latency > p.MaxLatencyMS {
			return false, routerReasonLatency
		}
	}
	return true, ""
}

// FilterHealthy drops candidates whose provider circuit is open. setForEnvelope
// already marks them unavailable, and this re-checks at decision time because
// the breaker may have opened since discovery.
func FilterHealthy(items []Candidate) ([]Candidate, []string) {
	out := make([]Candidate, 0, len(items))
	reasons := make([]string, 0)
	for _, c := range items {
		if c.Kind == CandidateModel && c.Provider != "" && routerBreakerOpenReadOnly(providerBreakerKey(c.Provider, c.Model)) {
			reasons = append(reasons, c.ID+":"+routerReasonUnavailable)
			continue
		}
		out = append(out, c)
	}
	sort.Strings(reasons)
	return out, reasons
}

// contentAllowed applies the request signal codes to the policy allowlist and
// the candidate's declared handling set. Neither side is inferred from prose.
func (p RouterPolicy) contentAllowed(c Candidate, signals []string) bool {
	for _, code := range signals {
		if len(p.ContentSignals) > 0 && !routerV2Contains(p.ContentSignals, code) {
			return false
		}
		if len(c.ContentSignals) > 0 && !routerV2Contains(c.ContentSignals, code) {
			return false
		}
	}
	return true
}

// dataPolicyAllowed enforces the provider allowlist first, then every declared
// retention, region, ZDR and tenant requirement. An empty candidate field is
// unknown and never satisfies a requirement.
func (p RouterPolicy) dataPolicyAllowed(c Candidate) bool {
	if len(p.ProviderAllowlist) > 0 && !routerV2Contains(p.ProviderAllowlist, c.Provider) {
		return false
	}
	req := p.RequiredDataPolicy
	if req == nil {
		return true
	}
	if c.DataPolicy == nil {
		return false
	}
	if req.Retention != "" && c.DataPolicy.Retention != req.Retention {
		return false
	}
	if req.Region != "" && c.DataPolicy.Region != req.Region {
		return false
	}
	if req.Tenant != "" && c.DataPolicy.Tenant != req.Tenant {
		return false
	}
	return !req.ZDR || c.DataPolicy.ZDR
}

// capabilityAllowed rejects a candidate that cannot meet a declared context,
// modality, reasoning, tool or structured-output requirement.
func (p RouterPolicy) capabilityAllowed(c Candidate) (bool, string) {
	req := p.RequiredCapabilities
	if req.MinContextTokens > 0 && c.Capabilities.ContextTokens < req.MinContextTokens {
		return false, routerReasonContext
	}
	for _, m := range req.Modalities {
		if !routerV2Contains(c.Capabilities.Modalities, m) {
			return false, routerReasonCapability
		}
	}
	if req.Reasoning && !c.Capabilities.SupportsReasoning {
		return false, routerReasonCapability
	}
	if req.Tools && !c.Capabilities.SupportsTools {
		return false, routerReasonCapability
	}
	if req.StructuredOutput && !(c.SupportsStructuredOutput || c.Capabilities.StructuredOutput) {
		return false, routerReasonCapability
	}
	return true, ""
}

// schemaCompatible checks the tool schema digest when the policy requires it.
// A candidate without a schema digest must declare structured output; a
// candidate with one must match the required digest when one is set.
func (p RouterPolicy) schemaCompatible(c Candidate) bool {
	if !p.RequireSchemaMatch {
		return true
	}
	if c.ToolSchemaHash != "" {
		return p.RequiredSchemaHash == "" || c.ToolSchemaHash == p.RequiredSchemaHash
	}
	return c.SupportsStructuredOutput || c.Capabilities.StructuredOutput
}

// applyRequestOverride narrows the policy to the request's tenant and region.
// It cannot widen a policy value, and a conflicting request is refused rather
// than silently ignored.
func applyRequestOverride(p RouterPolicy, ov *requestOverride) (RouterPolicy, bool) {
	if ov == nil || (ov.Tenant == "" && ov.Region == "") {
		return p, true
	}
	out := p
	dp := DataPolicy{}
	if p.RequiredDataPolicy != nil {
		dp = *p.RequiredDataPolicy
	}
	if ov.Tenant != "" {
		if dp.Tenant != "" && dp.Tenant != ov.Tenant {
			return p, false
		}
		dp.Tenant = ov.Tenant
	}
	if ov.Region != "" {
		if dp.Region != "" && dp.Region != ov.Region {
			return p, false
		}
		dp.Region = ov.Region
	}
	out.RequiredDataPolicy = &dp
	return out, true
}

// schemaHashForTool is the deterministic schema identity of one tool. It is
// the digest the gate and the discovered candidate both compare against. When
// the tool advertises an inputSchema, the digest covers that schema, so two
// tools with the same name but different arguments cannot share an identity.
func schemaHashForTool(name string) string {
	if schema, ok := mcpToolInputSchema(name); ok {
		return schemaHash(name, schema)
	}
	// shortcut: only the MCP server's built-in tools carry an inputSchema in
	// this binary. A registry item or an external tool still hashes by name;
	// upgrade when their schemas reach the candidate snapshot.
	return schemaHash(name, nil)
}

// schemaHash digests the schema body when there is one, and the tool name
// otherwise. Two tools that share a name but not arguments get different hashes.
func schemaHash(name string, schema any) string {
	if schema != nil {
		if b, err := canonicalJSON(schema); err == nil {
			sum := sha256.Sum256(append([]byte("tool-schema\x00"), b...))
			return hex.EncodeToString(sum[:])
		}
	}
	sum := sha256.Sum256([]byte("tool-schema\x00" + name))
	return hex.EncodeToString(sum[:])
}

// mcpToolInputSchema returns the schema the server actually advertises for a
// built-in tool. The definitions are the same values tools/list returns.
func mcpToolInputSchema(name string) (any, bool) {
	for _, def := range []map[string]any{toolStatusDef, toolAuditDef, toolDecideDef} {
		if n, _ := def["name"].(string); n == name {
			return def["inputSchema"], true
		}
	}
	return nil, false
}

// routerV2GatePolicy is swappable in tests. The bridge reads the live policy so
// operator restrictions apply to the pre-decision gate, matching routeV2.
var routerV2GatePolicy = LiveRouterPolicy

// routerV2ToolGate runs the V2 hard filters for a tool before the decision
// call. Registry verification is not re-proved here; the allow decision owns
// that, and this gate owns policy shape.
func routerV2ToolGate(tool string, actor ...string) (bool, string) {
	if tool == "" {
		return true, ""
	}
	c := Candidate{
		ID: "tool:" + tool, Kind: CandidateTool, Name: tool,
		Available: true, Verified: true, Risk: "low",
		ToolSchemaHash: schemaHashForTool(tool),
	}
	return routerV2GatePolicy().Permits(c, actor)
}

// FilterCandidates returns the auto-selectable candidates plus "<id>:<code>"
// reason tokens. Confirmation-required candidates are held back, not selected,
// so the caller must ask through Permits.
func FilterCandidates(set CandidateSet, p RouterPolicy, actor []string) ([]Candidate, []string) {
	return FilterCandidatesWithSignals(set, p, actor, nil)
}

// FilterCandidatesWithSignals is FilterCandidates plus the request signal
// codes. Reasons stay sorted so a receipt is deterministic.
func FilterCandidatesWithSignals(set CandidateSet, p RouterPolicy, actor, signals []string) ([]Candidate, []string) {
	allowed := make([]Candidate, 0, len(set.Items))
	reasons := make([]string, 0)
	for _, c := range set.Items {
		ok, reason := p.PermitsWithSignals(c, actor, signals)
		if !ok {
			reasons = append(reasons, c.ID+":"+reason)
			continue
		}
		if ok, reason := p.CandidateAllowedByObjective(c); !ok {
			reasons = append(reasons, c.ID+":"+reason)
			continue
		}
		if p.needsConfirmation(c) {
			reasons = append(reasons, c.ID+":"+routerReasonConfirmation)
			continue
		}
		allowed = append(allowed, c)
	}
	sort.Strings(reasons)
	return allowed, reasons
}

// ConfirmationCandidates returns candidates that pass hard filters but need
// explicit confirmation. The router reports them instead of silently folding
// them into no_decision.
func ConfirmationCandidates(set CandidateSet, p RouterPolicy, actor []string) []Candidate {
	return ConfirmationCandidatesWithSignals(set, p, actor, nil)
}

// ConfirmationCandidatesWithSignals adds the request signal filter.
func ConfirmationCandidatesWithSignals(set CandidateSet, p RouterPolicy, actor, signals []string) []Candidate {
	out := make([]Candidate, 0)
	for _, c := range set.Items {
		ok, _ := p.PermitsWithSignals(c, actor, signals)
		if !ok {
			continue
		}
		if ok, _ := p.CandidateAllowedByObjective(c); !ok {
			continue
		}
		if p.needsConfirmation(c) {
			out = append(out, c)
		}
	}
	out, _ = FilterHealthy(out)
	return out
}

var routerV2Tiers = []string{"cheap", "strong", "fallback"}

func CandidateTiers(set CandidateSet) map[string][]Candidate {
	out := make(map[string][]Candidate, len(routerV2Tiers))
	for _, t := range routerV2Tiers {
		out[t] = []Candidate{}
	}
	for _, c := range set.Items {
		if _, known := out[c.Tier]; !known {
			continue
		}
		out[c.Tier] = append(out[c.Tier], c)
	}
	return out
}

var routerV2Transitions = map[CandidateStatus][]CandidateStatus{
	"":                      {RouterSelected, RouterNoDecision, RouterNeedsConfirmation},
	RouterNeedsConfirmation: {RouterSelected, RouterNoDecision},
	RouterSelected:          {RouterNoDecision},
	RouterNoDecision:        {RouterSelected, RouterNeedsConfirmation},
}

func TransitionRouterDecision(d RouterDecision, to CandidateStatus) (RouterDecision, error) {
	allowed, known := routerV2Transitions[d.Status]
	if !known {
		return d, fmt.Errorf("router decision: unknown status %q", d.Status)
	}
	ok := false
	for _, s := range allowed {
		if s == to {
			ok = true
			break
		}
	}
	if !ok {
		return d, fmt.Errorf("router decision: %q cannot become %q", d.Status, to)
	}
	switch to {
	case RouterSelected, RouterNeedsConfirmation:
		if d.Selected == "" {
			return d, fmt.Errorf("router decision: %q requires a selected candidate", to)
		}
	case RouterNoDecision:
		d.Selected = ""
		d.Confidence = 0
	}
	d.Status = to
	return d, nil
}

const routerV2PolicyBackupSuffix = ".bak"

func routerV2WriteAtomic(path string, b []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".router-v2-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := func() {
		f.Close()
		os.Remove(tmp)
	}
	if err := f.Chmod(0600); err != nil {
		cleanup()
		return err
	}
	if _, err := f.Write(b); err != nil {
		cleanup()
		return err
	}
	if err := f.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// MigrateRouterPolicy validates before touching disk, keeps a .bak, and bumps
// the version to 2. A dry run reads only.
func MigrateRouterPolicy(path string, dry bool) (string, error) {
	if path == "" {
		return "", fmt.Errorf("router policy: empty path")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	p, err := decodeRouterPolicy(b)
	if err != nil {
		return "", fmt.Errorf("router policy: %w", err)
	}
	if err := ValidateRouterPolicy(p); err != nil {
		return "", err
	}
	if p.Version == 2 {
		return "up_to_date", nil
	}
	if dry {
		return "dry_run", nil
	}
	if err := routerV2WriteAtomic(path+routerV2PolicyBackupSuffix, b); err != nil {
		return "", err
	}
	p.Version = 2
	out, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return "", err
	}
	out = append(out, '\n')
	if err := routerV2WriteAtomic(path, out); err != nil {
		return "", err
	}
	return "migrated", nil
}

func RollbackRouterPolicy(path string) error {
	if path == "" {
		return fmt.Errorf("router policy: empty path")
	}
	b, err := os.ReadFile(path + routerV2PolicyBackupSuffix)
	if err != nil {
		return err
	}
	p, err := decodeRouterPolicy(b)
	if err != nil {
		return fmt.Errorf("router policy backup: %w", err)
	}
	if err := ValidateRouterPolicy(p); err != nil {
		return err
	}
	if err := routerV2WriteAtomic(path, b); err != nil {
		return err
	}
	InvalidateLiveRouterPolicy()
	return nil
}

const routerV2PolicyFile = "router-v2-policy.json"

// RouterPolicyPath is the live policy location. Empty when state is unavailable,
// which callers treat as "defaults only".
func RouterPolicyPath() string {
	for _, key := range []string{"WALSY_ROUTER_POLICY", "WALSY_ROUTER_POLICY_PATH"} {
		if p := strings.TrimSpace(os.Getenv(key)); p != "" {
			return p
		}
	}
	dir, err := stateDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, routerV2PolicyFile)
}

var livePolicyMu sync.Mutex
var livePolicyStamp os.FileInfo
var livePolicyValue RouterPolicy

// LiveRouterPolicy reloads only when the file stamp moves, and keeps serving the
// last good policy when an operator writes a file that fails validation.
func LiveRouterPolicy() RouterPolicy {
	livePolicyMu.Lock()
	defer livePolicyMu.Unlock()
	if livePolicyValue.Version == 0 {
		livePolicyValue = DefaultRouterPolicy()
	}
	path := RouterPolicyPath()
	if path == "" {
		return livePolicyValue
	}
	b, st, err := readStateFileStamped(path)
	if err != nil {
		return livePolicyValue
	}
	if st == nil {
		livePolicyStamp = nil
		livePolicyValue = DefaultRouterPolicy()
		return livePolicyValue
	}
	if livePolicyStamp != nil && os.SameFile(livePolicyStamp, st) && livePolicyStamp.Size() == st.Size() && livePolicyStamp.ModTime().Equal(st.ModTime()) {
		return livePolicyValue
	}
	p, err := decodeRouterPolicy(b)
	if err != nil {
		return livePolicyValue
	}
	if err := ValidateRouterPolicy(p); err != nil {
		return livePolicyValue
	}
	livePolicyValue = p
	livePolicyStamp = st
	return p
}

// InvalidateLiveRouterPolicy drops the cached policy; the next read goes to disk.
func InvalidateLiveRouterPolicy() {
	livePolicyMu.Lock()
	livePolicyStamp = nil
	livePolicyValue = DefaultRouterPolicy()
	livePolicyMu.Unlock()
}

// SaveRouterPolicy validates, writes atomically and invalidates the live cache.
func SaveRouterPolicy(path string, p RouterPolicy) error {
	if path == "" {
		return fmt.Errorf("router policy: empty path")
	}
	if err := ValidateRouterPolicy(p); err != nil {
		return err
	}
	out, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	if err := routerV2WriteAtomic(path, out); err != nil {
		return err
	}
	InvalidateLiveRouterPolicy()
	return nil
}

func ValidateRouterOverride(o RouterOverride) error {
	if o.Objective != "" && !routerV2Contains(routerV2Objectives, o.Objective) {
		return fmt.Errorf("router override: objective must be cheap, fast or quality")
	}
	if o.MinConfidence < 0 || o.MinConfidence > 1 {
		return fmt.Errorf("router override: min_confidence must be in [0,1]")
	}
	if o.TopK < 0 || o.MaxCost < 0 {
		return fmt.Errorf("router override: top_k and max_cost must not be negative")
	}
	for _, id := range o.Allowed {
		if id == "" {
			return fmt.Errorf("router override: allowed ids must not be empty")
		}
	}
	return nil
}

// SelectRollout reports whether V2 runs for this request. "shadow" runs V2 for
// real and evaluates a second policy beside it; "off" leaves the caller on V1.
func SelectRollout(r RouterRollout, key string) bool {
	switch r.Mode {
	case "shadow":
		return true
	case "percent":
		sum := sha256.Sum256([]byte("rollout\x00" + r.ExperimentID + "\x00" + key))
		n := int(sum[0])<<8 | int(sum[1])
		return n%100 < r.Percent
	}
	return false
}

// SelectFallback picks the candidate to steer to when the primary pick is
// unavailable. The policy pin wins, then the objective's tier preference, then
// tier order.
func SelectFallback(set CandidateSet, p RouterPolicy, actor []string, objective string) (Candidate, bool) {
	allowed, _ := FilterCandidates(set, p, actor)
	if len(allowed) == 0 {
		return Candidate{}, false
	}
	if p.FallbackCandidate != "" {
		for _, c := range allowed {
			if c.ID == p.FallbackCandidate {
				return c, true
			}
		}
	}
	order := []string{"fallback", "cheap", "strong"}
	switch objective {
	case "cheap":
		order = []string{"cheap", "fallback", "strong"}
	case "quality":
		order = []string{"strong", "fallback", "cheap"}
	}
	for _, tier := range order {
		for _, c := range allowed {
			if c.Tier == tier {
				return c, true
			}
		}
	}
	return allowed[0], true
}

const routerV2DefaultConfirmTTL = 300 * time.Second
const routerV2ConfirmCap = 1024

var routerConfirmMu sync.Mutex
var routerConfirmSet = map[string]time.Time{}

// RouterConfirmKey scopes a confirmation to the exact snapshot, policy and
// candidate, so it cannot authorize a different decision.
func RouterConfirmKey(snapshotHash, policyHash, selected string) string {
	sum := sha256.Sum256([]byte(snapshotHash + "\x00" + policyHash + "\x00" + selected))
	return hex.EncodeToString(sum[:])
}

func ConfirmRouterDecision(snapshotHash, policyHash, selected string, ttl time.Duration, now time.Time) (string, error) {
	if selected == "" {
		return "", fmt.Errorf("router confirm: empty candidate")
	}
	if ttl <= 0 {
		ttl = routerV2DefaultConfirmTTL
	}
	key := RouterConfirmKey(snapshotHash, policyHash, selected)
	routerConfirmMu.Lock()
	for k, exp := range routerConfirmSet {
		if now.After(exp) {
			delete(routerConfirmSet, k)
		}
	}
	for len(routerConfirmSet) >= routerV2ConfirmCap {
		var oldest string
		var oldestExp time.Time
		for k, exp := range routerConfirmSet {
			if oldest == "" || exp.Before(oldestExp) {
				oldest, oldestExp = k, exp
			}
		}
		delete(routerConfirmSet, oldest)
	}
	routerConfirmSet[key] = now.Add(ttl)
	routerConfirmMu.Unlock()
	return key, nil
}

// RouterDecisionConfirmed reports whether this exact decision was confirmed and
// the confirmation has not expired.
func RouterDecisionConfirmed(snapshotHash, policyHash, selected string, now time.Time) bool {
	key := RouterConfirmKey(snapshotHash, policyHash, selected)
	routerConfirmMu.Lock()
	defer routerConfirmMu.Unlock()
	exp, ok := routerConfirmSet[key]
	if !ok {
		return false
	}
	if now.After(exp) {
		delete(routerConfirmSet, key)
		return false
	}
	return true
}

// InvalidateRouterConfirmations drops every pending confirmation.
func InvalidateRouterConfirmations() {
	routerConfirmMu.Lock()
	routerConfirmSet = map[string]time.Time{}
	routerConfirmMu.Unlock()
}

// RouterSLOSample is one observed request outcome.
type RouterSLOSample struct {
	OK        bool
	LatencyMS int
}

// RouterSLOBreached evaluates the window and names the first breached rule. The
// latency rule breaches when the slowest sample exceeds the SLO.
func RouterSLOBreached(slo RouterSLO, samples []RouterSLOSample) (bool, string) {
	if len(samples) == 0 {
		return false, ""
	}
	if slo.MinSamples > 0 && len(samples) < slo.MinSamples {
		return false, ""
	}
	errs := 0
	slowest := 0
	for _, s := range samples {
		if !s.OK {
			errs++
		}
		if s.LatencyMS > slowest {
			slowest = s.LatencyMS
		}
	}
	if slo.MaxErrorRate > 0 && float64(errs)/float64(len(samples)) > slo.MaxErrorRate {
		return true, "error_rate"
	}
	if slo.MaxLatencyMS > 0 && slowest > slo.MaxLatencyMS {
		return true, "latency"
	}
	return false, ""
}

// AutoRollbackOnSLOBreach restores the policy backup when the window breaches,
// so an operator can drive it from the sampler of their choice.
func AutoRollbackOnSLOBreach(path string, slo RouterSLO, samples []RouterSLOSample) (string, error) {
	breached, rule := RouterSLOBreached(slo, samples)
	if !breached {
		return "", nil
	}
	if err := RollbackRouterPolicy(path); err != nil {
		return rule, err
	}
	return rule, nil
}
