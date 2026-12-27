package app

import "testing"

func TestRouterObjectiveFiltersCostAndLatency(t *testing.T) {
	p := DefaultRouterPolicy()
	p.MaxCost = 3
	p.MaxLatencyMS = 100
	set := NewCandidateSet("snap", []Candidate{
		{ID: "tool.ok", Kind: CandidateTool, Available: true, Verified: true, Risk: "low", Cost: 2, LatencyMS: 50},
		{ID: "tool.cost", Kind: CandidateTool, Available: true, Verified: true, Risk: "low", Cost: 9},
		{ID: "tool.slow", Kind: CandidateTool, Available: true, Verified: true, Risk: "low", LatencyMS: 500},
	})
	allowed, reasons := FilterCandidates(set, p, nil)
	if len(allowed) != 1 || allowed[0].ID != "tool.ok" {
		t.Fatalf("allowed = %+v", allowed)
	}
	if len(reasons) != 2 || reasons[0] != "tool.cost:cost" || reasons[1] != "tool.slow:latency" {
		t.Fatalf("reasons = %v", reasons)
	}
}

func TestRouterObjectiveBreaksEqualScores(t *testing.T) {
	items := []Candidate{
		{ID: "tool.expensive", Kind: CandidateTool, Cost: 5, LatencyMS: 20, QualityTier: "cheap"},
		{ID: "tool.cheap", Kind: CandidateTool, Cost: 1, LatencyMS: 80, QualityTier: "strong"},
	}
	scores := map[string]float64{"tool.expensive": 0.9, "tool.cheap": 0.9}

	for _, tc := range []struct {
		objective string
		want      string
	}{
		{"cost", "tool.cheap"},
		{"latency", "tool.expensive"},
	} {
		p := DefaultRouterPolicy()
		p.Objective = tc.objective
		best, _, ok := bestCandidate(items, scores, p)
		if !ok || best.ID != tc.want {
			t.Fatalf("%s best = %v", tc.objective, best)
		}
	}

	p := DefaultRouterPolicy()
	p.Objective = "quality"
	if best, _, _ := bestCandidate(items, scores, p); best.ID != "tool.cheap" {
		t.Fatalf("quality best = %v", best)
	}
	p.Objective = "cost"
	p.PreferredTier = "strong"
	if best, _, _ := bestCandidate(items, scores, p); best.ID != "tool.cheap" {
		t.Fatalf("preferred tier best = %v", best)
	}
}

func TestRouterLoadBalanceBreaksEqualScores(t *testing.T) {
	items := []Candidate{
		{ID: "tool.a", Kind: CandidateTool, Weight: 1, InFlight: 0},
		{ID: "tool.b", Kind: CandidateTool, Weight: 5, InFlight: 4},
	}
	scores := map[string]float64{"tool.a": 0.9, "tool.b": 0.9}

	p := DefaultRouterPolicy()
	p.LoadBalance = "weighted"
	if best, _, _ := bestCandidate(items, scores, p); best.ID != "tool.b" {
		t.Fatalf("weighted best = %v", best)
	}
	p.LoadBalance = "least_busy"
	if best, _, _ := bestCandidate(items, scores, p); best.ID != "tool.a" {
		t.Fatalf("least_busy best = %v", best)
	}
}

func TestLocalCandidateScoreIsDeterministic(t *testing.T) {
	set := NewCandidateSet("snap", []Candidate{
		{ID: "tool.pick", Kind: CandidateTool, Name: "pick", Available: true, Risk: "low"},
		{ID: "tool.other", Kind: CandidateTool, Name: "other", Available: true, Risk: "low"},
	})
	p := DefaultRouterPolicy()
	first := LocalCandidateScore(set, "pick the tool", p)
	second := LocalCandidateScore(set, "pick the tool", p)
	if first["tool.pick"] != second["tool.pick"] || first["tool.pick"] <= first["tool.other"] {
		t.Fatalf("scores = %v then %v", first, second)
	}
}

func TestSelectWithFallbackOnEmptyRemote(t *testing.T) {
	routerV2Cache = NewRouterCache(4)
	set := NewCandidateSet("snap", []Candidate{
		{ID: "tool.pick", Kind: CandidateTool, Name: "pick", Available: true, Verified: true, Risk: "low"},
		{ID: "tool.other", Kind: CandidateTool, Name: "other", Available: true, Verified: true, Risk: "low"},
	})
	dec, err := SelectWithFallback(set, DefaultRouterPolicy(), "pick the tool", func([]Candidate) map[string]float64 {
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if dec.Reason != "local_fallback:empty_scores" || dec.Selected != "tool.pick" || dec.Stage != "local" {
		t.Fatalf("decision = %+v", dec)
	}
}

func TestClassifyComplexity(t *testing.T) {
	if simple, complex := ClassifyComplexity("pick", stateEnvelope{State: "pick", Safe: true, Reversible: true}); !simple || complex {
		t.Fatalf("short safe request simple=%v complex=%v", simple, complex)
	}
	if simple, complex := ClassifyComplexity("x", stateEnvelope{State: "do this then do that", Safe: true, Reversible: true}); simple || !complex {
		t.Fatalf("marker request simple=%v complex=%v", simple, complex)
	}
	long := ""
	for i := 0; i < 70; i++ {
		long += "word "
	}
	if simple, complex := ClassifyComplexity("x", stateEnvelope{State: long, Safe: true, Reversible: true}); simple || !complex {
		t.Fatalf("long request simple=%v complex=%v", simple, complex)
	}
	if simple, complex := ClassifyComplexity("x", stateEnvelope{State: "short", Safe: false, Reversible: false}); simple || !complex {
		t.Fatalf("unsafe request simple=%v complex=%v", simple, complex)
	}
}

func TestFilterHealthyDropsOpenBreaker(t *testing.T) {
	name := "V2-Advanced-Health-Provider"
	for i := 0; i < 40; i++ {
		routerRecord(name, false, 0)
	}
	items := []Candidate{{ID: "model:x", Kind: CandidateModel, Provider: name, Available: true}}
	healthy, reasons := FilterHealthy(items)
	if len(healthy) != 0 || len(reasons) != 1 || reasons[0] != "model:x:unavailable" {
		t.Fatalf("healthy = %v reasons = %v", healthy, reasons)
	}
}

func TestRouteV2SimpleRequestNarrowsCandidates(t *testing.T) {
	routerV2Cache = NewRouterCache(4)
	set := NewCandidateSet("snap", []Candidate{
		{ID: "tool.a", Kind: CandidateTool, Name: "A", Available: true, Verified: true, Risk: "low"},
		{ID: "tool.b", Kind: CandidateTool, Name: "B", Available: true, Verified: true, Risk: "low"},
		{ID: "tool.c", Kind: CandidateTool, Name: "C", Available: true, Verified: true, Risk: "low"},
		{ID: "tool.d", Kind: CandidateTool, Name: "D", Available: true, Verified: true, Risk: "low"},
	})
	p := DefaultRouterPolicy()
	p.Complexity.SimpleMaxCandidates = 1
	seen := 0
	ask := func(_ string, _ soQuestion) soDecision {
		seen = 1
		return soDecision{Probabilities: map[string]float64{"tool.a": 0.9}}
	}
	r, ok := routeV2("pick", stateEnvelope{State: "pick", Safe: true, Reversible: true}, set, p, ask)
	if !ok || r.Router == nil || r.Router.Selected != "tool.a" || seen != 1 {
		t.Fatalf("route = %+v ok=%v", r, ok)
	}
	if len(r.Router.Candidates) != 1 {
		t.Fatalf("candidates = %v", r.Router.Candidates)
	}
}

func TestRouteV2FallsBackWhenAskEmpty(t *testing.T) {
	routerV2Cache = NewRouterCache(4)
	set := NewCandidateSet("snap", []Candidate{
		{ID: "tool.pick", Kind: CandidateTool, Name: "pick", Available: true, Verified: true, Risk: "low"},
	})
	ask := func(string, soQuestion) soDecision { return soDecision{} }
	r, ok := routeV2("pick", stateEnvelope{State: "pick", Safe: true, Reversible: true}, set, DefaultRouterPolicy(), ask)
	if !ok || r.Router == nil || r.Router.Reason != "local_fallback:empty_scores" || r.Router.Selected != "tool.pick" {
		t.Fatalf("route = %+v ok=%v", r, ok)
	}
}

func TestAboveLowN9V2NoAnswerAndTimeoutTerminal(t *testing.T) {
	set := NewCandidateSet("snap", []Candidate{
		{ID: "tool.one", Kind: CandidateTool, Name: "one", Available: true, Verified: true, Risk: "low"},
	})
	e := stateEnvelope{State: "choose the best tool for this multi-step deployment task with many words so it stays complex", Method: "tools/call", Safe: true, Reversible: true}
	policy := DefaultRouterPolicy()
	calls := 0
	dec := routeV2Select(e.State, e, set, policy, func(string, soQuestion) soDecision {
		calls++
		return soDecision{TimedOut: true}
	})
	if dec.Status != RouterNoDecision || dec.Reason != "so-timeout" || dec.Selected != "" || len(dec.Candidates) == 0 || calls != 1 {
		t.Fatalf("timeout decision = %+v calls=%d, want terminal no_decision so-timeout", dec, calls)
	}
	calls = 0
	dec = routeV2Select(e.State, e, set, policy, func(string, soQuestion) soDecision {
		calls++
		return soDecision{AnswerType: "noul"}
	})
	if dec.Status != RouterNeedsConfirmation || dec.Reason != "so-noul" || dec.Selected != "" || calls != 1 {
		t.Fatalf("noul decision = %+v calls=%d, want terminal needs_confirmation so-noul", dec, calls)
	}
}
