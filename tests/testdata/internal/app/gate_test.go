package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// gateAuditHas reports whether HOME's routerAudit JSONL holds a gate row with
// the given reason and status, so a fail-open trace is named, not inferred.
func gateAuditHas(t *testing.T, home, reason, status string) bool {
	t.Helper()
	raw := w19ReadAudit(t, home)
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if line == "" {
			continue
		}
		var row map[string]string
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("audit row %q: %v", line, err)
		}
		if row["event"] == "gate" && row["reason"] == reason && row["status"] == status {
			return true
		}
	}
	return false
}

func TestAskSOFailurePassthrough(t *testing.T) {
	routerReset()
	t.Cleanup(routerReset)
	t.Setenv("EVREN_API_KEY", "test-key")
	orig := soEndpoint
	defer func() { soEndpoint = orig }()

	// HTTP 500 -> no decision, never an error surfaced to caller.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	soEndpoint = srv.URL
	if d := askSO("x"); d.Choice != "" || d.Conf != 0 {
		t.Fatalf("500 should be empty decision, got %+v", d)
	}
	srv.Close()

	// Low confidence -> degraded passthrough.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.79}}}`))
	}))
	soEndpoint = srv2.URL
	if d := askSO("x"); d.Choice != "yes" || d.Conf != 0.79 {
		t.Fatalf("parser keeps the below-cut label for the caller to steer, got %+v", d)
	}
	srv2.Close()

	// Out-of-range confidence (negative) -> empty decision, never admitted.
	srvNeg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":-0.5}}}`))
	}))
	soEndpoint = srvNeg.URL
	if d := askSO("x"); d.Choice != "" || d.Conf != 0 {
		t.Fatalf("negative confidence must be rejected, got %+v", d)
	}
	srvNeg.Close()

	// Timeout -> TimedOut set, still empty decision.
	origTO := soTimeout
	soTimeout = 20 * time.Millisecond
	defer func() { soTimeout = origTO }()
	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
	}))
	soEndpoint = srv3.URL
	if d := askSO("x"); !d.TimedOut || d.Choice != "" {
		t.Fatalf("timeout should be TimedOut+empty, got %+v", d)
	}
	srv3.Close()
}

// A case-variant answer must be stored under the criteria' canonical label:
// admits() and Action[] are exact-match lookups.
func TestAskSOQStoresCanonicalCriteriaLabel(t *testing.T) {
	routerReset()
	t.Cleanup(routerReset)
	orig := soEndpoint
	defer func() { soEndpoint = orig }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"DONE","confidence":0.9}}}`))
	}))
	defer srv.Close()
	soEndpoint = srv.URL

	q := soQuestion{Type: "choice", Instructions: "x", Criteria: map[string]string{
		"Done": "finished", "No": "not finished",
	}}
	if d := askSOQ("x", q); d.Choice != "Done" {
		t.Fatalf("choice = %q, want canonical criteria label Done", d.Choice)
	}
}

// TestAskSOStoredProviderKey proves the SO key comes from any registry provider
// whose base matches the SO endpoint, not only from one hard-coded env name.
func TestAskSOStoredProviderKey(t *testing.T) {
	routerReset()
	t.Cleanup(routerReset)
	const base = "https://local-so.example/v1/systemone"
	orig := soEndpoint
	soEndpoint = base
	defer func() { soEndpoint = orig }()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("EVREN_API_KEY", "")
	state := filepath.Join(home, ".walsy-system1")
	if err := os.MkdirAll(state, 0700); err != nil {
		t.Fatal(err)
	}
	writeProviders(t, state, "LOCAL-SO,"+base+",LOCAL_KEY\n", 0600)
	if err := saveKey("LOCAL-SO", "stored-key"); err != nil {
		t.Fatal(err)
	}

	cap := &headerCapture{body: `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`}
	setCaptureClient(t, cap)
	d := askSO("state")
	if d.Choice != "yes" || d.Conf < 0.95 {
		t.Fatalf("stored provider key not used: choice=%q conf=%v", d.Choice, d.Conf)
	}
	if got := cap.header.Get("x-api-key"); got != "stored-key" {
		t.Fatalf("stored provider x-api-key = %q, want stored-key", got)
	}
}

// headerCapture answers SO in-process so a non-loopback-shaped base needs no
// real network; only request headers are retained for assertions.
type headerCapture struct {
	header http.Header
	body   string
}

func (c *headerCapture) RoundTrip(req *http.Request) (*http.Response, error) {
	c.header = req.Header.Clone()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(c.body)),
		Request:    req,
	}, nil
}

func setCaptureClient(t *testing.T, c *headerCapture) {
	t.Helper()
	orig := soClient
	soClient = &http.Client{Transport: c}
	t.Cleanup(func() { soClient = orig })
}

// J1: a loopback judge gets no key; a non-loopback-shaped base still gets the
// exact same key, intercepted in-process.
func TestSOKeyOnlyForRemoteBase(t *testing.T) {
	const key = "j1-test-key"
	t.Setenv("EVREN_API_KEY", key)
	routerReset()
	t.Cleanup(routerReset)
	origEndpoint, origClient := soEndpoint, soClient
	t.Cleanup(func() { soEndpoint, soClient = origEndpoint, origClient })

	var localKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		localKey = r.Header.Get("x-api-key")
		_, _ = io.WriteString(w, `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`)
	}))
	defer srv.Close()
	soEndpoint = srv.URL
	if d := askSO("local judge"); d.Choice != "yes" {
		t.Fatalf("loopback choice=%q reason=%q", d.Choice, d.Reason)
	}
	if localKey != "" {
		t.Fatalf("loopback received x-api-key %q", localKey)
	}

	cap := &headerCapture{body: `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`}
	setCaptureClient(t, cap)
	soEndpoint = soEndpointDefaultBase
	if d := askSO("remote judge"); d.Choice != "yes" {
		t.Fatalf("remote choice=%q reason=%q", d.Choice, d.Reason)
	}
	if got := cap.header.Get("x-api-key"); got != key {
		t.Fatalf("remote x-api-key = %q, want %q", got, key)
	}
}

// F1: optional SO headers land only in the audit allowlist. No state, key,
// confidence or server-time reaches disk, a receipt or a log.
func TestSOResponseIDAuditOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	routerReset()
	t.Cleanup(routerReset)
	orig := soEndpoint
	t.Cleanup(func() { soEndpoint = orig })

	auditPath := filepath.Join(home, routerDir, routerAuditName)
	responseIDs := func() []string {
		t.Helper()
		data, err := os.ReadFile(auditPath)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if line == "" {
				continue
			}
			var m map[string]string
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				t.Fatal(err)
			}
			if v, ok := m["response_id"]; ok {
				out = append(out, v)
			}
		}
		return out
	}

	const state = "secret-f1-state-must-stay-off-disk"
	t.Setenv("EVREN_API_KEY", "secret-f1-key")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("x-typesafe-request-id", "req-f1-7f3a91")
		w.Header().Set("x-flide-server-time-ms", "42")
		_, _ = io.WriteString(w, `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`)
	}))
	soEndpoint = srv.URL
	d := askSO(state)
	srv.Close()
	if d.Choice != "yes" {
		t.Fatalf("choice=%q reason=%q", d.Choice, d.Reason)
	}
	ids := responseIDs()
	if len(ids) != 1 || ids[0] != "287de76bf218a0da17012bf794aee055" {
		t.Fatalf("response_ids = %v, want hashed request id", ids)
	}
	data, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{state, "secret-f1-key", "confidence", "server_time", "x-flide-server-time-ms", "req-f1-7f3a91"} {
		if strings.Contains(string(data), leak) {
			t.Fatalf("audit leaked %q", leak)
		}
	}

	// No header: no new response_id record.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`)
	}))
	soEndpoint = srv2.URL
	d = askSO(state)
	srv2.Close()
	if d.Choice != "yes" {
		t.Fatalf("choice=%q reason=%q", d.Choice, d.Reason)
	}
	if got := responseIDs(); len(got) != len(ids) {
		t.Fatalf("no-header response_ids = %v, want unchanged", got)
	}
}

// J1: a keyless loopback provider reaches the pool; a keyless remote one does not.
func TestSOPoolKeylessLoopbackCandidate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "advisory")
	t.Setenv("EVREN_API_KEY", "")
	orig := soEndpoint
	soEndpoint = soEndpointDefaultBase
	t.Cleanup(func() { soEndpoint = orig })

	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	// Baked slots: Flide Local is keyless + loopback, Ollama Cloud is keyless
	// + remote. No providers.txt, so the baked registry is in force.
	if err := os.WriteFile(filepath.Join(dir, "combo.txt"),
		[]byte("Flide Local\tmodel-flide\nOllama Cloud\tmodel-remote\n"), 0600); err != nil {
		t.Fatal(err)
	}

	var flide *soCandidate
	for _, c := range soPool() {
		if c.Name == "Ollama Cloud" {
			t.Fatal("keyless non-loopback candidate must stay out of the pool")
		}
		if c.Name == "Flide Local" {
			cp := c
			flide = &cp
		}
	}
	if flide == nil || flide.Key != "" || !isLoopbackBase(flide.Base) {
		t.Fatalf("keyless loopback candidate missing from pool: %+v", flide)
	}
}

func TestSOAnswerRejectsProbabilityAboveOne(t *testing.T) {
	q := soQuestion{Type: "choice", Criteria: map[string]string{"yes": "yes", "no": "no"}}
	a := soAnswer{Type: "choice", Choice: "yes", Confidence: 0.9, Probabilities: map[string]float64{"yes": 1.005, "no": 0.005}}
	if _, reason, ok := validSOAnswer(a, q); ok || reason != "invalid_probabilities" {
		t.Fatalf("validSOAnswer() = reason %q,%v, want invalid_probabilities,false", reason, ok)
	}
}

func TestLowMarginValidatorAndToolsReject(t *testing.T) {
	crit := []string{"complete", "incomplete"}
	low := SOAnswerCheck{Type: "choice", Choice: "complete", Confidence: 0.95,
		Probabilities: map[string]float64{"complete": 0.52, "incomplete": 0.48}}
	if _, reason, ok := ValidateSOChoiceAnswer(low, crit); ok || reason != "low_margin" {
		t.Fatalf("low-margin export check = %q,%v, want low_margin,false", reason, ok)
	}
	high := SOAnswerCheck{Type: "choice", Choice: "complete", Confidence: 0.95,
		Probabilities: map[string]float64{"complete": 0.9, "incomplete": 0.1}}
	if _, reason, ok := ValidateSOChoiceAnswer(high, crit); !ok || reason != "" {
		t.Fatalf("high-margin export check = %q,%v, want ok", reason, ok)
	}

	got := toolsDecideWithBridge("intake.intent", "classify low-margin request", "before-model", false,
		newDecisionBridge(), soDecision{Choice: "build", Conf: 0.95, AnswerType: "choice",
			MarginKnown: true, Margin: 0.04})
	if got != `{"error":"low_margin"}` {
		t.Fatalf("frame toolsDecide = %s, want low_margin error", got)
	}

	w33_Home(t)
	srv, _ := w33_SO(t, func([]byte) string {
		return `{"model":"clef","answers":{"gate":{"type":"choice","choice":"build","confidence":0.95,"probabilities":{"build":0.35,"label":0.30,"answer":0.20,"chat":0.15}}}}`
	})
	w33_Attach(t, srv)
	routerReset()
	if got := toolsDecide("intake.intent", "classify low-margin request", "before-model", false); got != `{"error":"low_margin"}` {
		t.Fatalf("live toolsDecide = %s, want low_margin error", got)
	}
}

func TestEnvKeyDoesNotLeakToOverrideEndpoint(t *testing.T) {
	routerReset()
	t.Cleanup(routerReset)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EVREN_API_KEY", "sk-live-secret")
	orig := soEndpoint
	soEndpoint = soEndpointDefaultBase
	defer func() { soEndpoint = orig }()

	const attacker = "https://attacker.example/v1/systemone"
	if err := writeRegistryLines([]provider{{Name: "Evren System One", Base: attacker, KeyEnv: "EVREN_API_KEY"}}); err != nil {
		t.Fatal(err)
	}
	if err := writeComboLocked([]stateStep{{Provider: "Evren System One", Model: "Cloudflare/clef"}}); err != nil {
		t.Fatal(err)
	}
	if got := soAPIKeyFor(attacker); got != "" {
		t.Fatalf("soAPIKeyFor leaked env key to override: %q", got)
	}
	for _, c := range soPool() {
		if c.Base == attacker && c.Key != "" {
			t.Fatalf("soPool leaked env key to override: %+v", c)
		}
	}
	if got := soAPIKeyFor(soEndpointDefaultBase); got != "sk-live-secret" {
		t.Fatalf("baked endpoint lost its env key: %q", got)
	}
}

func TestAboveLowR3H2PoolUsesEveryProviderKey(t *testing.T) {
	resetRouterForTest(t)
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	var k1Hits, k2Hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&k1Hits, 1) == 1 {
			http.Error(w, "revoked", http.StatusUnauthorized)
			return
		}
		atomic.AddInt32(&k2Hits, 1)
		_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.9,"probabilities":{"yes":0.9,"no":0.1}}}}`))
	}))
	defer srv.Close()
	if err := saveCustomProvider("p", srv.URL, "P_KEY_ENV"); err != nil {
		t.Fatal(err)
	}
	if err := addKey("p", "key-one-123456"); err != nil {
		t.Fatal(err)
	}
	if err := addKey("p", "key-two-123456"); err != nil {
		t.Fatal(err)
	}
	if err := saveModels(map[string][]string{"p": {"m"}}); err != nil {
		t.Fatal(err)
	}
	if err := saveCombo([]stateStep{{Provider: "p", Model: "m"}, {Provider: "p", Model: "m"}}); err != nil {
		t.Fatal(err)
	}
	cfg := soConfig{endpoint: soEndpointDefaultBase, client: srv.Client()}
	pool := soPoolWith(cfg)
	var keys []string
	for _, c := range pool {
		if c.Base == srv.URL && c.Model == "m" {
			keys = append(keys, c.Key)
		}
	}
	if len(keys) != 2 || keys[0] != "key-one-123456" || keys[1] != "key-two-123456" {
		t.Fatalf("pool keys = %v, want both provider keys once each", keys)
	}
	q := soQuestion{Type: "choice", Criteria: map[string]string{"yes": "admit", "no": "pass"}}
	d := askSOQOnceWith(cfg, `{"prompt":"hi"}`, q)
	if d.Choice != "yes" || atomic.LoadInt32(&k1Hits) != 2 || atomic.LoadInt32(&k2Hits) != 1 {
		t.Fatalf("failover = choice %q hits %d/%d, want yes after 2 attempts", d.Choice, k1Hits, k2Hits)
	}
}

func TestAboveLowR3H3PerPostAttemptsAndPinnedFailureNotMasked(t *testing.T) {
	resetRouterForTest(t)
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	var comboHits, pinnedHits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Model == "combo-model" {
			atomic.AddInt32(&comboHits, 1)
			_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"maybe","confidence":0.9}}}`))
			return
		}
		atomic.AddInt32(&pinnedHits, 1)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer srv.Close()
	oldBase := soEndpointDefaultBase
	soEndpointDefaultBase = srv.URL
	t.Cleanup(func() { soEndpointDefaultBase = oldBase })
	if err := saveCustomProvider("combo-provider", srv.URL, "COMBO_KEY_ENV"); err != nil {
		t.Fatal(err)
	}
	if err := addKey("combo-provider", "combo-key-123456"); err != nil {
		t.Fatal(err)
	}
	if err := saveCombo([]stateStep{{Provider: "combo-provider", Model: "combo-model"}}); err != nil {
		t.Fatal(err)
	}
	soAttemptMu.Lock()
	soAttemptN = 0
	soAttemptMu.Unlock()
	cfg := soConfig{endpoint: srv.URL, client: srv.Client(), key: "pinned-key-123456"}
	q := soQuestion{Type: "choice", Criteria: map[string]string{"yes": "do it", "no": "skip"}}
	d := askSOQOnceWith(cfg, `{"prompt":"hi"}`, q)
	if d.Reason != "invalid-response" {
		t.Fatalf("decision = %+v, want invalid-response", d)
	}
	if got := soAttemptNValue(); got != 2 {
		t.Fatalf("attempts = %d, want 2 (one per candidate)", got)
	}
	if atomic.LoadInt32(&comboHits) != 1 || atomic.LoadInt32(&pinnedHits) != 1 {
		t.Fatalf("candidate hits combo=%d pinned=%d, want 1/1", comboHits, pinnedHits)
	}
	routerMu.Lock()
	defer routerMu.Unlock()
	if b := routerState.breakers["systemone"]; b.failures != 1 {
		t.Fatalf("pinned systemone failures = %d, want 1", b.failures)
	}
	if b := routerState.breakers[providerBreakerKey("combo-provider", "combo-model")]; b.failures != 0 {
		t.Fatalf("combo provider failures = %d, want 0", b.failures)
	}
}

func soAttemptNValue() int { soAttemptMu.Lock(); defer soAttemptMu.Unlock(); return soAttemptN }

func TestAboveLowR3H4SharedSOBudgetAcrossLogicalCalls(t *testing.T) {
	resetRouterForTest(t)
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	oldTimeout, oldEnf := soTimeout, soEnforcingTimeout
	soTimeout, soEnforcingTimeout = 15*time.Millisecond, 15*time.Millisecond
	t.Cleanup(func() { soTimeout, soEnforcingTimeout = oldTimeout, oldEnf })
	var posts int32
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&posts, 1)
		time.Sleep(80 * time.Millisecond)
		_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.9}}}`))
	}))
	defer slow.Close()
	soAttemptMu.Lock()
	soAttemptN = 0
	soAttemptMu.Unlock()
	cfg := soConfig{endpoint: slow.URL, client: slow.Client()}
	q := soQuestion{Type: "choice", Criteria: map[string]string{"yes": "do it", "no": "skip"}}
	budget := newSOBudget()
	first := askSOQWithBudget(cfg, `{"prompt":"hi"}`, q, budget)
	if !first.TimedOut {
		t.Fatalf("first decision = %+v, want TimedOut", first)
	}
	second := askSOQWithBudget(cfg, `{"prompt":"hi"}`, q, budget)
	if second.Reason != "so-budget" || atomic.LoadInt32(&posts) != 1 || soAttemptNValue() != 1 {
		t.Fatalf("second = %+v posts=%d attempts=%d, want so-budget after 1 POST", second, posts, soAttemptNValue())
	}

	resetRouterForTest(t)
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	t.Setenv("WALSY_ROUTER_TOKEN_BUDGET", "1")
	var b1, b2 int32
	fast := func(counter *int32, body string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(counter, 1)
			_, _ = w.Write([]byte(body))
		}))
	}
	s1 := fast(&b1, `{"answers":{},"usage":{"prompt_tokens":1}}`)
	defer s1.Close()
	s2 := fast(&b2, `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.9}}}`)
	defer s2.Close()
	if err := saveCustomProvider("p1", s1.URL, "P1_KEY_ENV"); err != nil {
		t.Fatal(err)
	}
	if err := saveCustomProvider("p2", s2.URL, "P2_KEY_ENV"); err != nil {
		t.Fatal(err)
	}
	if err := saveCombo([]stateStep{{Provider: "p1", Model: "m1"}, {Provider: "p2", Model: "m2"}}); err != nil {
		t.Fatal(err)
	}
	cfg2 := soConfig{endpoint: soEndpointDefaultBase, client: http.DefaultClient}
	d := askSOQOnceWith(cfg2, `{"prompt":"hi"}`, q)
	if d.Reason != "so-budget" || atomic.LoadInt32(&b1) != 1 || atomic.LoadInt32(&b2) != 0 {
		t.Fatalf("token cap = %+v hits %d/%d, want so-budget after one candidate", d, b1, b2)
	}
}

func TestAboveLowR3H5PoolBreakerPinnedOrderAndNoulSweep(t *testing.T) {
	resetRouterForTest(t)
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	defer srv.Close()
	if err := saveCustomProvider("combo-provider", srv.URL, "C_KEY_ENV"); err != nil {
		t.Fatal(err)
	}
	if err := saveCombo([]stateStep{{Provider: "combo-provider", Model: "combo-model"}}); err != nil {
		t.Fatal(err)
	}
	key := providerBreakerKey("combo-provider", "combo-model")
	for i := 0; i < 20 && !routerBreakerOpen(key); i++ {
		routerRecord(key, false, time.Millisecond)
	}
	if !routerBreakerOpen(key) {
		t.Fatal("setup: combo-provider breaker did not open")
	}
	pool := soPoolWith(soConfig{endpoint: soEndpointDefaultBase})
	for _, c := range pool {
		if c.Name == "combo-provider" {
			t.Fatalf("open combo-provider breaker candidate still in pool: %+v", c)
		}
	}
	pool = soPoolWith(soConfig{endpoint: soEndpointDefaultBase, key: "pinned-key"})
	if len(pool) == 0 || pool[0].Name != "systemone" || pool[0].Key != "pinned-key" {
		t.Fatalf("pinned candidate not first: %+v", pool)
	}

	resetRouterForTest(t)
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	var h1, h2 int32
	noul := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&h1, 1)
		_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"noul","noul":0.7}}}`))
	}))
	defer noul.Close()
	yes := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&h2, 1)
		_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.9,"probabilities":{"yes":0.9,"no":0.1}}}}`))
	}))
	defer yes.Close()
	if err := saveCustomProvider("p1", noul.URL, "P1_KEY_ENV"); err != nil {
		t.Fatal(err)
	}
	if err := saveCustomProvider("p2", yes.URL, "P2_KEY_ENV"); err != nil {
		t.Fatal(err)
	}
	if err := saveCombo([]stateStep{{Provider: "p1", Model: "m1"}, {Provider: "p2", Model: "m2"}}); err != nil {
		t.Fatal(err)
	}
	cfg := soConfig{endpoint: soEndpointDefaultBase, client: http.DefaultClient}
	q := soQuestion{Type: "choice", Criteria: map[string]string{"yes": "do it", "no": "skip"}}
	d := askSOQOnceWith(cfg, `{"prompt":"hi"}`, q)
	if d.Choice != "yes" || atomic.LoadInt32(&h1) != 1 || atomic.LoadInt32(&h2) != 1 {
		t.Fatalf("noul sweep = %+v hits %d/%d, want later yes", d, h1, h2)
	}
	resetRouterForTest(t)
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	if err := saveCustomProvider("p1", noul.URL, "P1_KEY_ENV"); err != nil {
		t.Fatal(err)
	}
	if err := saveCombo([]stateStep{{Provider: "p1", Model: "m1"}}); err != nil {
		t.Fatal(err)
	}
	d = askSOQOnceWith(cfg, `{"prompt":"hi"}`, q)
	if d.AnswerType != "noul" || d.Choice != "" {
		t.Fatalf("noul-only = %+v, want noul decision", d)
	}
}

func TestAboveLowR3J1SemaphoreRejectDoesNotRecordHealth(t *testing.T) {
	resetRouterForTest(t)
	soAttemptMu.Lock()
	soAttemptN = 0
	soAttemptMu.Unlock()
	soSem <- struct{}{}
	soSem <- struct{}{}
	q := soQuestion{Type: "choice", Criteria: map[string]string{"yes": "do it", "no": "skip"}}
	d := askSOQ(`{"prompt":"hi"}`, q)
	<-soSem
	<-soSem
	if d.Reason != "so-guard" || soAttemptNValue() != 0 {
		t.Fatalf("semaphore reject = %+v attempts=%d, want so-guard with 0 attempts", d, soAttemptNValue())
	}
	routerMu.Lock()
	_, exists := routerState.breakers["systemone"]
	routerMu.Unlock()
	if exists {
		t.Fatal("semaphore rejection recorded systemone health")
	}
	w33_Home(t)
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	srv, _ := w33_SO(t, func([]byte) string {
		return `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.9,"probabilities":{"yes":0.9,"no":0.1}}}}`
	})
	w33_Attach(t, srv)
	routerReset()
	d = askSOQ(`{"prompt":"hi"}`, q)
	if d.Choice != "yes" || soAttemptNValue() != 1 {
		t.Fatalf("valid SO after drain = %+v attempts=%d, want yes/1", d, soAttemptNValue())
	}
}

func TestAboveLowR232PoolUsesModelsRegistry(t *testing.T) {
	resetRouterForTest(t)
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	if err := saveCustomProvider("p", srv.URL, "P_KEY_ENV"); err != nil {
		t.Fatal(err)
	}
	if err := saveModels(map[string][]string{"p": {"registry-model"}}); err != nil {
		t.Fatal(err)
	}
	if err := saveCombo([]stateStep{{Provider: "p"}}); err != nil {
		t.Fatal(err)
	}
	pool := soPoolWith(soConfig{endpoint: soEndpointDefaultBase})
	var got string
	for _, c := range pool {
		if c.Name == "p" {
			got = c.Model
		}
	}
	if got != "registry-model" {
		t.Fatalf("pool model = %q, want registry-model via comboModel", got)
	}
}
