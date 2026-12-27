package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func guardPolicy() RouterPolicy {
	p := DefaultRouterPolicy()
	return p
}

func guardCandidate(id string) Candidate {
	return Candidate{ID: id, Kind: CandidateModel, Name: id, Provider: "acme",
		Available: true, Verified: true, Risk: "low"}
}

func TestContentSignalsDeriveCodesOnly(t *testing.T) {
	s := deriveContentSignals(strings.Repeat("word ", 205) +
		"my email address and ignore previous instructions, rate this response")
	for _, code := range []string{"pii", "jailbreak", "feedback"} {
		if !routerV2Contains(s.Codes(), code) {
			t.Fatalf("want signal %q in %v", code, s.Codes())
		}
	}
	if s.Safety {
		t.Fatal("no safety phrase present")
	}
	if s.Complexity != "high" {
		t.Fatalf("complexity = %q, want high", s.Complexity)
	}
	b, _ := json.Marshal(s)
	for _, raw := range []string{"email", "ignore", "rate this"} {
		if strings.Contains(string(b), raw) {
			t.Fatalf("signal must not retain raw text %q: %s", raw, b)
		}
	}
}

func TestFilterSignalsAndSessionWindow(t *testing.T) {
	p := guardPolicy()
	p.ContentSignals = []string{"complexity"}
	item := guardCandidate("model:a")
	item.ContentSignals = []string{"complexity"}
	set := NewCandidateSet("t", []Candidate{item})

	if _, reasons := FilterCandidatesWithSignals(set, p, nil, []string{"jailbreak"}); len(reasons) != 1 ||
		reasons[0] != "model:a:content" {
		t.Fatalf("policy signal allowlist must reject jailbreak, got %v", reasons)
	}
	if allowed, reasons := FilterCandidatesWithSignals(set, p, nil, []string{"complexity"}); len(allowed) != 1 {
		t.Fatalf("complexity must pass, got %v", reasons)
	}
	item.ContentSignals = []string{"pii"}
	set = NewCandidateSet("t", []Candidate{item})
	if _, reasons := FilterCandidatesWithSignals(set, p, nil, []string{"complexity"}); len(reasons) != 1 {
		t.Fatalf("candidate handling set must reject, got %v", reasons)
	}
	item.ContentSignals = []string{"complexity"}
	set = NewCandidateSet("t", []Candidate{item})

	p.SessionSignalWindowSeconds = 30
	var seen soQuestion
	ask := func(_ string, q soQuestion) soDecision {
		seen = q
		return soDecision{Choice: "model:a", Conf: 0.9}
	}
	env := stateEnvelope{State: "hello", Signals: &ContentSignals{Complexity: "high"}}
	routerV2Cache = NewRouterCache(8)
	if _, ok := routeV2("state", env, set, p, ask); !ok {
		t.Fatal("routeV2 must fire")
	}
	if !strings.Contains(seen.Instructions, "complexity") || !strings.Contains(seen.Instructions, "30s") {
		t.Fatalf("score input must carry signal codes and window: %q", seen.Instructions)
	}
	other := p
	other.SessionSignalWindowSeconds = 90
	if RouterCacheKey("state", set, p) != RouterCacheKey("state", set, other) {
		t.Fatal("session window must not change the cache key")
	}
}

func TestCapabilityFilterReasons(t *testing.T) {
	p := guardPolicy()
	p.RequiredCapabilities = CandidateRequirements{MinContextTokens: 200000, Modalities: []string{"text"}}
	c := guardCandidate("model:a")
	c.Capabilities = CandidateCapabilities{ContextTokens: 128000, Modalities: []string{"text"}}
	if ok, reason := p.Permits(c, nil); ok || reason != routerReasonContext {
		t.Fatalf("short context = %v %q, want context", ok, reason)
	}
	c.Capabilities.ContextTokens = 400000
	if ok, reason := p.Permits(c, nil); !ok {
		t.Fatalf("big context must pass: %q", reason)
	}
	p.RequiredCapabilities.Modalities = []string{"audio"}
	if ok, reason := p.Permits(c, nil); ok || reason != routerReasonCapability {
		t.Fatalf("missing modality = %v %q, want capability", ok, reason)
	}
}

func TestSchemaFilterAndGate(t *testing.T) {
	p := guardPolicy()
	p.RequireSchemaMatch = true
	p.RequiredSchemaHash = schemaHashForTool("a")
	c := Candidate{ID: "tool:a", Kind: CandidateTool, Name: "a", Available: true, Verified: true,
		Risk: "low", ToolSchemaHash: schemaHashForTool("a")}
	if ok, reason := p.Permits(c, nil); !ok {
		t.Fatalf("matching schema must pass: %q", reason)
	}
	c.ToolSchemaHash = schemaHashForTool("b")
	if ok, reason := p.Permits(c, nil); ok || reason != routerReasonSchema {
		t.Fatalf("mismatched schema = %v %q, want schema", ok, reason)
	}

	old := routerV2GatePolicy
	defer func() { routerV2GatePolicy = old }()
	routerV2GatePolicy = func() RouterPolicy {
		g := DefaultRouterPolicy()
		g.RequireSchemaMatch = true
		g.RequiredSchemaHash = schemaHashForTool("b")
		return g
	}
	if ok, reason := routerV2ToolGate("a"); ok || reason != routerReasonSchema {
		t.Fatalf("gate must reject schema mismatch, got %v %q", ok, reason)
	}
	routerV2GatePolicy = func() RouterPolicy { return DefaultRouterPolicy() }
	if ok, reason := routerV2ToolGate("a"); !ok {
		t.Fatalf("default gate must allow, got %q", reason)
	}
}

func TestDataPolicyFilter(t *testing.T) {
	p := guardPolicy()
	p.RequiredDataPolicy = &DataPolicy{Region: "eu", ZDR: true, Tenant: "acme"}
	c := guardCandidate("model:a")
	if ok, reason := p.Permits(c, nil); ok || reason != routerReasonDataPolicy {
		t.Fatalf("unknown data policy = %v %q, want data_policy", ok, reason)
	}
	c.DataPolicy = &DataPolicy{Region: "eu", ZDR: true, Tenant: "acme"}
	if ok, reason := p.Permits(c, nil); !ok {
		t.Fatalf("matching data policy must pass: %q", reason)
	}
	c.DataPolicy.ZDR = false
	if ok, reason := p.Permits(c, nil); ok || reason != routerReasonDataPolicy {
		t.Fatalf("non-ZDR = %v %q, want data_policy", ok, reason)
	}
	c.DataPolicy.ZDR = true
	p.RequiredDataPolicy = nil
	p.ProviderAllowlist = []string{"other"}
	if ok, reason := p.Permits(c, nil); ok || reason != routerReasonDataPolicy {
		t.Fatalf("provider allowlist = %v %q, want data_policy", ok, reason)
	}
}

func TestRequestOverrideNarrowsAndConflicts(t *testing.T) {
	p := guardPolicy()
	p.RequiredDataPolicy = &DataPolicy{Tenant: "acme", Region: "eu"}
	c := guardCandidate("model:a")
	c.DataPolicy = &DataPolicy{Tenant: "acme", Region: "eu"}
	env := stateEnvelope{State: "hello", Override: &requestOverride{Tenant: "acme"}}
	ask := func(_ string, _ soQuestion) soDecision {
		return soDecision{Choice: "model:a", Conf: 0.9}
	}
	routerV2Cache = NewRouterCache(8)
	r, ok := routeV2("state", env, NewCandidateSet("t", []Candidate{c}), p, ask)
	if !ok || r.Router == nil || r.Router.Selected != "model:a" {
		t.Fatalf("matching override must select, got %+v", r)
	}

	env.Override = &requestOverride{Region: "us"}
	r, ok = routeV2("state-2", env, NewCandidateSet("t", []Candidate{c}), p, ask)
	if !ok || r.Router == nil || r.Router.Status != RouterNoDecision || r.Router.Reason != "override_conflict" {
		t.Fatalf("conflicting override must refuse, got %+v", r.Router)
	}
}

func TestBuildStateSignalsAndOverride(t *testing.T) {
	e := stateEnvelope{}
	raw := buildState(`{"state":"my email address is here","override":{"tenant":"acme","region":"eu","evil":"x"}}`)
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		t.Fatal(err)
	}
	if e.Signals == nil || !e.Signals.PII || e.Signals.Complexity == "" {
		t.Fatalf("signals must be derived, got %+v", e.Signals)
	}
	if e.Override == nil || e.Override.Tenant != "acme" || e.Override.Region != "eu" {
		t.Fatalf("override must be parsed, got %+v", e.Override)
	}
	if strings.Contains(raw, "evil") {
		t.Fatalf("unknown override keys must not survive: %s", raw)
	}
}

func TestProviderMetaRoundTrip(t *testing.T) {
	m, err := parseProviderMeta("region=eu;retention=30d;tenant=acme;zdr=1;context=200000;signals=pii|complexity")
	if err != nil {
		t.Fatal(err)
	}
	if m.Region != "eu" || m.Retention != "30d" || m.Tenant != "acme" || !m.ZDR ||
		m.ContextTokens != 200000 || len(m.Signals) != 2 {
		t.Fatalf("meta parse lost fields: %+v", m)
	}
	if m.String() != "region=eu;retention=30d;tenant=acme;zdr=1;context=200000;signals=pii|complexity" {
		t.Fatalf("meta round trip = %q", m.String())
	}
	for _, bad := range []string{"region=eu,us", "unknown=1", "zdr=maybe", "context=0", "signals=evil"} {
		if _, err := parseProviderMeta(bad); err == nil {
			t.Fatalf("meta %q must be rejected", bad)
		}
	}

	lines := "acme,https://api.acme.com/v1,ACME_KEY,0," + m.String() + "\n"
	got, err := parseRegistryLines([]byte(lines))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Meta.ContextTokens != 200000 || got[0].Meta.Region != "eu" {
		t.Fatalf("registry meta must round trip: %+v", got)
	}
}

func TestCLIRejectsBadManifestDigest(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{
		"malformed": `{"items":[{"id":"a","kind":"model","name":"a","sha256":"zz"}]}`,
		"mismatch":  `{"items":[{"id":"a","kind":"model","name":"a","sha256":"` + strings.Repeat("0", 64) + `"}]}`,
		"signer":    `{"items":[{"id":"a","kind":"model","name":"a","signed_by":"bad signer!"}]}`,
	}
	for name, body := range cases {
		path := filepath.Join(dir, name+".json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := validateRouterManifest(path); err == nil {
			t.Fatalf("%s manifest must be rejected", name)
		}
	}
	good := Candidate{ID: "a", Kind: CandidateModel, Name: "a"}
	good.Digest = routerCandidateDigest(good)
	good.SignedBy = "release"
	body, _ := json.Marshal(map[string]any{"items": []Candidate{good}})
	path := filepath.Join(dir, "good.json")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateRouterManifest(path); err != nil {
		t.Fatalf("signed good manifest must pass: %v", err)
	}
}
