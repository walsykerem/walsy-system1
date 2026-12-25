package app

import (
	"encoding/json"
	"testing"
	"time"
)

func TestR15StateSkeletonRoundTripPermissionsSignalsOverride(t *testing.T) {
	env := stateEnvelope{
		State: "x", Method: "tools/call", Scope: "tenant-a", ScopeHash: "scope-digest",
		Permissions: []string{"mcp:read_file"},
		Signals:     &ContentSignals{PII: true},
		Override:    &requestOverride{Tenant: "t1", Region: "eu"},
	}
	so, err := soStateFromEnvelope(env)
	if err != nil {
		t.Fatal(err)
	}
	var skel StateSkeleton
	if err := json.Unmarshal([]byte(so), &skel); err != nil {
		t.Fatal(err)
	}
	if len(skel.Permissions) != 1 || skel.Permissions[0] != "mcp:read_file" ||
		skel.Signals == nil || !skel.Signals.PII ||
		skel.Scope != "tenant-a" || skel.ScopeHash != "scope-digest" ||
		skel.Override == nil || skel.Override.Tenant != "t1" || skel.Override.Region != "eu" {
		t.Fatalf("skeleton lost V2 inputs: %+v", skel)
	}
	var back stateEnvelope
	if err := json.Unmarshal([]byte(so), &back); err != nil {
		t.Fatal(err)
	}
	got, want := setForEnvelope(back).IDs(), setForEnvelope(env).IDs()
	if len(got) != len(want) {
		t.Fatalf("set ids = %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("set ids = %v, want %v", got, want)
		}
	}
}

func TestR15NoDecisionNotCached(t *testing.T) {
	resetRouterForTest(t)
	policy := DefaultRouterPolicy()
	policy.CacheTTLSeconds = 60
	set := NewCandidateSet("snap", []Candidate{{
		ID: "m1", Kind: CandidateModel, Name: "one", Provider: "prov", Model: "m1",
		Available: true, Verified: true, Risk: "low",
	}})
	env := stateEnvelope{State: "timeout", Method: "tools/call"}

	calls := 0
	askTimeout := func(string, soQuestion) soDecision {
		calls++
		return soDecision{TimedOut: true}
	}
	for i := 0; i < 2; i++ {
		r, ok := routeV2(env.State, env, set, policy, askTimeout)
		if !ok || r.Router == nil || r.Router.Status != RouterNoDecision {
			t.Fatalf("call %d: routeV2 = %+v ok=%v", i, r, ok)
		}
	}
	if calls != 2 {
		t.Fatalf("no-decision SO calls = %d, want 2", calls)
	}

	env.State = "local"
	calls = 0
	askLocal := func(string, soQuestion) soDecision {
		calls++
		return soDecision{Reason: "malformed_response"}
	}
	for i := 0; i < 2; i++ {
		r, ok := routeV2(env.State, env, set, policy, askLocal)
		if !ok || r.Router == nil || r.Router.Stage != "local" {
			t.Fatalf("local call %d: routeV2 = %+v ok=%v", i, r, ok)
		}
	}
	if calls != 2 {
		t.Fatalf("local-stage SO calls = %d, want 2", calls)
	}
}

func TestR15SessionStoreExpiryAndReplace(t *testing.T) {
	s := NewSessionStore(8)
	s.Put("a", SessionEntry{Selected: "first", ExpiresAt: time.Now().Add(time.Hour)})
	s.Put("a", SessionEntry{Selected: "second", ExpiresAt: time.Now().Add(time.Hour)})
	s.Put("b", SessionEntry{Selected: "b", ExpiresAt: time.Now().Add(time.Hour)})
	if len(s.order) != 2 {
		t.Fatalf("order len = %d, want 2 (%v)", len(s.order), s.order)
	}
	if e, ok := s.Get("a"); !ok || e.Selected != "second" {
		t.Fatalf("Get(a) = %+v ok=%v, want second", e, ok)
	}
	s.Put("a", SessionEntry{Selected: "expired", ExpiresAt: time.Now().Add(-time.Second)})
	if _, ok := s.Get("a"); ok {
		t.Fatal("expired entry returned")
	}
	if len(s.order) != 1 {
		t.Fatalf("order len after expiry = %d, want 1 (%v)", len(s.order), s.order)
	}
}

func TestR15FirstMCPServerDeterministic(t *testing.T) {
	servers := map[string]MCPPolicy{
		"zeta":  {AllowedTools: []string{"read_file"}},
		"alpha": {AllowedTools: []string{"read_file"}},
	}
	for i := 0; i < 20; i++ {
		if got := firstMCPServerForTool(servers, "read_file"); got != "alpha" {
			t.Fatalf("call %d: server = %q, want alpha", i, got)
		}
	}
}

func TestR15SnapshotHashOriginalState(t *testing.T) {
	resetRouterForTest(t)
	policy := DefaultRouterPolicy()
	original := "original request state"
	items := []Candidate{
		{ID: "m1", Kind: CandidateModel, Name: "one", Provider: "prov", Model: "m1", Available: true, Verified: true, Risk: "low"},
		{ID: "m2", Kind: CandidateModel, Name: "two", Provider: "prov", Model: "m2", Available: true, Verified: true, Risk: "low"},
	}
	set := NewCandidateSet("snap", items)
	ask := func(string, soQuestion) soDecision { return soDecision{Choice: "m1", Conf: 0.9} }
	env1 := stateEnvelope{State: original, Method: "tools/call", Signals: &ContentSignals{PII: true}}
	env2 := stateEnvelope{State: original, Method: "tools/call", Permissions: []string{"mcp:read_file"}}
	d1 := routeV2Select(original, env1, set, policy, ask)
	d2 := routeV2Select(original, env2, set, policy, ask)
	if d1.SnapshotHash == "" || d1.SnapshotHash != d2.SnapshotHash {
		t.Fatalf("snapshot hashes differ: %q vs %q", d1.SnapshotHash, d2.SnapshotHash)
	}
	if d1.SnapshotHash != set.SnapshotHash {
		t.Fatalf("snapshot hash = %q, want original %q", d1.SnapshotHash, set.SnapshotHash)
	}
}
