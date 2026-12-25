package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRouterCandidateEffectCostDeadline(t *testing.T) {
	p := DefaultRouterPolicy()
	p.AllowedEffectScopes = []string{"read", "write"}
	p.MaxCostMicros = 100
	p.MaxDeadlineMS = 500
	base := Candidate{ID: "c", Risk: "low", Available: true, Verified: true}
	if err := ValidateRouterPolicy(p); err != nil {
		t.Fatalf("valid policy rejected: %v", err)
	}
	if ok, _ := p.Permits(base, nil); !ok {
		t.Fatal("empty effect scope should mean read")
	}
	spend := base
	spend.EffectScope = "spend"
	if ok, reason := p.Permits(spend, nil); ok || reason != routerReasonEffectScope {
		t.Fatalf("spend = %v,%q", ok, reason)
	}
	cost := base
	cost.CostMicros = 101
	if ok, reason := p.Permits(cost, nil); ok || reason != routerReasonCost {
		t.Fatalf("cost = %v,%q", ok, reason)
	}
	dead := base
	dead.DeadlineMS = 501
	if ok, reason := p.Permits(dead, nil); ok || reason != routerReasonDeadline {
		t.Fatalf("deadline = %v,%q", ok, reason)
	}
	p.MaxCostMicros = -1
	if err := ValidateRouterPolicy(p); err == nil {
		t.Fatal("negative cost accepted")
	}
}

func TestRouterEnvelopeScore(t *testing.T) {
	m := NewRouterLocalMeter()
	q := RouterQuota{TPM: 1000}
	small := EnvelopeScore("short", "a", m, q)
	large := EnvelopeScore(strings.Repeat("x", 6000), "a", m, q)
	if small < large {
		t.Fatalf("small %v < large %v", small, large)
	}
	for i := 0; i < 20; i++ {
		m.Observe("a", 10, true, false)
	}
	denied := EnvelopeScore("short", "a", m, q)
	if denied >= small {
		t.Fatalf("denials did not lower score: %v >= %v", denied, small)
	}
	if denied < 0 || small > 1 {
		t.Fatalf("score out of range: %v %v", denied, small)
	}
}

func TestRouterScopeConfigAtomicSaveAndRollback(t *testing.T) {
	t.Setenv("WALSY_ROUTER_V2", "on")
	path := filepath.Join(t.TempDir(), "router-v2-scopes.json")
	routerLocalMeter.Observe("a", 12, false, true)
	first, err := SaveRouterScopeConfig(path, RouterScopeConfigFile{Scopes: map[string]RouterScopeConfig{
		"a": {Desired: RouterScopeDesired{Quota: RouterQuota{RPM: 5}, PIIProfile: "minimize"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got := first.ForScope("a").Observed.Tokens; got != 12 {
		t.Fatalf("observed tokens = %d", got)
	}
	second, err := SaveRouterScopeConfig(path, RouterScopeConfigFile{Scopes: map[string]RouterScopeConfig{
		"a": {Desired: RouterScopeDesired{Quota: RouterQuota{RPM: 9}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if second.Generation <= first.Generation {
		t.Fatal("generation did not increase")
	}
	restored, err := RollbackRouterScopeConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := restored.ForScope("a").Desired.Quota.RPM; got != 5 {
		t.Fatalf("rollback rpm = %d, want 5", got)
	}
	loaded, err := LoadRouterScopeConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded.ForScope("a").Desired.Quota.RPM; got != 5 {
		t.Fatalf("restored file rpm = %d", got)
	}
	if restored.Generation <= second.Generation {
		t.Fatal("rollback generation not monotonic")
	}
	if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("backup survived rollback: %v", err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".router-scopes-") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
	if _, err := SaveRouterScopeConfig(path, RouterScopeConfigFile{Scopes: map[string]RouterScopeConfig{
		"../bad": {},
	}}); err == nil {
		t.Fatal("invalid scope accepted")
	}
}

func TestRouterScopeConfigErrorFailsClosed(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, stateDirName)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "router-v2-scopes.json"), []byte("{not json"), 0600); err != nil {
		t.Fatal(err)
	}
	set := NewCandidateSet("s", []Candidate{{ID: "c", Risk: "low", Available: true, Verified: true}})
	env := stateEnvelope{Scope: "public", State: "x"}
	if r, ok := routeV2Guarded(env.State, env, set, DefaultRouterPolicy(), nil); !ok || r.Router == nil || r.Router.Reason != routerReasonScopeConfig {
		t.Fatalf("malformed scope config did not fail closed: %+v", r.Router)
	}
}

func TestRouterGuardsInputCapQuotaAndTimeout(t *testing.T) {
	t.Setenv("WALSY_ROUTER_V2", "on")
	path, err := RouterScopeConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveRouterScopeConfig(path, RouterScopeConfigFile{Scopes: map[string]RouterScopeConfig{}}); err != nil {
		t.Fatal(err)
	}
	set := NewCandidateSet("s", []Candidate{{ID: "c", Risk: "low", Available: true, Verified: true}})
	env := stateEnvelope{Scope: "guard-test", State: strings.Repeat("x", 100)}
	p := DefaultRouterPolicy()
	p.MaxInputBytes = 10
	if r, ok := routeV2Guarded(env.State, env, set, p, nil); !ok || r.Router == nil || r.Router.Reason != routerReasonInputCap {
		t.Fatalf("input cap = %+v", r.Router)
	}
	p = DefaultRouterPolicy()
	p.MaxInputTokens = 1
	if r, ok := routeV2Guarded(strings.Repeat("x", 100), env, set, p, nil); !ok || r.Router.Reason != routerReasonInputCap {
		t.Fatalf("token cap = %+v", r.Router)
	}
	p = DefaultRouterPolicy()
	p.MinEnvelopeScore = 0.99
	if r, ok := routeV2Guarded(strings.Repeat("x", 4000), env, set, p, nil); !ok || r.Router.Reason != routerReasonEnvelope {
		t.Fatalf("envelope score = %+v", r.Router)
	}
	slow := func(string, soQuestion) soDecision {
		time.Sleep(80 * time.Millisecond)
		return soDecision{Choice: "c"}
	}
	start := time.Now()
	got := routerTimeoutAsk(slow, 10*time.Millisecond)("state", soQuestion{})
	if !got.TimedOut {
		t.Fatalf("timeout not marked: %+v", got)
	}
	if time.Since(start) > 70*time.Millisecond {
		t.Fatal("timeout did not bound the call")
	}
}
