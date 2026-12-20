package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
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
	routerReasonMCPPolicy    = "mcp_policy"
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
	sort.Strings(out.RiskAllowlist)
	sort.Strings(out.RequiredPermissions)
	sort.Strings(out.ConfirmRisk)
	if len(p.MCPServers) > 0 {
		out.MCPServers = make(map[string]MCPPolicy, len(p.MCPServers))
		for name, pol := range p.MCPServers {
			if pol.Server == "" {
				pol.Server = name
			}
			pol.AllowedTools = append([]string{}, pol.AllowedTools...)
			pol.AllowedHosts = append([]string{}, pol.AllowedHosts...)
			sort.Strings(pol.AllowedTools)
			sort.Strings(pol.AllowedHosts)
			out.MCPServers[name] = pol
		}
	}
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

// MCPAllowed is the server/tool allowlist check. An empty MCPServers map means
// the operator configured no MCP policy, so V1 behaviour is unchanged. An
// unknown server, a server with no matching tool, or a tool not listed is
// refused with the fixed mcp_policy token.
func (p RouterPolicy) MCPAllowed(server, tool string) (bool, string) {
	if len(p.MCPServers) == 0 {
		return true, ""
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
	for name, pol := range p.MCPServers {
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

// mcpCallTarget extracts an MCP server and tool from a tools/call params
// object. Common relay shapes are server/tool names and a server field next to
// the tool name. A plain tool with no server stays outside MCP policy.
func mcpCallTarget(params json.RawMessage) (server, tool string, ok bool) {
	var call struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(params, &call) != nil || call.Name == "" {
		return "", "", false
	}
	name := strings.TrimSpace(call.Name)
	if i := strings.IndexAny(name, "/:"); i > 0 && i < len(name)-1 {
		return name[:i], name[i+1:], true
	}
	var args map[string]json.RawMessage
	_ = json.Unmarshal(call.Arguments, &args)
	for _, key := range []string{"mcp_server", "server"} {
		var s string
		if v, exists := args[key]; exists && json.Unmarshal(v, &s) == nil && s != "" {
			return s, name, true
		}
	}
	return "", "", false
}

// RouterPolicyPath is the single policy file location. WALSY_ROUTER_POLICY
// overrides the per-user default.
func RouterPolicyPath() string {
	for _, key := range []string{"WALSY_ROUTER_POLICY", "WALSY_ROUTER_POLICY_PATH"} {
		if p := strings.TrimSpace(os.Getenv(key)); p != "" {
			return p
		}
	}
	home, err := userHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "walsy", "router-policy.json")
}

// LiveRouterPolicy reads the policy file on every call so a rotated allowlist
// reaches an already-running daemon. A missing file keeps the V1 default; a
// malformed file also falls back rather than half-enforcing a typo.
func LiveRouterPolicy() RouterPolicy {
	p, err := LoadRouterPolicy(RouterPolicyPath())
	if err != nil {
		return DefaultRouterPolicy()
	}
	return p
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
	if ok, reason := p.MCPCandidateAllowed(c); !ok {
		return false, reason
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
