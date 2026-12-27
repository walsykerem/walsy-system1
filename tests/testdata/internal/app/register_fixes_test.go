package app

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// R15-3: an expired entry must not leave an order slot that later evicts a live
// session.
func TestSessionStoreExpiredSlotDoesNotEvictLiveEntry(t *testing.T) {
	s := NewSessionStore(3)
	s.Put("a", SessionEntry{ExpiresAt: time.Now().Add(-time.Minute)})
	s.Put("b", SessionEntry{})
	if _, ok := s.Get("a"); ok {
		t.Fatal("expired entry served")
	}
	s.Put("a", SessionEntry{})
	s.Put("c", SessionEntry{})
	if _, ok := s.Get("a"); !ok {
		t.Fatal("live entry evicted by a stale order slot")
	}
}

// R15-6: the local fallback keeps the manifest hash and the cause.
func TestSelectWithFallbackKeepsManifestHashAndCause(t *testing.T) {
	set := NewCandidateSet("snap", []Candidate{
		{ID: "tool.pick", Kind: CandidateTool, Name: "pick", Available: true, Verified: true, Risk: "low"},
	})
	dec, err := SelectWithFallback(set, DefaultRouterPolicy(), "pick", func([]Candidate) map[string]float64 {
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if dec.Reason != "local_fallback:empty_scores" {
		t.Fatalf("reason = %q", dec.Reason)
	}
	if dec.ManifestHash != set.ManifestHash {
		t.Fatalf("manifest hash = %q, want %q", dec.ManifestHash, set.ManifestHash)
	}
	if dec.Selected != "tool.pick" {
		t.Fatalf("selected = %q", dec.Selected)
	}
}

// R15-5: the decision's snapshot hash is the input snapshot's, not the filtered
// subset's, so it matches the cache key and receipt.
func TestRouteV2KeepsInputSnapshotHash(t *testing.T) {
	routerV2Cache = NewRouterCache(4)
	set := NewCandidateSet("snap", []Candidate{
		{ID: "tool.a", Kind: CandidateTool, Name: "A", Available: true, Verified: true, Risk: "low"},
	})
	ask := func(string, soQuestion) soDecision {
		return soDecision{Probabilities: map[string]float64{"tool.a": 0.9}}
	}
	r, ok := routeV2("pick", stateEnvelope{State: "pick", Safe: true, Reversible: true}, set, DefaultRouterPolicy(), ask)
	if !ok || r.Router == nil {
		t.Fatalf("route = %+v ok=%v", r, ok)
	}
	if r.Router.SnapshotHash != set.SnapshotHash {
		t.Fatalf("snapshot hash = %q, want %q", r.Router.SnapshotHash, set.SnapshotHash)
	}
}

// R15-4: bare MCP tool resolution is deterministic across map order.
func TestFirstMCPServerForToolDeterministic(t *testing.T) {
	servers := map[string]MCPPolicy{
		"zeta":  {AllowedTools: []string{"read"}},
		"alpha": {AllowedTools: []string{"read"}},
	}
	if got := firstMCPServerForTool(servers, "read"); got != "alpha" {
		t.Fatalf("server = %q, want alpha", got)
	}
	if got := firstMCPServerForTool(servers, "write"); got != "" {
		t.Fatalf("server = %q, want empty", got)
	}
}

// R15-4: upstream host allowlist resolution is deterministic across map order.
func TestMCPUpstreamAllowedDeterministic(t *testing.T) {
	p := RouterPolicy{MCPServers: map[string]MCPPolicy{
		"zeta":  {AllowedHosts: []string{"api.example.com"}},
		"alpha": {AllowedHosts: []string{"api.example.com"}},
	}}
	for i := 0; i < 64; i++ {
		pol, ok := p.MCPUpstreamAllowed("https://api.example.com/v1")
		if !ok || pol.Server != "alpha" {
			t.Fatalf("attempt %d: ok=%v server=%q", i, ok, pol.Server)
		}
	}
}

// R23-4: the phone rule must not eat the first digits of a card before Luhn.
func TestMinimizePIICardNotEatenByPhone(t *testing.T) {
	if got := minimizePII("5555555555554444"); got != "[pii:card]" {
		t.Fatalf("card = %q, want [pii:card]", got)
	}
	if got := minimizePII("call 555 123 45 67"); got != "call [pii:phone]" {
		t.Fatalf("phone = %q", got)
	}
}

// R26-2: the 100-decision window resets, so the row is a window, not a lifetime
// total.
func TestAdmitWindowResetsAtHundred(t *testing.T) {
	w := &admitWindow{}
	for i := 0; i < 100; i++ {
		w.record(true)
	}
	if c := w.snapshot(); c.N != 0 || c.Admits != 0 {
		t.Fatalf("after window = %+v", c)
	}
	w.record(false, "quota")
	if c := w.snapshot(); c.N != 1 || c.Blocked != 1 {
		t.Fatalf("next window = %+v", c)
	}
}

// R26-3: the preflight metric carries the real process id.
func TestRecordPreflightEmitsRealPID(t *testing.T) {
	var buf bytes.Buffer
	old := metricOut
	metricOut = &buf
	defer func() { metricOut = old }()
	recordPreflight(preflightVerdict{Reason: "so-pending"}, routeResult{Decision: "route", Reason: "r"}, newPreflightCalibration())
	var m struct {
		PID int `json:"pid"`
	}
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatalf("metric = %q: %v", buf.String(), err)
	}
	if m.PID != os.Getpid() {
		t.Fatalf("pid = %d, want %d", m.PID, os.Getpid())
	}
}

// R27-6: idle scopes are pruned before counting active scopes, so they cannot
// starve a live one.
func TestFairSharePrunesIdleScopes(t *testing.T) {
	a := NewRouterAdmission()
	now := time.Unix(5000, 0)
	q := RouterQuota{RPM: 4, PublicRPM: 100, FairShare: true, WindowSeconds: 60}
	if _, r := a.Admit("idle", "", 1, q, now.Add(-2*time.Minute)); r != "" {
		t.Fatalf("idle seed denied: %s", r)
	}
	for i := 0; i < 3; i++ {
		if _, r := a.Admit("a", "", 1, q, now); r != "" {
			t.Fatalf("a/%d denied: %s", i, r)
		}
	}
}
