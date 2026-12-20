package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// Reason codes emitted by Permits and FilterCandidates. They are fixed
// tokens so a receipt never carries candidate prose.
const (
	routerReasonUnavailable  = "unavailable"
	routerReasonUnverified   = "unverified"
	routerReasonRisk         = "risk"
	routerReasonPermission   = "permission"
	routerReasonConfirmation = "confirmation"
	routerReasonContent      = "content"
	routerReasonDataPolicy   = "data_policy"
	routerReasonContext      = "context"
	routerReasonCapability   = "capability"
	routerReasonSchema       = "schema"
)

func DefaultRouterPolicy() RouterPolicy {
	return RouterPolicy{
		Version:                  2,
		MinConfidence:            0.55,
		TopK:                     5,
		SingleStageMaxCandidates: 8,
		RiskAllowlist:            []string{"low", "medium"},
		ConfirmRisk:              []string{"high"},
	}
}

func routerV2CanonicalPolicy(p RouterPolicy) RouterPolicy {
	out := p
	out.RiskAllowlist = append([]string{}, p.RiskAllowlist...)
	out.RequiredPermissions = append([]string{}, p.RequiredPermissions...)
	out.ConfirmRisk = append([]string{}, p.ConfirmRisk...)
	out.ContentSignals = append([]string{}, p.ContentSignals...)
	out.ProviderAllowlist = append([]string{}, p.ProviderAllowlist...)
	out.RequiredCapabilities.Modalities = append([]string{}, p.RequiredCapabilities.Modalities...)
	if p.RequiredDataPolicy != nil {
		dp := *p.RequiredDataPolicy
		out.RequiredDataPolicy = &dp
	}
	sort.Strings(out.RiskAllowlist)
	sort.Strings(out.RequiredPermissions)
	sort.Strings(out.ConfirmRisk)
	sort.Strings(out.ContentSignals)
	sort.Strings(out.ProviderAllowlist)
	sort.Strings(out.RequiredCapabilities.Modalities)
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
// the digest the gate and the discovered candidate both compare against.
func schemaHashForTool(name string) string {
	sum := sha256.Sum256([]byte("tool-schema\x00" + name))
	return hex.EncodeToString(sum[:])
}

// routerV2GatePolicy is swappable in tests. The bridge uses the default policy,
// which is the same policy routeV2 applies when no file is loaded.
var routerV2GatePolicy = func() RouterPolicy { return DefaultRouterPolicy() }

// routerV2ToolGate runs the V2 hard filters for a tool before the decision
// call. Registry verification is not re-proved here; the allow decision owns
// that, and this gate owns policy shape.
func routerV2ToolGate(tool string) (bool, string) {
	if tool == "" {
		return true, ""
	}
	c := Candidate{
		ID: "tool:" + tool, Kind: CandidateTool, Name: tool,
		Available: true, Verified: true, Risk: "low",
		ToolSchemaHash: schemaHashForTool(tool),
	}
	return routerV2GatePolicy().Permits(c, nil)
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
