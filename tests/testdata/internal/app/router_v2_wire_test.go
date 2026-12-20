package app

import "testing"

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
