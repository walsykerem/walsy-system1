package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runtimeTestPolicy() RouterPolicy {
	return RouterPolicy{
		Version:                  1,
		MinConfidence:            0.5,
		TopK:                     3,
		SingleStageMaxCandidates: 5,
	}
}

func runtimeTestSet(n int) CandidateSet {
	items := make([]Candidate, 0, n)
	for i := 0; i < n; i++ {
		items = append(items, Candidate{
			ID:        string(rune('a' + i)),
			Kind:      CandidateModel,
			Name:      string(rune('a' + i)),
			Available: true,
			Verified:  true,
		})
	}
	return NewCandidateSet("set", items)
}

func TestRouterV2EnabledEnv(t *testing.T) {
	t.Setenv("WALSY_ROUTER_V2", "")
	if routerV2Enabled() {
		t.Fatal("unset must be disabled")
	}
	for _, v := range []string{"on", "1"} {
		t.Setenv("WALSY_ROUTER_V2", v)
		if !routerV2Enabled() {
			t.Fatalf("%q must enable router v2", v)
		}
	}
	for _, v := range []string{"true", "ON", "yes", " on", "2"} {
		t.Setenv("WALSY_ROUTER_V2", v)
		if routerV2Enabled() {
			t.Fatalf("%q must not enable router v2", v)
		}
	}
}

func TestRouterCacheKeyTracksSnapshotAndPolicy(t *testing.T) {
	p := runtimeTestPolicy()
	set := runtimeTestSet(3)
	key := RouterCacheKey("state-a", set, p)
	if key == "" {
		t.Fatal("empty cache key")
	}
	if again := RouterCacheKey("state-a", set, p); again != key {
		t.Fatal("cache key must be stable for identical inputs")
	}
	if other := RouterCacheKey("state-b", set, p); other == key {
		t.Fatal("cache key must change with state")
	}
	otherSet := NewCandidateSet("set", append(append([]Candidate(nil), set.Items...), Candidate{ID: "zz", Kind: CandidateModel, Name: "zz"}))
	if other := RouterCacheKey("state-a", otherSet, p); other == key {
		t.Fatal("cache key must change with snapshot hash")
	}
	p2 := p
	p2.TopK = p.TopK + 1
	if other := RouterCacheKey("state-a", set, p2); other == key {
		t.Fatal("cache key must change with policy hash")
	}
}

func TestRouterCacheBoundedFIFO(t *testing.T) {
	c := NewRouterCache(2)
	_, ok := c.Get("missing")
	if ok {
		t.Fatal("empty cache must miss")
	}
	c.Put("k1", RouterDecision{Selected: "a"})
	c.Put("k2", RouterDecision{Selected: "b"})
	c.Put("k3", RouterDecision{Selected: "c"})
	if _, ok := c.Get("k1"); ok {
		t.Fatal("oldest entry must be evicted at capacity")
	}
	d, ok := c.Get("k3")
	if !ok || d.Selected != "c" {
		t.Fatalf("newest entry missing: %+v %v", d, ok)
	}
	c.Put("k3", RouterDecision{Selected: "c2"})
	if d, _ := c.Get("k3"); d.Selected != "c2" {
		t.Fatal("re-put must overwrite the entry")
	}
}

func TestRouterV2ResolveFilteredChoiceKeepsJevChoice(t *testing.T) {
	probs := map[string]float64{"a": 0.2, "b": 0.5, "c": 0.3}
	allowed := map[string]bool{"a": true, "c": true}
	choice, reason := ResolveFilteredChoice("c", probs, allowed)
	if choice != "c" || reason != "" {
		t.Fatalf("allowed jev choice must pass through, got %q %q", choice, reason)
	}

	choice, reason = ResolveFilteredChoice("b", probs, allowed)
	if choice != "c" || reason != "manual_review" {
		t.Fatalf("blocked choice must fall back to top allowed, got %q %q", choice, reason)
	}
	if probs["b"] != 0.5 || probs["a"] != 0.2 || probs["c"] != 0.3 {
		t.Fatalf("probabilities must not be mutated: %+v", probs)
	}

	choice, reason = ResolveFilteredChoice("b", probs, map[string]bool{})
	if choice != "" || reason != "no_decision" {
		t.Fatalf("empty allowlist must return no_decision, got %q %q", choice, reason)
	}
}

func TestRouterPlanBuildsStableIDs(t *testing.T) {
	items := runtimeTestSet(3).Items
	p1, err := BuildRouterPlan(PlanSerial, items)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := BuildRouterPlan(PlanSerial, items)
	if err != nil {
		t.Fatal(err)
	}
	if p1.ID == "" || p1.ID != p2.ID {
		t.Fatalf("plan id must be content stable: %q vs %q", p1.ID, p2.ID)
	}
	p3, err := BuildRouterPlan(PlanBatch, items)
	if err != nil {
		t.Fatal(err)
	}
	if p3.ID == p1.ID {
		t.Fatal("mode must change the plan id")
	}
	if len(p1.Steps) != 3 {
		t.Fatalf("want 3 steps, got %d", len(p1.Steps))
	}
	if _, err := BuildRouterPlan(PlanSerial, nil); err == nil {
		t.Fatal("empty items must be rejected")
	}
	if _, err := BuildRouterPlan(PlanMode("turbo"), items); err == nil {
		t.Fatal("unknown mode must be rejected")
	}
}

func TestRouterPlanModeExecutionCounts(t *testing.T) {
	set := runtimeTestSet(5)
	policy := runtimeTestPolicy()
	policy.TopK = 2

	tests := []struct {
		mode  PlanMode
		calls int
		done  int
	}{
		{PlanSerial, 2, 2},
		{PlanBatch, 5, 1},
		{PlanBeam, 2, 2},
	}
	for _, tc := range tests {
		plan, err := BuildRouterPlan(tc.mode, set.Items)
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		// success on the second step only, so serial and beam must stop early
		exec := func(step PlanStep) (bool, error) {
			calls++
			return calls == 2, nil
		}
		ran, err := RunRouterPlan(plan, policy, exec)
		if err != nil {
			t.Fatalf("%s: %v", tc.mode, err)
		}
		if calls != tc.calls {
			t.Fatalf("%s: want %d exec calls, got %d", tc.mode, tc.calls, calls)
		}
		if len(ran) != tc.done {
			t.Fatalf("%s: want %d returned steps, got %d", tc.mode, tc.done, len(ran))
		}
	}

	plan, err := BuildRouterPlan(PlanSerial, set.Items)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RunRouterPlan(plan, policy, nil); err == nil {
		t.Fatal("nil exec must be rejected")
	}
}

func TestRouterV2DiscoverCandidateManifest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	good := Candidate{ID: "a", Kind: CandidateModel, Name: "a"}
	good.Digest = routerCandidateDigest(good)
	signedOnly := Candidate{ID: "e", Kind: CandidateModel, Name: "e", SignedBy: "release"}
	bad := Candidate{ID: "f", Kind: CandidateModel, Name: "f", Digest: strings.Repeat("0", 64)}
	raw, err := json.Marshal(map[string]any{"items": []Candidate{
		good,
		{ID: "d", Kind: CandidateTool, Name: "d"},
		signedOnly,
		bad,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	base := NewCandidateSet("base", []Candidate{
		{ID: "a", Kind: CandidateModel, Name: "a", Verified: false},
		{ID: "b", Kind: CandidateModel, Name: "b", Available: true, Verified: true},
	})
	got, err := DiscoverCandidateManifest(path, base)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 5 {
		t.Fatalf("want 5 deduped items, got %d: %v", len(got.Items), got.IDs())
	}
	if got.ID != base.ID {
		t.Fatalf("merge must keep base id, got %q", got.ID)
	}
	a, ok := got.ByID("a")
	if !ok || !a.Available || !a.Verified {
		t.Fatalf("discovered a must be available and digest-verified: %+v", a)
	}
	d, ok := got.ByID("d")
	if !ok || !d.Available || d.Verified {
		t.Fatalf("discovered d must be available but not verified: %+v", d)
	}
	if e, _ := got.ByID("e"); e.Verified {
		t.Fatalf("signed_by without digest must not verify: %+v", e)
	}
	if f, _ := got.ByID("f"); f.Verified {
		t.Fatalf("mismatched digest must not verify: %+v", f)
	}
	if got.ManifestHash != sha256Hex(raw) {
		t.Fatal("manifest hash must be the manifest file digest")
	}
	if got.SnapshotHash != got.Hash() {
		t.Fatal("snapshot hash must be recomputed")
	}
	if got.SnapshotHash == base.SnapshotHash {
		t.Fatal("snapshot hash must change after discovery")
	}
	if _, err := DiscoverCandidateManifest(filepath.Join(dir, "missing.json"), base); err == nil {
		t.Fatal("missing manifest must error")
	}
}

func TestTwoStageSelectCoarseThenFinal(t *testing.T) {
	set := runtimeTestSet(40)
	policy := runtimeTestPolicy()
	policy.TopK = 4
	policy.SingleStageMaxCandidates = 10

	var widths []int
	score := func(items []Candidate) map[string]float64 {
		widths = append(widths, len(items))
		out := make(map[string]float64, len(items))
		for i, c := range items {
			out[c.ID] = 0.9 - float64(i)/100
		}
		return out
	}
	d, err := TwoStageSelect(set, policy, score)
	if err != nil {
		t.Fatal(err)
	}
	if len(widths) != 2 {
		t.Fatalf("want 2 scoring passes, got %d (%v)", len(widths), widths)
	}
	if widths[0] != 40 || widths[1] > policy.TopK {
		t.Fatalf("want coarse 40 then final <= %d, got %v", policy.TopK, widths)
	}
	if d.Stage != "final" {
		t.Fatalf("want final stage, got %q", d.Stage)
	}
	if d.Status != RouterSelected || d.Selected == "" || d.JEVChoice == "" {
		t.Fatalf("want a selected candidate: %+v", d)
	}
	if d.SnapshotHash != set.SnapshotHash || d.PolicyHash != policy.Hash() {
		t.Fatal("decision must carry snapshot and policy hashes")
	}
	if d.Confidence < policy.MinConfidence {
		t.Fatalf("selected candidate below cut: %v", d.Confidence)
	}

	single, err := TwoStageSelect(runtimeTestSet(3), policy, func(items []Candidate) map[string]float64 {
		out := map[string]float64{}
		for _, c := range items {
			out[c.ID] = 0.9
		}
		return out
	})
	if err != nil {
		t.Fatal(err)
	}
	if single.Stage != "single" || single.Status != RouterSelected {
		t.Fatalf("small snapshot must use a single stage: %+v", single)
	}
}

func TestTwoStageSelectBelowCut(t *testing.T) {
	set := runtimeTestSet(3)
	policy := runtimeTestPolicy()
	policy.MinConfidence = 0.9
	d, err := TwoStageSelect(set, policy, func(items []Candidate) map[string]float64 {
		out := map[string]float64{}
		for _, c := range items {
			out[c.ID] = 0.2
		}
		return out
	})
	if err != nil {
		t.Fatal(err)
	}
	if d.Status != RouterNoDecision || d.Selected != "" {
		t.Fatalf("below cut must be no_decision: %+v", d)
	}
	if d.JEVChoice == "" {
		t.Fatal("no_decision must still record what the engine preferred")
	}

	empty, err := TwoStageSelect(set, policy, func([]Candidate) map[string]float64 { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if empty.Status != RouterNoDecision || empty.Reason != "empty_scores" {
		t.Fatalf("empty scores must be no_decision/empty_scores: %+v", empty)
	}
}

func TestOutcomeTableBoundedAndAdjusts(t *testing.T) {
	tbl := NewOutcomeTable(4)
	for i := 0; i < 6; i++ {
		tbl.Record(RouterOutcome{CandidateID: "a", Success: i < 5})
	}
	if tbl.Len() != 4 {
		t.Fatalf("len = %d, want the window to stay at 4", tbl.Len())
	}
	// The window now holds three successes and one failure.
	adj := tbl.Adjustment("a")
	if adj <= 0 || adj > 0.05 {
		t.Fatalf("adjustment = %v, want a small positive correction", adj)
	}
	if got := tbl.Adjustment("unknown"); got != 0 {
		t.Fatalf("unknown adjustment = %v, want 0", got)
	}
}

func TestTwoStageSelectUsesAdaptiveOutcomes(t *testing.T) {
	old := routerOutcomes
	routerOutcomes = NewOutcomeTable(16)
	defer func() { routerOutcomes = old }()

	set := runtimeTestSet(2)
	policy := runtimeTestPolicy()
	policy.MinConfidence = 0.1
	policy.LoadBalance = "none"
	score := func(group []Candidate) map[string]float64 {
		return map[string]float64{"a": 0.6, "b": 0.6}
	}
	dec, err := TwoStageSelect(set, policy, score)
	if err != nil || dec.Selected != "a" {
		t.Fatalf("tie must fall to the lowest id: %+v err=%v", dec, err)
	}
	policy.AdaptiveOutcomes = true
	for i := 0; i < 4; i++ {
		RecordOutcome(RouterOutcome{CandidateID: "b", Success: true})
	}
	dec, err = TwoStageSelect(set, policy, score)
	if err != nil || dec.Selected != "b" {
		t.Fatalf("outcome correction must break the tie to b: %+v err=%v", dec, err)
	}
}

func TestSessionStoreBoundedAndExpires(t *testing.T) {
	s := NewSessionStore(2)
	s.Put("a", SessionEntry{Selected: "x"})
	s.Put("b", SessionEntry{Selected: "y"})
	s.Put("c", SessionEntry{Selected: "z"})
	if _, ok := s.Get("a"); ok {
		t.Fatal("a must be evicted by the bounded store")
	}
	if s.Len() != 2 {
		t.Fatalf("len = %d, want 2", s.Len())
	}
	s.Put("d", SessionEntry{Selected: "q", ExpiresAt: time.Now().Add(-time.Second)})
	if _, ok := s.Get("d"); ok {
		t.Fatal("expired entry must not be returned")
	}
}

func TestPostCheckDecisionEscalates(t *testing.T) {
	set := NewCandidateSet("set", []Candidate{
		{ID: "cheap", Kind: CandidateModel, Name: "cheap", Tier: "cheap", Available: true, Verified: true, Cost: 1},
		{ID: "strong", Kind: CandidateModel, Name: "strong", Tier: "strong", Available: true, Verified: true, Cost: 5},
	})
	policy := runtimeTestPolicy()
	policy.PostCheck = "score"
	policy.EscalateTier = "strong"
	d := RouterDecision{Status: RouterSelected, Selected: "cheap",
		Candidates: []string{"cheap", "strong"}, Reason: "selected"}

	got := PostCheckDecision(policy, set, d, RouterPostCheckSignal{LowQuality: true})
	if !got.Escalated || got.NextCandidate != "strong" || got.Outcome != "low_quality" {
		t.Fatalf("low quality must escalate to strong: %+v", got)
	}
	if clean := PostCheckDecision(policy, set, d, RouterPostCheckSignal{}); clean.Escalated {
		t.Fatalf("a clean response must not escalate: %+v", clean)
	}
	policy.PostCheck = "tool_verify"
	if got := PostCheckDecision(policy, set, d, RouterPostCheckSignal{LowQuality: true}); got.Escalated {
		t.Fatalf("tool_verify must ignore low quality: %+v", got)
	}
	if got := PostCheckDecision(policy, set, d, RouterPostCheckSignal{ToolError: true}); !got.Escalated {
		t.Fatalf("tool_verify must escalate a tool error: %+v", got)
	}
	policy.PostCheck = "none"
	if got := PostCheckDecision(policy, set, d, RouterPostCheckSignal{ToolError: true}); got.Escalated || got.Outcome != "" {
		t.Fatalf("post_check none must leave the decision alone: %+v", got)
	}
}

func TestReplayRouterDecisionDeterministic(t *testing.T) {
	set := runtimeTestSet(3)
	policy := runtimeTestPolicy()
	scores := map[string]float64{"a": 0.2, "b": 0.9, "c": 0.4}
	first, err := ReplayRouterDecision(set, policy, scores)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := ReplayRouterDecision(set, policy, scores)
	if first.Selected != "b" || first.Selected != second.Selected {
		t.Fatalf("replay = %+v then %+v, want b both times", first, second)
	}
}
