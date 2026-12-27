package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRouteV2SelectsAndCaches(t *testing.T) {
	routerV2Cache = NewRouterCache(16)
	set := NewCandidateSet("snap", []Candidate{
		{ID: "tool.a", Kind: CandidateTool, Name: "A", Available: true, Verified: true, Risk: "low"},
		{ID: "tool.b", Kind: CandidateTool, Name: "B", Available: true, Verified: true, Risk: "low"},
	})
	calls := 0
	ask := func(string, soQuestion) soDecision {
		calls++
		return soDecision{Probabilities: map[string]float64{"tool.a": 0.2, "tool.b": 0.8}}
	}
	r, ok := routeV2("pick", stateEnvelope{}, set, DefaultRouterPolicy(), ask)
	if !ok || r.Decision != decPin || r.Router == nil || r.Router.Selected != "tool.b" {
		t.Fatalf("route = %+v ok=%v", r, ok)
	}
	if calls == 0 {
		t.Fatal("SO was not asked")
	}
	before := calls
	r2, ok := routeV2("pick", stateEnvelope{}, set, DefaultRouterPolicy(), ask)
	if !ok || r2.Router == nil || r2.Router.Selected != "tool.b" {
		t.Fatalf("cached route = %+v ok=%v", r2, ok)
	}
	if calls != before {
		t.Fatalf("cache miss: asks %d -> %d", before, calls)
	}
}

func TestRouteV2ReportsConfirmation(t *testing.T) {
	routerV2Cache = NewRouterCache(16)
	p := DefaultRouterPolicy()
	p.RiskAllowlist = []string{"high"}
	p.ConfirmRisk = []string{"high"}
	set := NewCandidateSet("snap", []Candidate{
		{ID: "tool.danger", Kind: CandidateTool, Name: "Danger", Available: true, Verified: true, Risk: "high"},
	})
	r, ok := routeV2("confirm", stateEnvelope{}, set, p, nil)
	if !ok || r.Router == nil {
		t.Fatalf("route = %+v ok=%v", r, ok)
	}
	if r.Router.Status != RouterNeedsConfirmation || r.Router.Selected != "tool.danger" {
		t.Fatalf("decision = %+v", r.Router)
	}
	if r.Decision == decPin {
		t.Fatal("confirmation must not admit the candidate")
	}
}

func TestRouteV2SessionAffinityTieBreak(t *testing.T) {
	routerV2Cache = NewRouterCache(16)
	old := routerSessions
	routerSessions = NewSessionStore(8)
	defer func() { routerSessions = old }()

	set := NewCandidateSet("snap", []Candidate{
		{ID: "tool.a", Kind: CandidateTool, Name: "A", Available: true, Verified: true, Risk: "low"},
		{ID: "tool.b", Kind: CandidateTool, Name: "B", Available: true, Verified: true, Risk: "low"},
	})
	p := DefaultRouterPolicy()
	p.SessionAffinity = "ttl"
	p.SessionTTLSeconds = 60
	p.MinConfidence = 0.1
	p.LoadBalance = "none"
	ask := func(string, soQuestion) soDecision {
		return soDecision{Probabilities: map[string]float64{"tool.a": 0.5, "tool.b": 0.5}}
	}
	env := stateEnvelope{SessionID: sha256Hex([]byte("session-one"))}
	r, ok := routeV2("first state", env, set, p, ask)
	if !ok || r.Router == nil || r.Router.Selected != "tool.a" {
		t.Fatalf("fresh tie must fall to the lowest id: %+v ok=%v", r.Router, ok)
	}
	key := routerSessionKey(env, "first state")
	routerSessions.Put(key, SessionEntry{Selected: "tool.b"})
	r, ok = routeV2("second state", env, set, p, ask)
	if !ok || r.Router == nil || r.Router.Selected != "tool.b" {
		t.Fatalf("tie must follow the session's last candidate: %+v ok=%v", r.Router, ok)
	}
}

func TestRouterDecisionNextCandidateJSON(t *testing.T) {
	d := PostCheckDecision(RouterPolicy{PostCheck: "tool_verify"}, CandidateSet{},
		RouterDecision{Status: RouterSelected, Selected: "tool.a", Fallback: "tool.b"},
		RouterPostCheckSignal{ToolError: true})
	if !d.Escalated || d.NextCandidate != "tool.b" {
		t.Fatalf("fallback must be the next candidate: %+v", d)
	}
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"next_candidate":"tool.b"`) {
		t.Fatalf("next_candidate missing from JSON: %s", b)
	}
	var back RouterDecision
	if err := json.Unmarshal(b, &back); err != nil || back.NextCandidate != "tool.b" || !back.Escalated {
		t.Fatalf("round trip = %+v err=%v", back, err)
	}
}
