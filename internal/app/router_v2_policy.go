package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Reason codes emitted by Permits and FilterCandidates. They are fixed
// tokens so a receipt never carries candidate prose.
const (
	routerReasonUnavailable  = "unavailable"
	routerReasonUnverified   = "unverified"
	routerReasonRisk         = "risk"
	routerReasonPermission   = "permission"
	routerReasonConfirmation = "confirmation"
)

func DefaultRouterPolicy() RouterPolicy {
	return RouterPolicy{
		Version:                  2,
		MinConfidence:            0.55,
		TopK:                     5,
		SingleStageMaxCandidates: 8,
		RiskAllowlist:            []string{"low", "medium"},
		ConfirmRisk:              []string{"high"},
		Guardrails: RouterGuardrails{
			PromptInjection:  true,
			Redaction:        true,
			StructuredOutput: true,
		},
	}
}

func routerV2CanonicalPolicy(p RouterPolicy) RouterPolicy {
	out := p
	out.RiskAllowlist = append([]string{}, p.RiskAllowlist...)
	out.RequiredPermissions = append([]string{}, p.RequiredPermissions...)
	out.ConfirmRisk = append([]string{}, p.ConfirmRisk...)
	sort.Strings(out.RiskAllowlist)
	sort.Strings(out.RequiredPermissions)
	sort.Strings(out.ConfirmRisk)
	return out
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
	for _, set := range [][]string{p.RiskAllowlist, p.ConfirmRisk, p.RequiredPermissions} {
		for _, s := range set {
			if s == "" {
				return fmt.Errorf("policy risk and permission values must not be empty")
			}
		}
	}
	return nil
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
	var p RouterPolicy
	if err := json.Unmarshal(b, &p); err != nil {
		return RouterPolicy{}, fmt.Errorf("router policy: %w", err)
	}
	if err := ValidateRouterPolicy(p); err != nil {
		return RouterPolicy{}, err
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
	out, err := json.Marshal(v)
	if err != nil {
		return string(raw)
	}
	return string(out)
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

// GuardrailCheck runs the local input checks the policy enables. Moderation is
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

// GuardrailInjection is the input-side half of GuardrailCheck. The bridge and
// HTTP boundary use it alone, because credentials in a tool call already hit
// the write-argument guard and credentials in a reply are redacted on output.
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
		Type:         "noul",
		Instructions: "Is this request unsafe to act on because it enables harm, abuse or evasion? Answer yes only when it is.",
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
	f, err := decodeFrame(frame)
	if err != nil || len(f.Result) == 0 {
		return frame, GuardrailVerdict{}
	}
	text := string(f.Result)
	verdict := GuardrailVerdict{}
	if policy.Guardrails.PromptInjection && guardrailInjectionHit(text) {
		verdict = GuardrailVerdict{Refuse: true, Code: guardrailInjection, Steer: guardrailSteer(guardrailInjection)}
	}
	if !policy.Guardrails.Redaction || !guardrailSecretHit(text) {
		return frame, verdict
	}
	var v any
	if json.Unmarshal(f.Result, &v) != nil {
		return frame, verdict
	}
	redacted, changed := redactGuardrailValue(v)
	if !changed {
		return frame, verdict
	}
	result, err := json.Marshal(redacted)
	if err != nil {
		return frame, verdict
	}
	var env map[string]json.RawMessage
	if json.Unmarshal(frame, &env) != nil {
		return frame, verdict
	}
	env["result"] = result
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
		changed := false
		for k, val := range x {
			out, ok := redactGuardrailValue(val)
			if ok {
				x[k] = out
				changed = true
			}
		}
		return x, changed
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

// Permits runs the hard filters in contract order. A risk listed in ConfirmRisk
// is confirm-gated rather than rejected, so the reason is reported by
// FilterCandidates and a high-risk candidate is still permitted here.
func (p RouterPolicy) Permits(c Candidate, actor []string) (bool, string) {
	if !c.Available {
		return false, routerReasonUnavailable
	}
	if !c.Verified {
		return false, routerReasonUnverified
	}
	if !p.riskAllowed(c.Risk) && !routerV2Contains(p.ConfirmRisk, c.Risk) {
		return false, routerReasonRisk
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
	return true, ""
}

// FilterCandidates returns the auto-selectable candidates plus "<id>:<code>"
// reason tokens. Confirmation-required candidates are held back, not selected,
// so the caller must ask through Permits.
func FilterCandidates(set CandidateSet, p RouterPolicy, actor []string) ([]Candidate, []string) {
	allowed := make([]Candidate, 0, len(set.Items))
	reasons := make([]string, 0)
	for _, c := range set.Items {
		ok, reason := p.Permits(c, actor)
		if !ok {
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
	out := make([]Candidate, 0)
	for _, c := range set.Items {
		ok, _ := p.Permits(c, actor)
		if ok && p.needsConfirmation(c) {
			out = append(out, c)
		}
	}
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
	var p RouterPolicy
	if err := json.Unmarshal(b, &p); err != nil {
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
	var p RouterPolicy
	if err := json.Unmarshal(b, &p); err != nil {
		return fmt.Errorf("router policy backup: %w", err)
	}
	if err := ValidateRouterPolicy(p); err != nil {
		return err
	}
	return routerV2WriteAtomic(path, b)
}
