package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
)

// Router V2 is additive. V1 routeResult, cache keys and receipts stay the
// source of truth while WALSY_ROUTER_V2 is off.
type CandidateKind string

const (
	CandidateModel  CandidateKind = "model"
	CandidateTool   CandidateKind = "tool"
	CandidateSkill  CandidateKind = "skill"
	CandidateMCP    CandidateKind = "mcp"
	CandidateCLI    CandidateKind = "cli"
	CandidatePlugin CandidateKind = "plugin"
)

// CandidateStatus is the typed outcome of a router decision.
type CandidateStatus string

const (
	RouterSelected          CandidateStatus = "selected"
	RouterNoDecision        CandidateStatus = "no_decision"
	RouterNeedsConfirmation CandidateStatus = "needs_confirmation"
)

// Candidate is one routable thing. ID is stable and is the SO criteria key.
type Candidate struct {
	ID           string        `json:"id"`
	Kind         CandidateKind `json:"kind"`
	Name         string        `json:"name"`
	Provider     string        `json:"provider,omitempty"`
	Model        string        `json:"model,omitempty"`
	Tier         string        `json:"tier,omitempty"`
	Available    bool          `json:"available"`
	Verified     bool          `json:"verified"`
	Permissions  []string      `json:"permissions,omitempty"`
	Risk         string        `json:"risk,omitempty"`
	Confirmation string        `json:"confirmation,omitempty"`
	// EffectScope names what the candidate may touch. Empty means read-only.
	EffectScope string `json:"effect_scope,omitempty"`
	CostMicros  int64  `json:"cost_micros,omitempty"`
	DeadlineMS  int    `json:"deadline_ms,omitempty"`
}

// CandidateSet is a snapshot. The hash covers the normalized, deduped items so
// a cache hit can prove it saw the same candidates.
type CandidateSet struct {
	ID           string      `json:"id,omitempty"`
	Items        []Candidate `json:"items"`
	SnapshotHash string      `json:"snapshot_hash"`
}

func NewCandidateSet(id string, items []Candidate) CandidateSet {
	out := make([]Candidate, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, c := range items {
		if c.ID == "" || seen[c.ID] {
			continue
		}
		seen[c.ID] = true
		c.Permissions = append([]string(nil), c.Permissions...)
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	s := CandidateSet{ID: id, Items: out}
	s.SnapshotHash = s.Hash()
	return s
}

func (s CandidateSet) Hash() string {
	b, _ := json.Marshal(struct {
		ID    string      `json:"id,omitempty"`
		Items []Candidate `json:"items"`
	}{ID: s.ID, Items: s.Items})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (s CandidateSet) IDs() []string {
	out := make([]string, len(s.Items))
	for i, c := range s.Items {
		out[i] = c.ID
	}
	return out
}

func (s CandidateSet) ByID(id string) (Candidate, bool) {
	for _, c := range s.Items {
		if c.ID == id {
			return c, true
		}
	}
	return Candidate{}, false
}

// RouterDecision is the typed V2 output. It can ride beside V1 routeResult.
type RouterDecision struct {
	Status       CandidateStatus `json:"status"`
	Selected     string          `json:"selected,omitempty"`
	Reason       string          `json:"reason,omitempty"`
	JEVChoice    string          `json:"jev_choice,omitempty"`
	Confidence   float64         `json:"confidence,omitempty"`
	Candidates   []string        `json:"candidates,omitempty"`
	Fallback     string          `json:"fallback,omitempty"`
	SnapshotHash string          `json:"snapshot_hash,omitempty"`
	PolicyHash   string          `json:"policy_hash,omitempty"`
	RawJEVHash   string          `json:"raw_jev_sha256,omitempty"`
	Stage        string          `json:"stage,omitempty"`
	PlanID       string          `json:"plan_id,omitempty"`
}

func (d RouterDecision) IsSelected() bool { return d.Status == RouterSelected }

// RouterPolicy is the V2 policy file shape.
type RouterPolicy struct {
	Version                  int      `json:"version"`
	MinConfidence            float64  `json:"min_confidence"`
	TopK                     int      `json:"top_k"`
	SingleStageMaxCandidates int      `json:"single_stage_max_candidates"`
	RiskAllowlist            []string `json:"risk_allowlist"`
	RequiredPermissions      []string `json:"required_permissions"`
	ConfirmRisk              []string `json:"confirm_risk"`
	AllowedEffectScopes      []string `json:"allowed_effect_scopes,omitempty"`
	MaxCostMicros            int64    `json:"max_cost_micros,omitempty"`
	MaxDeadlineMS            int      `json:"max_deadline_ms,omitempty"`
	MaxInputBytes            int      `json:"max_input_bytes,omitempty"`
	MaxInputTokens           int      `json:"max_input_tokens,omitempty"`
	TimeoutMS                int      `json:"timeout_ms,omitempty"`
	MinEnvelopeScore         float64  `json:"min_envelope_score,omitempty"`
}

// PlanMode is the execution shape of one router plan.
type PlanMode string

const (
	PlanSerial PlanMode = "serial"
	PlanBatch  PlanMode = "batch"
	PlanBeam   PlanMode = "beam"
)

// PlanStep is one candidate step. The router selects, the host executes.
type PlanStep struct {
	Candidate   Candidate `json:"candidate"`
	Instruction string    `json:"instruction,omitempty"`
}

// RouterPlan is a typed multi-step plan. Steps are never executed here.
type RouterPlan struct {
	ID    string     `json:"id"`
	Mode  PlanMode   `json:"mode"`
	Steps []PlanStep `json:"steps"`
}

// routerReceipt is the V2 sidecar line. It never carries prompts or keys.
type routerReceipt struct {
	Seq          int      `json:"seq"`
	Prev         string   `json:"prev"`
	Status       string   `json:"status"`
	Selected     string   `json:"selected,omitempty"`
	Reason       string   `json:"reason,omitempty"`
	JEVChoice    string   `json:"jev_choice,omitempty"`
	Fallback     string   `json:"fallback,omitempty"`
	SnapshotHash string   `json:"candidate_snapshot_hash,omitempty"`
	PolicyHash   string   `json:"policy_hash,omitempty"`
	RawJEVHash   string   `json:"raw_jev_sha256,omitempty"`
	Candidates   []string `json:"candidates,omitempty"`
	Stage        string   `json:"stage,omitempty"`
	PlanID       string   `json:"plan_id,omitempty"`
}

// RawJEVRecord is the opt-in, short-retention raw decision trace. It is never
// written unless WALSY_ROUTER_RAW=on and the secret scan passes.
type RawJEVRecord struct {
	Stage         string             `json:"stage"`
	Choice        string             `json:"choice,omitempty"`
	Confidence    float64            `json:"confidence,omitempty"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
	Reason        string             `json:"reason,omitempty"`
}
