package app

import (
	"errors"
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

func TestRouteWithSessionAppliesTrustedScope(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("WALSY_ROUTER_V2", "on")
	routerReset()
	t.Cleanup(routerReset)
	path, err := RouterScopeConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := `{"version":1,"scopes":{"work":{"desired":{"max_input_bytes":1}}}}`
	if err := os.WriteFile(path, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	state := `{"state":"classify ` + strings.Repeat("x", 100) + `","item":"intake.intent","method":"tools/call","phase":"before-tool","need_label":true,"no_scratch":true,"safe":true,"reversible":true,"opt_in":true,"authority":true,"calibrated":true}`
	r := routeWithSession(state, nil, "", "work")
	if r.Router == nil || r.Router.Reason != routerReasonInputCap {
		t.Fatalf("trusted scope not applied: reason=%q router=%+v", r.Reason, r.Router)
	}
}

func TestSessionIdentityPinsKeyRefScope(t *testing.T) {
	d := newDecisionBridge()
	ident, pinned, fresh := d.sessionIdentityForRequest("sid", "work")
	if !pinned || !fresh || ident.scope != "work" {
		t.Fatalf("first identity = %+v pinned=%v fresh=%v, want scope work", ident, pinned, fresh)
	}
	if !d.commitSessionIdentity("sid", ident) {
		t.Fatal("commitSessionIdentity refused fresh session")
	}
	ident2, pinned2, fresh2 := d.sessionIdentityForRequest("sid", "home")
	if !pinned2 || fresh2 || ident2.scope != "work" {
		t.Fatalf("second identity = %+v pinned=%v fresh=%v, want pinned work", ident2, pinned2, fresh2)
	}
}

func TestRouterLocalMeterWindowRollsOffBurst(t *testing.T) {
	now := time.Unix(1000, 0)
	m := &RouterLocalMeter{entries: make(map[string]routerMeterEntry), clock: func() time.Time { return now }}
	m.Observe("work", 100, true, false)
	snap := m.Snapshot("work")
	if snap.Requests != 1 || snap.Tokens != 100 || snap.Denials != 1 {
		t.Fatalf("snapshot = %+v, want 1 request, 100 tokens, 1 denial", snap)
	}
	idle := EnvelopeScore("short", "work", nil, RouterQuota{TPM: 100})
	before := EnvelopeScore("short", "work", m, RouterQuota{TPM: 100})
	if before >= idle {
		t.Fatalf("burst score = %v, idle = %v; want burst below idle", before, idle)
	}
	now = now.Add(routerMeterWindow)
	after := EnvelopeScore("short", "work", m, RouterQuota{TPM: 100})
	if after != idle || m.Snapshot("work") != (RouterMeterSnapshot{}) || len(m.entries) != 0 {
		t.Fatalf("after window: score=%v idle=%v snap=%+v entries=%d", after, idle, m.Snapshot("work"), len(m.entries))
	}
}

func TestRouterScopeConfigMissingAndEmptyFailClosed(t *testing.T) {
	t.Setenv("WALSY_ROUTER_V2", "on")
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, stateDirName, "router-v2-scopes.json")
	if _, err := LoadRouterScopeConfig(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing config err = %v, want os.ErrNotExist", err)
	}
	set := NewCandidateSet("s", []Candidate{{ID: "c", Kind: CandidateModel, Available: true, Verified: true, Risk: "low"}})
	env := stateEnvelope{Scope: "public", State: "x"}
	if r, ok := routeV2Guarded("x", env, set, DefaultRouterPolicy(), nil); !ok || r.Router == nil || r.Router.Reason != routerReasonScopeConfig {
		t.Fatalf("missing scope config did not fail closed: ok=%v router=%+v", ok, r.Router)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRouterScopeConfig(path); err == nil || err.Error() != "scope config: empty" {
		t.Fatalf("empty config err = %v", err)
	}
	if r, ok := routeV2Guarded("x", env, set, DefaultRouterPolicy(), nil); !ok || r.Router == nil || r.Router.Reason != routerReasonScopeConfig {
		t.Fatalf("empty scope config did not fail closed: ok=%v router=%+v", ok, r.Router)
	}
}

func TestRouterV2SkippedAndShadowDoNotConsumeQuota(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, stateDirName, "router-v2-scopes.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"version":1,"scopes":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	old := routerAdmission
	routerAdmission = NewRouterAdmission()
	t.Cleanup(func() { routerAdmission = old })
	set := NewCandidateSet("s", []Candidate{{ID: "c", Kind: CandidateModel, Available: true, Verified: true, Risk: "low"}})
	env := stateEnvelope{Scope: "public", State: "x"}
	if _, ok := routeV2Guarded("x", env, CandidateSet{}, DefaultRouterPolicy(), nil); ok {
		t.Fatal("empty candidate set handled")
	}
	if len(routerAdmission.meter.poolEvents) != 0 || len(routerAdmission.meter.scopeEvents["public"]) != 0 {
		t.Fatalf("empty set consumed quota: pool=%d scope=%d", len(routerAdmission.meter.poolEvents), len(routerAdmission.meter.scopeEvents["public"]))
	}
	off := DefaultRouterPolicy()
	off.Rollout.Mode = "off"
	if _, ok := routeV2Guarded("x", env, set, off, nil); ok {
		t.Fatal("rollout off handled")
	}
	if len(routerAdmission.meter.poolEvents) != 0 {
		t.Fatalf("rollout off consumed quota: pool=%d", len(routerAdmission.meter.poolEvents))
	}
	shadow := DefaultRouterPolicy()
	shadow.Rollout.Mode = "shadow"
	ask := func(string, soQuestion) soDecision { return soDecision{Choice: "c"} }
	if _, ok := routeV2Guarded("x", env, set, shadow, ask); ok {
		t.Fatal("shadow handled")
	}
	if len(routerAdmission.meter.poolEvents) != 0 || len(routerAdmission.meter.scopeEvents["public"]) != 0 {
		t.Fatalf("shadow consumed quota: pool=%d scope=%d", len(routerAdmission.meter.poolEvents), len(routerAdmission.meter.scopeEvents["public"]))
	}
}

func TestRouterAdmissionShortWindowKeepsSharedLongEvents(t *testing.T) {
	a := NewRouterAdmission()
	now := time.Unix(1000, 0)
	lease, reason := a.Admit("short", "", 0, RouterQuota{PublicRPM: 1, WindowSeconds: 1}, now)
	if lease == nil || reason != "" {
		t.Fatalf("short admit lease=%v reason=%q", lease, reason)
	}
	lease.Release()
	lease, reason = a.Admit("long", "", 0, RouterQuota{PublicRPM: 1, WindowSeconds: 60}, now.Add(2*time.Second))
	if lease != nil || reason != "public_rpm" {
		t.Fatalf("long admit lease=%v reason=%q, want public_rpm", lease, reason)
	}
	if len(a.meter.poolEvents) != 1 || len(a.meter.scopeEvents["long"]) != 0 {
		t.Fatalf("events pool=%d long=%d, want 1,0", len(a.meter.poolEvents), len(a.meter.scopeEvents["long"]))
	}
}

func TestRouterAdmissionLongWindowDoesNotBlockShortWindow(t *testing.T) {
	a := NewRouterAdmission()
	now := time.Unix(1000, 0)
	lease, reason := a.Admit("long", "", 0, RouterQuota{PublicRPM: 1, WindowSeconds: 60}, now)
	if lease == nil || reason != "" {
		t.Fatalf("long admit lease=%v reason=%q", lease, reason)
	}
	lease.Release()
	lease, reason = a.Admit("short", "", 0, RouterQuota{PublicRPM: 1, WindowSeconds: 1}, now.Add(2*time.Second))
	if lease == nil || reason != "" {
		t.Fatalf("short admit lease=%v reason=%q", lease, reason)
	}
	lease.Release()
	if len(a.meter.poolEvents) != 2 {
		t.Fatalf("poolEvents = %d, want 2", len(a.meter.poolEvents))
	}
}

func TestRouterScopeConfigNormalizesScopeKeys(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_ROUTER_V2", "on")
	path := filepath.Join(t.TempDir(), "router-v2-scopes.json")
	saved, err := SaveRouterScopeConfig(path, RouterScopeConfigFile{Scopes: map[string]RouterScopeConfig{
		"Work": {Desired: RouterScopeDesired{Quota: RouterQuota{RPM: 5}, PIIProfile: "minimize"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := saved.Scopes["Work"]; ok {
		t.Fatal("saved config kept raw scope key")
	}
	loaded, err := LoadRouterScopeConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := loaded.Scopes["Work"]; ok {
		t.Fatal("loaded config has raw scope key")
	}
	if _, ok := loaded.Scopes["work"]; !ok {
		t.Fatal("loaded config missing normalized scope key")
	}
	if got := loaded.ForScope("work").Desired.Quota.RPM; got != 5 {
		t.Fatalf("work rpm = %d, want 5", got)
	}
	if _, err := SaveRouterScopeConfig(path, RouterScopeConfigFile{Scopes: map[string]RouterScopeConfig{
		"Work":   {Desired: RouterScopeDesired{Quota: RouterQuota{RPM: 5}}},
		" work ": {Desired: RouterScopeDesired{Quota: RouterQuota{RPM: 6}}},
	}}); err == nil {
		t.Fatal("duplicate normalized scope keys accepted")
	}
}

func TestRouterScopeConfigRejectsUnknownFields(t *testing.T) {
	t.Setenv("WALSY_ROUTER_V2", "on")
	cases := []struct {
		name string
		body string
		want string
	}{
		{"top level scope", `{"version":1,"scope":{}}`, `scope config: json: unknown field "scope"`},
		{"nested rpm_limit", `{"version":1,"scopes":{"work":{"desired":{"quota":{"rpm_limit":5}}}}}`, `scope config: json: unknown field "rpm_limit"`},
		{"trailing data", `{"version":1} {}`, `scope config: trailing data`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			path := filepath.Join(home, stateDirName, "router-v2-scopes.json")
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadRouterScopeConfig(path); err == nil || err.Error() != tc.want {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if tc.name == "nested rpm_limit" {
				set := NewCandidateSet("s", []Candidate{{ID: "c", Kind: CandidateModel, Available: true, Verified: true, Risk: "low"}})
				env := stateEnvelope{Scope: "work", State: "x"}
				r, ok := routeV2Guarded("x", env, set, DefaultRouterPolicy(), nil)
				if !ok || r.Router == nil || r.Router.Reason != routerReasonScopeConfig {
					t.Fatalf("unknown field config did not fail closed: ok=%v router=%+v", ok, r.Router)
				}
			}
		})
	}
}
