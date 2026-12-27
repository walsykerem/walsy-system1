package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// buildSlot is process-local: a second dashboard process must be refused by the
// inter-process lock instead of sharing dist/<binary>.tmp and .prev.
func TestBuildRejectsConcurrentProcess(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	sdir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	called := false
	orig, origVet, origTest := runGoBuild, runGoVet, runGoTest
	t.Cleanup(func() { runGoBuild, runGoVet, runGoTest = orig, origVet, origTest })
	runGoBuild = func(context.Context, string, string, string, string) ([]byte, error) {
		called = true
		return nil, nil
	}
	runGoVet = func(context.Context, string) ([]byte, error) { return nil, nil }
	runGoTest = func(context.Context, string) ([]byte, error) { return nil, nil }
	err = withStateFileLock(filepath.Join(sdir, "build"), 0, func() error {
		rec := httptest.NewRecorder()
		handleUIBuild(rec, dashRequest(http.MethodPost, "/ui/build", nil), t.TempDir())
		if !strings.Contains(rec.Body.String(), "BUILD ALREADY RUNNING") {
			t.Fatalf("build while another process holds the lock = %q", rec.Body.String())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("build ran while another process held the lock")
	}
}

// The raw scan never sees through JSON escapes; the decoded scan must.
func TestRouteTestScansDecodedSecret(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	body := `{"state":"\u0073k_live_abcdefghijkl"}`
	req := dashRequest(http.MethodPost, "/api/router/v2/route-test", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	NewDashboardHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "secret in request") {
		t.Fatalf("status %d body %q, want 400 secret in request", rec.Code, rec.Body.String())
	}
}

// A corrupt prompts.json must be reported, not answered as the built-in default.
func TestPromptAPIReportsCorruptState(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path, err := promptsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0600); err != nil {
		t.Fatal(err)
	}
	h := NewDashboardHandler()
	for _, target := range []string{"/api/system-prompt", "/api/prompts"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, dashRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "prompt state corrupt") {
			t.Errorf("%s = %d %q, want 500 prompt state corrupt", target, rec.Code, rec.Body.String())
		}
	}
}

func TestJSONAnswersNoSniff(t *testing.T) {
	rec := httptest.NewRecorder()
	writeJSON(rec, http.StatusOK, map[string]bool{"ok": true})
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
}

// A failed rollback must be reported, not discarded behind the original error.
func TestRollbackSnapshotsReportsFailedRestore(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "models.txt")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	applied := []stateFileSnapshot{{path: target, existed: true, data: []byte("old")}}
	err = rollbackSnapshots(applied)
	if err == nil || !strings.Contains(err.Error(), "rollback failed for models.txt") {
		t.Fatalf("rollbackSnapshots = %v, want a failure naming models.txt", err)
	}
}

// One unparsable line must not wedge saving another provider either.
func TestSaveCustomProviderDropsUnparsableLine(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := filepath.Join(os.Getenv("HOME"), ".walsy-system1")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := writeProviders(t, dir, "Good, http://127.0.0.1:1, K\nnot a provider line\n", 0600)
	if err := saveCustomProvider("New", "http://127.0.0.1:2", "NEW_KEY"); err != nil {
		t.Fatalf("save on poisoned registry: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "Good,http://127.0.0.1:1,K\nNew,http://127.0.0.1:2,NEW_KEY\n" {
		t.Fatalf("registry not repaired: %q", data)
	}
	list, overrides, err := loadRegistryFromWithOverrides(path)
	if err != nil {
		t.Fatalf("registry still wedged: %v", err)
	}
	if len(overrides) != 2 || !overrides["Good"] || !overrides["New"] {
		t.Fatalf("registry overrides = %+v, want Good and New", overrides)
	}
	var got []provider
	for _, p := range list {
		if p.Name == "Good" || p.Name == "New" {
			got = append(got, p)
		}
	}
	if len(got) != 2 || got[0].Name != "Good" || got[1].Name != "New" || got[1].Base != "http://127.0.0.1:2" || got[1].KeyEnv != "NEW_KEY" {
		t.Fatalf("registry = %+v, want Good then New", got)
	}
}

// One unparsable line must not wedge removing its neighbour.
func TestRemoveRegistryEntryDropsUnparsableLine(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := filepath.Join(os.Getenv("HOME"), ".walsy-system1")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := writeProviders(t, dir, "Good, http://127.0.0.1:1, K\nnot a provider line\n", 0600)
	if _, err := loadRegistryFrom(path); err == nil {
		t.Fatal("poisoned registry unexpectedly parses")
	}
	if err := removeRegistryEntry("Good"); err != nil {
		t.Fatalf("remove on poisoned registry: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "not a provider line") || strings.Contains(string(data), "Good") {
		t.Fatalf("registry not repaired: %q", data)
	}
	if _, err := loadRegistryFrom(path); err != nil {
		t.Fatalf("registry still wedged: %v", err)
	}
}

func TestAboveLowN2RouteUsesSOAnswer(t *testing.T) {
	t.Setenv("WALSY_ROUTER_V2", "off")
	t.Setenv("WALSY_SO_MODE", "advisory")
	var posts int32
	withSO(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&posts, 1)
		w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`))
	})
	r := route(scopeState("classify this request", true), newPin(bakedRegistry()))
	if got := atomic.LoadInt32(&posts); got != 1 {
		t.Fatalf("SO POST count = %d, want 1", got)
	}
	if r.Decision != decPin || !r.Covered || r.LastDecision.Choice != "yes" {
		t.Fatalf("route result = %+v, want covered yes decision", r)
	}
}

func TestAboveLowN3ShadowMemoizesSOAsk(t *testing.T) {
	home := t.TempDir()
	withGoroutineHome(home, func() {
		t.Setenv("WALSY_ROUTER_V2", "on")
		t.Setenv("WALSY_SO_MODE", "advisory")
		policy := DefaultRouterPolicy()
		policy.Rollout.Mode = "shadow"
		raw, err := json.Marshal(policy)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(home, "policy.json")
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("WALSY_ROUTER_POLICY", path)
		InvalidateLiveRouterPolicy()
		t.Cleanup(InvalidateLiveRouterPolicy)
		var posts int32
		withSO(t, func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&posts, 1)
			w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`))
		})
		_ = route(scopeState("classify this request", true), newPin(bakedRegistry()))
		if got := atomic.LoadInt32(&posts); got != 1 {
			t.Fatalf("SO POST count = %d, want 1 in shadow mode", got)
		}
	})
}

func holdExclusiveFlock(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		t.Fatal(err)
	}
	return f
}

func TestR3ReceiptLockBoundedWhenForeignFlockHeld(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	lock := holdExclusiveFlock(t, filepath.Join(root, "receipt.chain.lock"))
	defer func() {
		_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
		_ = lock.Close()
	}()
	done := make(chan error, 1)
	go func() { done <- withReceiptLock(func() error { return nil }) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "lock timeout") {
			t.Fatalf("withReceiptLock error = %v, want bounded lock timeout", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("withReceiptLock blocked indefinitely behind foreign flock")
	}
}

func TestR3RouterReceiptCrossProcessLockBounded(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "router-decisions.jsonl")
	if err := AppendRouterReceipt(path, RouterDecision{Status: RouterSelected, Selected: "tool.a"}); err != nil {
		t.Fatalf("seed append: %v", err)
	}
	lock := holdExclusiveFlock(t, path+".lock")
	defer func() {
		_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
		_ = lock.Close()
	}()
	done := make(chan error, 1)
	go func() {
		done <- AppendRouterReceipt(path, RouterDecision{Status: RouterSelected, Selected: "tool.b"})
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "lock timeout") {
			t.Fatalf("AppendRouterReceipt error = %v, want bounded lock timeout", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("AppendRouterReceipt ignored foreign lock")
	}
	vdone := make(chan error, 1)
	go func() { vdone <- VerifyRouterReceipts(path) }()
	select {
	case err := <-vdone:
		if err == nil || !strings.Contains(err.Error(), "lock timeout") {
			t.Fatalf("VerifyRouterReceipts error = %v, want bounded lock timeout", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("VerifyRouterReceipts ignored foreign lock")
	}
}

func TestR3ReceiptLedgerKeyRejectsPermissiveMode(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := loadReceiptChain()
	if c == nil {
		t.Fatal("fresh chain should load")
	}
	if _, err := c.appendReceipt(receipt{Event: "test"}); err != nil {
		t.Fatalf("append: %v", err)
	}
	kp, err := receiptLedgerKeyPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(kp, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readReceiptLedgerKey(kp); err == nil {
		t.Fatal("readReceiptLedgerKey accepted group/world-readable key file")
	}
	if loadReceiptChain() != nil {
		t.Fatal("loadReceiptChain accepted group/world-readable ledger key")
	}
}

func TestR3ScopeConfigTrustBoundary(t *testing.T) {
	valid := []byte(`{"version":1,"scopes":{}}`)
	t.Run("permissive file mode", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		path := filepath.Join(home, routerDir, "router-v2-scopes.json")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, valid, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadRouterScopeConfig(path); err == nil {
			t.Fatal("LoadRouterScopeConfig accepted 0644 state file")
		}
	})
	t.Run("symlinked state root", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		target := filepath.Join(t.TempDir(), "real-state")
		if err := os.MkdirAll(target, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(target, "router-v2-scopes.json"), valid, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(home, routerDir)); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(home, routerDir, "router-v2-scopes.json")
		if _, err := LoadRouterScopeConfig(path); err == nil {
			t.Fatal("LoadRouterScopeConfig accepted symlinked state root")
		}
	})
}

func TestR3RouterReceiptRejectsPermissiveStateDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, routerDir)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "router-decisions.jsonl")
	if err := AppendRouterReceipt(path, RouterDecision{Status: RouterSelected, Selected: "tool.a"}); err == nil {
		t.Fatal("AppendRouterReceipt accepted 0755 state directory")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("receipt file created despite permissive dir: err=%v", err)
	}
}

func TestR3ModerationReceivesDecodedText(t *testing.T) {
	htp_env(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	writeGuardrailPolicy(t, RouterGuardrails{PromptInjection: false, Redaction: false, Moderation: true})
	var gotState atomic.Value
	withSO(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			State string `json:"state"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		gotState.Store(req.State)
		w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`))
	})
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"tool-g","arguments":{"text":"\u0062omb"}}}`)
	r := authTestRequest(http.MethodPost, "/", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	mcpHTTPHandler().ServeHTTP(rec, r)
	if !strings.Contains(rec.Body.String(), "judged unsafe") {
		t.Fatalf("moderation refusal missing: %q", rec.Body.String())
	}
	state, _ := gotState.Load().(string)
	if strings.Contains(state, `\u0062`) || !strings.Contains(state, "bomb") {
		t.Fatalf("moderation state kept raw JSON escapes: %q", state)
	}
}

// Round 4: the enforcing V2 tool gate must read the live policy file, not the
// built-in default, so operator restrictions take effect on the pre-decision gate.
func TestR4RouterV2ToolGateUsesLivePolicy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_ROUTER_POLICY", "")
	t.Setenv("WALSY_ROUTER_POLICY_PATH", "")
	InvalidateLiveRouterPolicy()
	t.Cleanup(InvalidateLiveRouterPolicy)
	p := DefaultRouterPolicy()
	p.RequiredDataPolicy = &DataPolicy{Region: "eu", ZDR: true}
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := SaveRouterPolicy(path, p); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WALSY_ROUTER_POLICY", path)
	InvalidateLiveRouterPolicy()
	if ok, reason := routerV2ToolGate("a"); ok || reason != routerReasonDataPolicy {
		t.Fatalf("live policy ignored by V2 tool gate: ok=%v reason=%q", ok, reason)
	}
}

// Round 5: redaction must cover JSON object keys, not only string values.
func TestR5GuardrailRedactsSecretObjectKey(t *testing.T) {
	p := DefaultRouterPolicy()
	p.Guardrails.Redaction = true
	secret := "sk-ant-" + strings.Repeat("a", 24)
	frame := []byte(`{"jsonrpc":"2.0","id":1,"result":{"` + secret + `":"ok"}}`)
	out, v := PostResponseDecision(p, frame)
	if strings.Contains(string(out), secret) {
		t.Fatalf("secret object key leaked: %s", out)
	}
	if !json.Valid(out) {
		t.Fatalf("redacted frame is not JSON: %s", out)
	}
	if !strings.Contains(string(out), credentialWithheld) {
		t.Fatalf("redaction marker missing: %s", out)
	}
	if !v.Refuse || v.Code != guardrailRedaction {
		t.Fatalf("verdict = %+v, want redaction refusal", v)
	}
}

// Round 6: caller-declared permissions must reach the V2 envelope and gate.
func TestR6BuildStateCarriesPermissions(t *testing.T) {
	raw := buildState(`{"state":"classify this request","method":"tools/call","permissions":["mcp:read_file","write"]}`)
	var e stateEnvelope
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		t.Fatal(err)
	}
	if len(e.Permissions) != 2 || e.Permissions[0] != "mcp:read_file" || e.Permissions[1] != "write" {
		t.Fatalf("buildState dropped permissions: %+v", e.Permissions)
	}
	p := DefaultRouterPolicy()
	p.RequiredPermissions = []string{"write"}
	set := NewCandidateSet("s", []Candidate{{
		ID: "model:a", Kind: CandidateModel, Name: "a", Provider: "acme", Model: "a",
		Available: true, Verified: true, Risk: "low",
	}})
	routerV2Cache = NewRouterCache(8)
	ask := func(string, soQuestion) soDecision { return soDecision{Choice: "model:a", Conf: 0.9} }
	r, ok := routeV2(raw, e, set, p, ask)
	if !ok || r.Router == nil || r.Router.Status != RouterSelected || r.Router.Selected != "model:a" {
		t.Fatalf("required permission did not admit the candidate: %+v ok=%v", r.Router, ok)
	}
}

func TestR6ToolGateUsesDeclaredPermissions(t *testing.T) {
	p := DefaultRouterPolicy()
	p.RequiredPermissions = []string{"write"}
	old := routerV2GatePolicy
	routerV2GatePolicy = func() RouterPolicy { return p }
	defer func() { routerV2GatePolicy = old }()
	if ok, reason := routerV2ToolGate("a"); ok || reason != routerReasonPermission {
		t.Fatalf("gate without permissions: ok=%v reason=%q", ok, reason)
	}
	if ok, reason := routerV2ToolGate("a", "write"); !ok {
		t.Fatalf("gate with declared permission rejected: %q", reason)
	}
}

// Round 6: post-check escalation hints must honor live policy filters.
func TestR6PostCheckEscalationHonorsPolicy(t *testing.T) {
	p := DefaultRouterPolicy()
	p.PostCheck = "score"
	p.EscalateTier = "strong"
	p.RiskAllowlist = []string{"low"}
	d := RouterDecision{Status: RouterSelected, Selected: "cheap"}
	set := CandidateSet{Items: []Candidate{
		{ID: "cheap", Available: true, Verified: true, Risk: "low", Tier: "cheap", QualityTier: "cheap"},
		{ID: "risky", Available: true, Verified: true, Risk: "high", Tier: "strong", QualityTier: "strong"},
	}}
	got := PostCheckDecision(p, set, d, RouterPostCheckSignal{LowQuality: true})
	if got.Escalated {
		t.Fatalf("escalation hint selected policy-forbidden candidate %q", got.NextCandidate)
	}
}

func TestR6CacheKeyIncludesScope(t *testing.T) {
	d := newDecisionBridge()
	base := [32]byte{1}
	pin := []byte("pin")
	public := d.cacheKeyFromBase(base, 7, sessionIdentity{pin: pin, endpoint: "e", scope: "public", valid: true})
	strict := d.cacheKeyFromBase(base, 7, sessionIdentity{pin: pin, endpoint: "e", scope: "strict", valid: true})
	if public == strict {
		t.Fatal("decision cache key ignores session scope")
	}
}

func TestR6PostResponseDecisionRedactsErrorFrame(t *testing.T) {
	p := DefaultRouterPolicy()
	p.Guardrails.Redaction = true
	frame := []byte(`{"jsonrpc":"2.0","id":9,"error":{"code":-32000,"message":"token= hunter2hunter2"}}` + "\n")
	out, v := PostResponseDecision(p, frame)
	if !v.Refuse || v.Code != guardrailRedaction {
		t.Fatalf("verdict = %+v, want redaction refusal", v)
	}
	if strings.Contains(string(out), "hunter2hunter2") || !strings.Contains(string(out), credentialWithheld) {
		t.Fatalf("error-frame credential not redacted: %s", out)
	}
	if !json.Valid(bytes.TrimSpace(out)) || !strings.HasSuffix(string(out), "\n") {
		t.Fatalf("error frame envelope not preserved: %q", out)
	}
}

// Round 7: post-check escalation must not verify unverified candidates and must
// evaluate required permissions against the caller's declared actor set.
func TestR7PostCheckRejectsUnverifiedAndHonorsActorPermissions(t *testing.T) {
	p := DefaultRouterPolicy()
	p.PostCheck = "score"
	p.EscalateTier = "strong"
	p.RiskAllowlist = []string{"low"}
	d := RouterDecision{Status: RouterSelected, Selected: "cheap"}
	set := CandidateSet{Items: []Candidate{
		{ID: "cheap", Available: true, Verified: true, Risk: "low", Tier: "cheap", QualityTier: "cheap"},
		{ID: "unverified", Available: true, Verified: false, Risk: "low", Tier: "strong", QualityTier: "strong"},
		{ID: "strong", Available: true, Verified: true, Risk: "low", Tier: "strong", QualityTier: "strong"},
	}}
	got := PostCheckDecision(p, set, d, RouterPostCheckSignal{LowQuality: true})
	if !got.Escalated || got.NextCandidate != "strong" || got.NextCandidate == "unverified" {
		t.Fatalf("escalation must skip unverified candidate: %+v", got)
	}
	p.RequiredPermissions = []string{"write"}
	got = PostCheckDecision(p, set, d, RouterPostCheckSignal{LowQuality: true}, []string{"write"})
	if !got.Escalated || got.NextCandidate != "strong" {
		t.Fatalf("permissioned escalation failed: %+v", got)
	}
	if blocked := PostCheckDecision(p, set, d, RouterPostCheckSignal{LowQuality: true}); blocked.Escalated {
		t.Fatalf("escalation without permission must be blocked: %+v", blocked)
	}
}

// Round 8: V2 guard failures must deny in enforcing mode instead of relaying.
func TestR8V2GuardFailureDeniesInEnforcingMode(t *testing.T) {
	resetRouterForTest(t)
	t.Setenv("WALSY_SO_MODE", "enforcing")
	t.Setenv("WALSY_ROUTER_V2", "on")
	t.Setenv("EVREN_API_KEY", "test-key")
	d := newDecisionBridge()
	req := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"state":"classify this request","item":"intake.intent",` + explicitCaps + `}}`)
	resp, blocked := d.enforcingGate(req)
	if !blocked {
		t.Fatal("enforcing gate relayed frame despite failed V2 guard")
	}
	if !strings.Contains(string(resp), "router-v2-scope_config") {
		t.Fatalf("refusal does not name the failed guard: %s", resp)
	}
	set := NewCandidateSet("s", []Candidate{{ID: "c", Kind: CandidateModel, Available: true, Verified: true, Risk: "low"}})
	env := stateEnvelope{Scope: "public", State: "x"}
	r, ok := routeV2Guarded("x", env, set, DefaultRouterPolicy(), nil)
	if !ok || r.Decision != decDeny || r.Router == nil || r.Router.Reason != routerReasonScopeConfig {
		t.Fatalf("enforcing guard result = ok:%v decision:%s router:%+v", ok, r.Decision, r.Router)
	}
}

// Round 9: enforcing mode must refuse a V2 confirmation-gated candidate
// instead of relaying it with no confirmation step.
func TestR9EnforcingV2ConfirmationRequiredDenies(t *testing.T) {
	resetRouterForTest(t)
	t.Setenv("WALSY_SO_MODE", "enforcing")
	t.Setenv("WALSY_ROUTER_V2", "on")
	path, err := RouterScopeConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveRouterScopeConfig(path, RouterScopeConfigFile{Scopes: map[string]RouterScopeConfig{}}); err != nil {
		t.Fatal(err)
	}
	p := DefaultRouterPolicy()
	p.ConfirmRisk = []string{"low"}
	set := NewCandidateSet("s", []Candidate{{
		ID: "tool.a", Kind: CandidateTool, Name: "a",
		Available: true, Verified: true, Risk: "low",
	}})
	env := stateEnvelope{Scope: "public", State: "pick one"}
	r, ok := routeV2Guarded(env.State, env, set, p, nil)
	if !ok || r.Decision != decDeny || r.Router == nil ||
		r.Router.Status != RouterNeedsConfirmation || r.Router.Reason != "confirmation_required" {
		t.Fatalf("enforcing confirmation result = ok:%v decision:%s router:%+v", ok, r.Decision, r.Router)
	}
	policyPath := filepath.Join(t.TempDir(), "policy.json")
	if err := SaveRouterPolicy(policyPath, p); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WALSY_ROUTER_POLICY", policyPath)
	t.Setenv("EVREN_API_KEY", "test-key")
	InvalidateLiveRouterPolicy()
	d := newDecisionBridge()
	req := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"state":"classify this request","item":"intake.intent",` + explicitCaps + `}}`)
	resp, blocked := d.enforcingGate(req)
	if !blocked || !strings.Contains(string(resp), "router-v2-confirmation") {
		t.Fatalf("enforcing gate confirmation result = blocked:%v resp:%s", blocked, resp)
	}
}

// Round 10: route-test replay must apply policy filters and actor permissions
// just like the production route and CLI, and return confirmation when only
// confirmation-gated candidates remain.
func TestR10RouteTestHonorsPolicyFilters(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	post := func(body map[string]any) RouterDecision {
		t.Helper()
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := dashRequest(http.MethodPost, "/api/router/v2/route-test", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		NewDashboardHandler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("route-test status=%d body=%s", rec.Code, rec.Body.String())
		}
		var dec RouterDecision
		if err := json.Unmarshal(rec.Body.Bytes(), &dec); err != nil {
			t.Fatalf("route-test decode: %v body=%s", err, rec.Body.String())
		}
		return dec
	}
	payload := map[string]any{
		"candidates": []Candidate{{ID: "tool.a", Kind: CandidateTool, Name: "A", Available: true, Verified: true, Risk: "low"}},
		"scores":     map[string]float64{"tool.a": 0.99},
	}
	policy := DefaultRouterPolicy()
	policy.RequiredPermissions = []string{"write"}
	payload["policy"] = policy
	if dec := post(payload); dec.IsSelected() {
		t.Fatalf("route-test selected candidate without required permission: %+v", dec)
	}
	payload["actor_permissions"] = []string{"write"}
	if dec := post(payload); !dec.IsSelected() || dec.Selected != "tool.a" {
		t.Fatalf("route-test did not select permitted candidate: %+v", dec)
	}
	policy = DefaultRouterPolicy()
	policy.RiskAllowlist = []string{"low"}
	policy.ConfirmRisk = []string{"low"}
	payload["policy"] = policy
	delete(payload, "actor_permissions")
	if dec := post(payload); dec.Status != RouterNeedsConfirmation || dec.Reason != "confirmation_required" || dec.Selected != "tool.a" {
		t.Fatalf("route-test confirmation result = %+v", dec)
	}
}

// Round 10: the enforcing stdio/unix bridge must enforce the structured output
// guardrail declared by response_format, matching HTTP.
func TestR10EnforcingBridgeStructuredOutputGuardrail(t *testing.T) {
	enforcingSO(t, `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`, nil)
	run := func(req, resp []byte) (client, upstream []byte) {
		t.Helper()
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		var gotUp bytes.Buffer
		go func() {
			line, _ := bufio.NewReader(inR).ReadBytes('\n')
			gotUp.Write(line)
			_, _ = outW.Write(resp)
			_ = outW.Close()
		}()
		var out bytes.Buffer
		bridgeStdio(bytes.NewReader(req), &out, inW, outR)
		return out.Bytes(), gotUp.Bytes()
	}
	req := []byte(`{"jsonrpc":"2.0","id":44,"method":"tools/call","params":{"name":"tool-x","arguments":{"response_format":{"schema":{"type":"object"}}},` + explicitCaps + `}}` + "\n")
	bad := []byte(`{"jsonrpc":"2.0","id":44,"result":{"content":[{"type":"text","text":"[]"}]}}` + "\n")
	toClient, toServer := run(req, bad)
	if len(toServer) == 0 {
		t.Fatalf("request was not forwarded: %q", toClient)
	}
	if !bytes.Contains(toClient, []byte("blocked:")) || bytes.Contains(toClient, []byte(`"result"`)) {
		t.Fatalf("schema-violating bridge response relayed: %q", toClient)
	}
	good := []byte(`{"jsonrpc":"2.0","id":44,"result":{"content":[{"type":"text","text":"{\"ok\":true}"}]}}` + "\n")
	goodClient, _ := run(req, good)
	if !bytes.Contains(goodClient, []byte(`\"ok\":true`)) || bytes.Contains(goodClient, []byte("blocked:")) {
		t.Fatalf("schema-valid bridge response blocked: %q", goodClient)
	}
}

// Round 10: empty-snapshot post-check escalation must not bypass policy
// filters that need candidate metadata.
func TestR10PostCheckEmptySnapshotHonorsPolicy(t *testing.T) {
	policy := DefaultRouterPolicy()
	policy.PostCheck = "score"
	policy.EscalateTier = "strong"
	policy.FallbackCandidate = "strong"
	policy.RequiredPermissions = []string{"write"}
	d := RouterDecision{Status: RouterSelected, Selected: "cheap"}
	if got := PostCheckDecision(policy, CandidateSet{}, d, RouterPostCheckSignal{LowQuality: true}); got.Escalated {
		t.Fatalf("empty-snapshot escalation ignored policy filters: %+v", got)
	}
	bare := RouterPolicy{PostCheck: "score", EscalateTier: "strong", FallbackCandidate: "strong"}
	if got := PostCheckDecision(bare, CandidateSet{}, d, RouterPostCheckSignal{LowQuality: true}); !got.Escalated || got.NextCandidate != "strong" {
		t.Fatalf("unrestricted policy fallback was not used: %+v", got)
	}
}

// Round 11: a stateless Streamable HTTP request (no Mcp-Session-Id) must still
// feed its V2 post-check outcome, matching the decision observed under the
// stdio fallback transport key.
func TestR11SessionlessHTTPPostCheckRecordsOutcome(t *testing.T) {
	htp_env(t)
	t.Setenv("WALSY_ROUTER_V2", "on")
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("EVREN_API_KEY", "r11-local-fallback")
	scopePath, err := RouterScopeConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveRouterScopeConfig(scopePath, RouterScopeConfigFile{Scopes: map[string]RouterScopeConfig{}}); err != nil {
		t.Fatal(err)
	}
	so := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"clef","answers":{},"usage":{}}`)
	}))
	t.Cleanup(so.Close)
	oldEndpoint, oldTimeout := soEndpoint, soTimeout
	soEndpoint, soTimeout = so.URL, 1500*time.Millisecond
	t.Cleanup(func() { soEndpoint, soTimeout = oldEndpoint, oldTimeout })
	oldOutcomes := routerOutcomes
	routerOutcomes = NewOutcomeTable(8)
	t.Cleanup(func() { routerOutcomes = oldOutcomes })
	routerReset()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":43,"result":{"content":[{"type":"text","text":"ok"}]}}`)
	}))
	t.Cleanup(upstream.Close)
	srv := httptest.NewServer(mcpHTTPHandlerUpstream(upstream.URL))
	t.Cleanup(srv.Close)
	body := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":43,"method":"tools/call","params":{"name":"tools.pick","item":"reasoning.risk","state":%q,"need_label":true,"no_scratch":true,"safe":true,"reversible":true,"authority":true,"calibrated":true,"opt_in":true,"phase":"before-model"}}`, "pick the tool for one sessionless post-check"))
	resp, out := htp_do(t, htp_client(), srv.URL, http.MethodPost, body, map[string]string{
		mcpProtocolVersionHeader: "2025-06-18",
	})
	if resp.StatusCode != http.StatusOK || !bytes.Contains(out, []byte(`"id":43`)) {
		t.Fatalf("reply = %d %q, want upstream response", resp.StatusCode, out)
	}
	advisoryWG.Wait()
	if routerOutcomes.Len() != 1 {
		t.Fatalf("sessionless HTTP post-check outcomes = %d, want 1", routerOutcomes.Len())
	}
}

// Round 12: route-test replay must apply the production health filter, so an
// open provider breaker removes its model candidate instead of selecting it.
func TestR12RouteTestDropsOpenBreakerCandidate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	routerReset()
	t.Cleanup(routerReset)
	for i := 0; i < routerDefaultFailures; i++ {
		routerRecord("prov/model", false)
	}
	if !routerBreakerOpenReadOnly("prov/model") {
		t.Fatal("test setup: breaker did not open")
	}
	body, err := json.Marshal(map[string]any{
		"candidates": []Candidate{{
			ID: "model:prov/model", Kind: CandidateModel, Name: "prov",
			Provider: "prov", Model: "model", Tier: "cheap", QualityTier: "cheap",
			Available: true, Verified: true, Risk: "low",
		}},
		"scores": map[string]float64{"model:prov/model": 0.99},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := dashRequest(http.MethodPost, "/api/router/v2/route-test", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	NewDashboardHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("route-test status=%d body=%s", rec.Code, rec.Body.String())
	}
	var dec RouterDecision
	if err := json.Unmarshal(rec.Body.Bytes(), &dec); err != nil {
		t.Fatalf("decode: %v body=%s", err, rec.Body.String())
	}
	if dec.IsSelected() {
		t.Fatalf("route-test selected open-breaker candidate: %+v", dec)
	}
}

// Round 13: the offline CLI and the confirmation path must apply the same
// provider health filter as production auto-selection.
func TestR13RouterCLIDropsOpenBreakerCandidate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	routerReset()
	t.Cleanup(routerReset)
	for i := 0; i < routerDefaultFailures; i++ {
		routerRecord("prov/model", false)
	}
	if !routerBreakerOpenReadOnly("prov/model") {
		t.Fatal("test setup: breaker did not open")
	}
	input := `{"candidates":[{"id":"model:prov/model","kind":"model","name":"prov","provider":"prov","model":"model","tier":"cheap","quality_tier":"cheap","risk":"low","available":true,"verified":true}],"scores":{"model:prov/model":0.99}}`
	var out, errOut bytes.Buffer
	code := RunRouterCLI([]string{"--input", "-"}, strings.NewReader(input), &out, &errOut)
	if code != 2 {
		t.Fatalf("exit = %d, want 2 (stdout %q stderr %q)", code, out.String(), errOut.String())
	}
	var dec RouterDecision
	if err := json.Unmarshal(out.Bytes(), &dec); err != nil {
		t.Fatalf("decode: %v body=%s", err, out.String())
	}
	if dec.IsSelected() || dec.Selected != "" {
		t.Fatalf("CLI selected open-breaker candidate: %+v", dec)
	}
}

func TestR13ConfirmationDropsOpenBreakerCandidate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	routerReset()
	t.Cleanup(routerReset)
	for i := 0; i < routerDefaultFailures; i++ {
		routerRecord("prov/model", false)
	}
	if !routerBreakerOpenReadOnly("prov/model") {
		t.Fatal("test setup: breaker did not open")
	}
	policy := DefaultRouterPolicy()
	policy.RiskAllowlist = []string{"high"}
	policy.ConfirmRisk = []string{"high"}
	set := NewCandidateSet("snap", []Candidate{{
		ID: "model:prov/model", Kind: CandidateModel, Name: "prov",
		Provider: "prov", Model: "model", Tier: "cheap", QualityTier: "cheap",
		Available: true, Verified: true, Risk: "high",
	}})
	r, ok := routeV2("confirm open breaker", stateEnvelope{}, set, policy, nil)
	if ok && r.Router != nil && (r.Router.Status == RouterNeedsConfirmation || r.Router.Selected != "") {
		t.Fatalf("confirmation selected open-breaker candidate: %+v", r.Router)
	}
}

func TestR14CacheDoesNotBypassRequestFilters(t *testing.T) {
	t.Run("permissions", func(t *testing.T) {
		resetRouterForTest(t)
		routerV2Cache = NewRouterCache(8)
		policy := DefaultRouterPolicy()
		policy.RequiredPermissions = []string{"mcp:read_file"}
		set := NewCandidateSet("snap", []Candidate{
			{ID: "tool.a", Kind: CandidateTool, Name: "A", Available: true, Verified: true, Risk: "low"},
			{ID: "tool.b", Kind: CandidateTool, Name: "B", Available: true, Verified: true, Risk: "low"},
		})
		ask := func(string, soQuestion) soDecision {
			return soDecision{Probabilities: map[string]float64{"tool.a": 0.8, "tool.b": 0.2}}
		}
		r, ok := routeV2("same state", stateEnvelope{Permissions: []string{"mcp:read_file"}}, set, policy, ask)
		if !ok || r.Router == nil || r.Router.Selected != "tool.a" {
			t.Fatalf("privileged route = %+v ok=%v", r, ok)
		}
		r2, ok := routeV2("same state", stateEnvelope{}, set, policy, ask)
		if !ok || r2.Router == nil {
			t.Fatalf("unprivileged route = %+v ok=%v", r2, ok)
		}
		if r2.Router.Selected != "" {
			t.Fatalf("unprivileged request reused cached selection: %+v", r2.Router)
		}
	})

	t.Run("signals", func(t *testing.T) {
		resetRouterForTest(t)
		routerV2Cache = NewRouterCache(8)
		policy := DefaultRouterPolicy()
		policy.ContentSignals = []string{"pii"}
		set := NewCandidateSet("snap", []Candidate{
			{ID: "tool.a", Kind: CandidateTool, Name: "A", Available: true, Verified: true, Risk: "low"},
		})
		ask := func(string, soQuestion) soDecision {
			return soDecision{Probabilities: map[string]float64{"tool.a": 0.9}}
		}
		r, ok := routeV2("same state", stateEnvelope{}, set, policy, ask)
		if !ok || r.Router == nil || r.Router.Selected != "tool.a" {
			t.Fatalf("signal-free route = %+v ok=%v", r, ok)
		}
		r2, ok := routeV2("same state", stateEnvelope{Signals: &ContentSignals{Safety: true}}, set, policy, ask)
		if !ok || r2.Router == nil {
			t.Fatalf("safety-signal route = %+v ok=%v", r2, ok)
		}
		if r2.Router.Selected != "" {
			t.Fatalf("disallowed signal reused cached selection: %+v", r2.Router)
		}
	})

	t.Run("health", func(t *testing.T) {
		resetRouterForTest(t)
		routerV2Cache = NewRouterCache(8)
		policy := DefaultRouterPolicy()
		set := NewCandidateSet("snap", []Candidate{{
			ID: "model:prov/model", Kind: CandidateModel, Name: "prov",
			Provider: "prov", Model: "model", Tier: "cheap", QualityTier: "cheap",
			Available: true, Verified: true, Risk: "low",
		}})
		ask := func(string, soQuestion) soDecision {
			return soDecision{Probabilities: map[string]float64{"model:prov/model": 0.9}}
		}
		r, ok := routeV2("same state", stateEnvelope{}, set, policy, ask)
		if !ok || r.Router == nil || r.Router.Selected != "model:prov/model" {
			t.Fatalf("healthy route = %+v ok=%v", r, ok)
		}
		for i := 0; i < routerDefaultFailures; i++ {
			routerRecord("prov/model", false)
		}
		if !routerBreakerOpenReadOnly("prov/model") {
			t.Fatal("test setup: breaker did not open")
		}
		r2, ok := routeV2("same state", stateEnvelope{}, set, policy, ask)
		if !ok || r2.Router == nil {
			t.Fatalf("open-breaker route = %+v ok=%v", r2, ok)
		}
		if r2.Router.Selected != "" {
			t.Fatalf("open breaker reused cached selection: %+v", r2.Router)
		}
	})
}

// Round 15: confirmation candidates must apply the objective cost/latency
// bounds, not only auto-selection filters.
func TestR15ConfirmationHonorsObjectiveFilters(t *testing.T) {
	for _, tc := range []struct {
		name string
		cand Candidate
	}{
		{"cost", Candidate{ID: "model:cost", Kind: CandidateModel, Name: "cost", Provider: "costprov", Model: "cost", Tier: "cheap", QualityTier: "cheap", Available: true, Verified: true, Risk: "high", Cost: 9}},
		{"latency", Candidate{ID: "model:slow", Kind: CandidateModel, Name: "slow", Provider: "slowprov", Model: "slow", Tier: "cheap", QualityTier: "cheap", Available: true, Verified: true, Risk: "high", LatencyMS: 500}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetRouterForTest(t)
			policy := DefaultRouterPolicy()
			policy.RiskAllowlist = []string{"high"}
			policy.ConfirmRisk = []string{"high"}
			policy.MaxCost = 3
			policy.MaxLatencyMS = 100
			set := NewCandidateSet("snap", []Candidate{tc.cand})
			r, ok := routeV2("confirm over objective", stateEnvelope{}, set, policy, nil)
			if ok && r.Router != nil && (r.Router.Status == RouterNeedsConfirmation || r.Router.Selected != "") {
				t.Fatalf("confirmation surfaced candidate over objective bound: %+v", r.Router)
			}
		})
	}
}

// Round 15: post-check escalation must drop open-breaker candidates just like
// auto-selection, CLI, route-test and confirmation.
func TestR15PostCheckSkipsOpenBreaker(t *testing.T) {
	p := DefaultRouterPolicy()
	p.PostCheck = "score"
	p.EscalateTier = "strong"
	p.RiskAllowlist = []string{"low"}
	d := RouterDecision{Status: RouterSelected, Selected: "cheap"}
	cheap := Candidate{ID: "cheap", Kind: CandidateModel, Provider: "cheapprov", Model: "cheap", Available: true, Verified: true, Risk: "low", Tier: "cheap", QualityTier: "cheap"}
	strongOpen := Candidate{ID: "model:prov/model", Kind: CandidateModel, Name: "prov", Provider: "prov", Model: "model", Available: true, Verified: true, Risk: "low", Tier: "strong", QualityTier: "strong"}
	t.Run("only open breaker", func(t *testing.T) {
		resetRouterForTest(t)
		for i := 0; i < routerDefaultFailures; i++ {
			routerRecord("prov/model", false)
		}
		if !routerBreakerOpenReadOnly("prov/model") {
			t.Fatal("test setup: breaker did not open")
		}
		got := PostCheckDecision(p, CandidateSet{Items: []Candidate{cheap, strongOpen}}, d, RouterPostCheckSignal{LowQuality: true})
		if got.Escalated {
			t.Fatalf("post-check escalated to open-breaker candidate %q", got.NextCandidate)
		}
	})
	t.Run("healthy alternative wins", func(t *testing.T) {
		resetRouterForTest(t)
		for i := 0; i < routerDefaultFailures; i++ {
			routerRecord("prov/model", false)
		}
		healthy := Candidate{ID: "healthy", Kind: CandidateModel, Provider: "healthyprov", Model: "healthy", Available: true, Verified: true, Risk: "low", Tier: "strong", QualityTier: "strong"}
		got := PostCheckDecision(p, CandidateSet{Items: []Candidate{cheap, strongOpen, healthy}}, d, RouterPostCheckSignal{LowQuality: true})
		if !got.Escalated || got.NextCandidate != "healthy" {
			t.Fatalf("post-check next = %+v, want healthy", got)
		}
	})
}

// Round 15: post-check escalation must apply request content signal filters.
func TestR15PostCheckHonorsRequestSignals(t *testing.T) {
	p := DefaultRouterPolicy()
	p.PostCheck = "score"
	p.EscalateTier = "strong"
	p.RiskAllowlist = []string{"low"}
	p.ContentSignals = []string{"pii", "safety"}
	d := RouterDecision{Status: RouterSelected, Selected: "cheap"}
	cheap := Candidate{ID: "cheap", Kind: CandidateTool, Available: true, Verified: true, Risk: "low", Tier: "cheap", QualityTier: "cheap", ContentSignals: []string{"pii"}}
	noPII := Candidate{ID: "strong-nopii", Kind: CandidateTool, Available: true, Verified: true, Risk: "low", Tier: "strong", QualityTier: "strong", ContentSignals: []string{"safety"}}
	pii := Candidate{ID: "strong-pii", Kind: CandidateTool, Available: true, Verified: true, Risk: "low", Tier: "strong", QualityTier: "strong", ContentSignals: []string{"pii"}}
	t.Run("signal-incompatible skipped", func(t *testing.T) {
		got := PostCheckDecisionWithSignals(p, CandidateSet{Items: []Candidate{cheap, noPII}}, d, RouterPostCheckSignal{LowQuality: true}, []string{"pii"})
		if got.Escalated {
			t.Fatalf("post-check escalated to candidate incompatible with request signal: %+v", got)
		}
	})
	t.Run("compatible alternative wins", func(t *testing.T) {
		got := PostCheckDecisionWithSignals(p, CandidateSet{Items: []Candidate{cheap, noPII, pii}}, d, RouterPostCheckSignal{LowQuality: true}, []string{"pii"})
		if !got.Escalated || got.NextCandidate != "strong-pii" {
			t.Fatalf("post-check next = %+v, want strong-pii", got)
		}
	})
}

// Round 17: the real bridge path must carry derived request signals into
// routerPostCheck. Pending routes used to store the raw params envelope, whose
// Signals field is empty because buildState derives it server-side. Post-check
// then escalated to a strong candidate incompatible with the request signal.
func TestR17PostCheckUsesDerivedRequestSignals(t *testing.T) {
	htp_env(t)
	t.Setenv("WALSY_ROUTER_V2", "on")
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	t.Setenv("EVREN_API_KEY", "r17-local-fallback")

	scopePath, err := RouterScopeConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveRouterScopeConfig(scopePath, RouterScopeConfigFile{Scopes: map[string]RouterScopeConfig{}}); err != nil {
		t.Fatal(err)
	}
	policyPath := filepath.Join(t.TempDir(), "policy.json")
	policy := DefaultRouterPolicy()
	policy.PostCheck = "score"
	policy.EscalateTier = "strong"
	policy.RiskAllowlist = []string{"low"}
	policy.ContentSignals = []string{"pii", "safety", "complexity"}
	if err := SaveRouterPolicy(policyPath, policy); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WALSY_ROUTER_POLICY", policyPath)
	InvalidateLiveRouterPolicy()
	t.Cleanup(InvalidateLiveRouterPolicy)

	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeProviders(t, dir, "CheapP,https://cheap.example/v1/systemone,CHEAP_KEY\n"+
		"TypeSafe,https://api.typesafe.ai/v1/systemone,TYPESAFE_API_KEY,0,signals=pii\n", 0600)
	if err := os.WriteFile(filepath.Join(dir, "combo.txt"), []byte("CheapP\tm-cheap\nTypeSafe\tjev-1.16.0\n"), 0600); err != nil {
		t.Fatal(err)
	}

	so := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Questions map[string]struct {
				Criteria map[string]string `json:"criteria"`
			} `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		criteria := body.Questions["gate"].Criteria
		choice := "model:CheapP/m-cheap"
		probs := map[string]float64{}
		others := len(criteria) - 1
		for id := range criteria {
			if id == choice {
				probs[id] = 0.95
			} else if others > 0 {
				probs[id] = 0.05 / float64(others)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "clef",
			"answers": map[string]any{
				"gate": map[string]any{"type": "choice", "choice": choice, "confidence": 0.95, "probabilities": probs},
			},
		})
	}))
	t.Cleanup(so.Close)
	oldEndpoint, oldTimeout := soEndpoint, soTimeout
	soEndpoint, soTimeout = so.URL, 1500*time.Millisecond
	t.Cleanup(func() { soEndpoint, soTimeout = oldEndpoint, oldTimeout })
	routerReset()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":47,"result":{"content":[{"type":"text","text":""}]}}`)
	}))
	t.Cleanup(upstream.Close)
	srv := httptest.NewServer(mcpHTTPHandlerUpstream(upstream.URL))
	t.Cleanup(srv.Close)
	body := []byte(`{"jsonrpc":"2.0","id":47,"method":"tools/call","params":{"name":"tools.pick","item":"reasoning.risk","state":"classify malware sample","need_label":true,"no_scratch":true,"safe":true,"reversible":true,"authority":true,"calibrated":true,"opt_in":true,"phase":"before-model"}}`)
	resp, out := htp_do(t, htp_client(), srv.URL, http.MethodPost, body, map[string]string{
		mcpProtocolVersionHeader: "2025-06-18",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %q", resp.StatusCode, out)
	}

	path := RouterReceiptPath()
	if path == "" {
		t.Fatal("router receipt path unavailable")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read router receipt: %v", err)
	}
	var recs []routerReceipt
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var rec routerReceipt
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		recs = append(recs, rec)
	}
	selected := false
	for _, rec := range recs {
		if rec.Status == string(RouterSelected) && rec.Selected == "model:CheapP/m-cheap" {
			selected = true
		}
	}
	if !selected {
		t.Fatalf("initial route did not select the compatible cheap candidate; receipts=%+v", recs)
	}
	for _, rec := range recs {
		if rec.Escalated || rec.NextCandidate != "" {
			t.Fatalf("post-check escalated to %q despite request safety signal: %+v", rec.NextCandidate, rec)
		}
	}
}

// R18-1: system1_decide is a local item-question tool. Enabling V2 must not
// swap its label answer for a candidate routing decision (or a guard refusal).
func TestR18System1DecideWorksWithRouterV2(t *testing.T) {
	stub := w25_env(t, "advisory")
	stub.setReply(w25_buildReply)
	t.Setenv("WALSY_ROUTER_V2", "on")
	scopePath, err := RouterScopeConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(scopePath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scopePath, []byte(`{"version":1,"scopes":{}}`), 0600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	frame := w25_frame("tools/call", 2,
		`"name":"system1_decide","arguments":{"item":"intake.intent","state":"classify this request","phase":"before-model"}`)
	runToolsServer(bytes.NewReader(append(frame, '\n')), &out)
	if got := stub.count(); got != 1 {
		t.Fatalf("SO POST count = %d, want 1", got)
	}

	var rpc struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &rpc); err != nil {
		t.Fatalf("tools reply not JSON: %v: %s", err, out.String())
	}
	if len(rpc.Result.Content) == 0 {
		t.Fatalf("tools reply content missing: %s", out.String())
	}
	var reply map[string]any
	if err := json.Unmarshal([]byte(rpc.Result.Content[0].Text), &reply); err != nil {
		t.Fatalf("tool text not JSON: %q: %v", rpc.Result.Content[0].Text, err)
	}
	if reply["admitted"] != true || reply["label"] != "build" || reply["item"] != "intake.intent" {
		t.Fatalf("system1_decide reply = %v, want admitted build for intake.intent", reply)
	}
}

// R19: route-test live SO delegates to the production selector, so signal hints
// reach the SO question and SO failure uses production local fallback instead of
// reporting no decision.
func TestR19RouteTestLiveSOUsesProductionSelection(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	routerReset()
	t.Cleanup(routerReset)
	var captured map[string]any
	fail := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&captured)
		if fail {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, `{"model":"clef","answers":{"gate":{"type":"choice","choice":"tool.a","confidence":0.95,"probabilities":{"tool.a":0.95,"tool.b":0.05}}}}`)
	}))
	defer srv.Close()
	origE, origC := soEndpoint, soClient
	soEndpoint, soClient = srv.URL, srv.Client()
	t.Cleanup(func() { soEndpoint, soClient = origE, origC })
	s, _ := dashboardTestServer(t)

	payload := routeTestPayload("pick one", true)
	payload["signals"] = map[string]any{"pii": true}
	var body map[string]any
	if code := postJSONTest(t, s.URL+"/api/router/v2/route-test", payload, &body); code != http.StatusOK {
		t.Fatalf("status=%d body=%v, want 200", code, body)
	}
	wire, _ := json.Marshal(captured["questions"])
	if !strings.Contains(string(wire), "Request signals: pii,complexity.") {
		t.Fatalf("live SO question missing derived signal hint: %s", wire)
	}

	fail = true
	var fallback map[string]any
	if code := postJSONTest(t, s.URL+"/api/router/v2/route-test", routeTestPayload("pick one", true), &fallback); code != http.StatusOK {
		t.Fatalf("fallback status=%d body=%v, want 200", code, fallback)
	}
	if fallback["status"] != string(RouterSelected) || fallback["selected"] != "tool.a" || fallback["stage"] != "local" {
		t.Fatalf("live SO failure decision=%v, want local fallback selecting tool.a", fallback)
	}
}

func TestR20RouteTestDerivesSignalsFromState(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	routerReset()
	t.Cleanup(routerReset)
	s, _ := dashboardTestServer(t)
	policy := DefaultRouterPolicy()
	policy.ContentSignals = []string{"safety"}
	for _, explicit := range []any{nil, map[string]any{}} {
		payload := routeTestPayload("please share my email address", false)
		payload["policy"] = policy
		if explicit != nil {
			payload["signals"] = explicit
		}
		var body map[string]any
		if code := postJSONTest(t, s.URL+"/api/router/v2/route-test", payload, &body); code != http.StatusOK {
			t.Fatalf("status=%d body=%v, want 200", code, body)
		}
		if body["status"] == string(RouterSelected) {
			t.Fatalf("route-test selected despite derived pii signal: %v", body)
		}
	}
}

// R21: Nace Drex (and providers like it) require Authorization: Bearer; the
// real System One call path only sent x-api-key while keytest/combo sent both.
func TestR21SOProviderSendsBearerAuth(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	routerReset()
	t.Cleanup(routerReset)
	cap := &headerCapture{body: `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95,"probabilities":{"yes":0.95,"no":0.05}}}}`}
	cfg := soConfig{endpoint: "https://console.nace.ai/v1/systemone", key: "nace_sk_test", client: &http.Client{Transport: cap}}
	cand := soCandidate{Name: "Nace Drex", Base: cfg.endpoint, Key: cfg.key, Model: "drex-max-v2"}
	q := soQuestion{Type: "choice", Instructions: "Sky is blue?", Criteria: map[string]string{"yes": "blue", "no": "not blue"}}
	d, ok := soAskCandidateWith(cfg, context.Background(), cand, "Sky is blue.", q, map[string]soQuestion{"gate": q}, time.Second)
	if !ok {
		t.Fatalf("remote System One call failed: %+v", d)
	}
	if got := cap.header.Get("Authorization"); got != "Bearer nace_sk_test" {
		t.Fatalf("Authorization = %q, want Bearer key", got)
	}
	if got := cap.header.Get("x-api-key"); got != "nace_sk_test" {
		t.Fatalf("x-api-key = %q, want key", got)
	}
}

// R22: HTTP MCP proxy matched upstream policy but never checked that server's
// AllowedTools. With two servers configured, a tool allowed only on the other
// server passed enforcingGate's union check and was forwarded to the wrong upstream.
func TestR22ProxyHTTPMCPToolAllowlistPerUpstream(t *testing.T) {
	var hits int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer up.Close()
	writeMCPPolicy(t, RouterPolicy{MCPServers: map[string]MCPPolicy{
		"local": {AllowedTools: []string{"read_file"}, AllowedHosts: []string{"127.0.0.1"}},
		"other": {AllowedTools: []string{"delete_repo"}, AllowedHosts: []string{"other.example"}},
	}})
	body := []byte(`{"jsonrpc":"2.0","id":22,"method":"tools/call","params":{"name":"local/delete_repo"}}`)
	res := proxyHTTP(context.Background(), up.URL, body, httptest.NewRequest(http.MethodPost, "/", nil))
	if !res.failed || !strings.Contains(string(res.body), "mcp_policy") {
		t.Fatalf("cross-server tool call not refused: %+v", res)
	}
	if hits != 0 {
		t.Fatalf("upstream contacted %d times despite per-server tool allowlist", hits)
	}
}

// R22b: Nace Drex returns valid SO bodies with evaluation_time_ms and
// request_id metadata; strict allowlists must accept them for combo and gate.
func TestR22SOProviderEchoFieldsAccepted(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	routerReset()
	t.Cleanup(routerReset)
	const body = `{"model":"drex-max-v2","answers":{"probe":{"type":"choice","choice":"yes","confidence":0.6077324625373275,"probabilities":{"yes":0.8038662312686637,"no":0.1961337687313362}},"gate":{"type":"choice","choice":"yes","confidence":0.95,"probabilities":{"yes":0.95,"no":0.05}}},"usage":{"input_tokens":92,"output_tokens":88},"evaluation_time_ms":141.4,"request_id":"req_61e7eb35f05161ad176fafa1e1d78fa9"}`
	if !validSOProbeBody([]byte(body)) {
		t.Fatal("validSOProbeBody rejected Nace Drex response with echo metadata")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	out := RunCombo([]ComboStep{{Name: "Nace Drex", Base: srv.URL + "/v1/systemone", Key: "k", Model: "drex-max-v2"}}, time.Second)
	if out.Winner != "Nace Drex" || len(out.Steps) == 0 || !out.Steps[0].OK {
		t.Fatalf("combo rejected Nace Drex response: %+v", out)
	}
	cfg := soConfig{endpoint: srv.URL + "/v1/systemone", key: "k", client: srv.Client()}
	q := soQuestion{Type: "choice", Instructions: "Sky is blue?", Criteria: map[string]string{"yes": "blue", "no": "not blue"}}
	d := askSOQOnceWith(cfg, `{"prompt":"Sky is blue."}`, q)
	if d.Reason == "so-degraded" || d.Choice != "yes" {
		t.Fatalf("gate rejected Nace Drex response: %+v", d)
	}
}

// R25: an explicit SO no-answer on the V2 router choice probe must be refused
// in enforcing mode instead of relaying tools/call unjudged.
func TestR25EnforcingV2NoulDenies(t *testing.T) {
	enforcingSO(t, `{"answers":{"gate":{"type":"noul","noul":1}}}`, nil)
	t.Setenv("WALSY_ROUTER_V2", "on")
	scopePath, err := RouterScopeConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveRouterScopeConfig(scopePath, RouterScopeConfigFile{Scopes: map[string]RouterScopeConfig{}}); err != nil {
		t.Fatal(err)
	}
	policyPath := filepath.Join(t.TempDir(), "policy.json")
	if err := SaveRouterPolicy(policyPath, DefaultRouterPolicy()); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WALSY_ROUTER_POLICY", policyPath)
	InvalidateLiveRouterPolicy()
	d := newDecisionBridge()
	req := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"tool-a","arguments":{},` +
		`"state":"classify this request","item":"intake.intent",` + explicitCaps + `}}`)
	resp, blocked := d.enforcingGate(req)
	if !blocked || !strings.Contains(string(resp), "no label at all") {
		t.Fatalf("enforcing V2 noul relayed: blocked=%v resp=%s", blocked, resp)
	}
}

// R26: enforcing V2 must also refuse router no_decision outcomes, not just
// noul/confirmation, or policy-filtered tools/call relays unjudged.
func TestR26EnforcingV2NoDecisionDenies(t *testing.T) {
	enforcingSO(t, `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`, nil)
	t.Setenv("WALSY_ROUTER_V2", "on")
	scopePath, err := RouterScopeConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveRouterScopeConfig(scopePath, RouterScopeConfigFile{Scopes: map[string]RouterScopeConfig{}}); err != nil {
		t.Fatal(err)
	}
	policy := DefaultRouterPolicy()
	policy.ContentSignals = []string{"pii"}
	policyPath := filepath.Join(t.TempDir(), "policy.json")
	if err := SaveRouterPolicy(policyPath, policy); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WALSY_ROUTER_POLICY", policyPath)
	InvalidateLiveRouterPolicy()
	d := newDecisionBridge()
	req := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"tool-a","arguments":{},` +
		`"state":"classify email address request","item":"intake.intent",` + explicitCaps + `}}`)
	resp, blocked := d.enforcingGate(req)
	if !blocked || !strings.Contains(string(resp), "router-v2-no_decision") {
		t.Fatalf("enforcing V2 no_decision relayed: blocked=%v resp=%s", blocked, resp)
	}
}

// R27: a shadow rollout must never take over the request. Guard failures
// (missing scope config here) are shadow no-decisions, not live denials.
func TestR27ShadowGuardFailureDoesNotAlterV1(t *testing.T) {
	var calls int32
	enforcingSO(t, `{"answers":{"gate":{"type":"choice","choice":"build","confidence":0.95,"probabilities":{"build":0.95,"answer":0.05}}}}`, &calls)
	t.Setenv("WALSY_ROUTER_V2", "on")
	policy := DefaultRouterPolicy()
	policy.Rollout.Mode = "shadow"
	policyPath := filepath.Join(t.TempDir(), "policy.json")
	if err := SaveRouterPolicy(policyPath, policy); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WALSY_ROUTER_POLICY", policyPath)
	InvalidateLiveRouterPolicy()
	d := newDecisionBridge()
	req := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"tool-a","arguments":{},` +
		`"state":"classify this request","item":"intake.intent",` + explicitCaps + `}}`)
	resp, blocked := d.enforcingGate(req)
	if blocked {
		t.Fatalf("shadow guard failure blocked request: %s", resp)
	}
	if got := atomic.LoadInt32(&calls); got == 0 {
		t.Fatal("V1 SO decision was skipped in shadow mode")
	}
}

// R28-1: caller-controlled permissions/scope/scopeHash reached SO unscrubbed.
func TestR28SOProjectionScrubsSecrets(t *testing.T) {
	got, err := soStateFromEnvelope(stateEnvelope{
		State:       "classify this request",
		Permissions: []string{"read_file", "Authorization: Bearer sk-permsecret123", "api_key=permsecret456"},
		Scope:       "work password=scopesecret",
		ScopeHash:   "hash api_key=hashsecret789",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"sk-permsecret123", "permsecret456", "scopesecret", "hashsecret789"} {
		if strings.Contains(got, leak) {
			t.Fatalf("projection leaked %q: %s", leak, got)
		}
	}
	if !strings.Contains(got, `"read_file"`) {
		t.Fatalf("plain permission lost: %s", got)
	}
}

// R28-2: PII minimization only covered the state text; request, criteria,
// evidence and permissions reached SO with card/phone/email intact.
func TestR28SOProjectionMinimizesPII(t *testing.T) {
	got, err := soStateFromEnvelope(stateEnvelope{
		State:       "classify this request",
		Request:     "card 5555555555554444 phone 555 123 45 67 email user@example.com",
		Criteria:    []string{"card 5555555555554444"},
		Evidence:    []string{"phone 555 123 45 67"},
		Permissions: []string{"email user@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"5555555555554444", "555 123 45 67", "user@example.com"} {
		if strings.Contains(got, leak) {
			t.Fatalf("projection leaked PII %q: %s", leak, got)
		}
	}
	if !strings.Contains(got, "[pii:card]") || !strings.Contains(got, "[pii:phone]") || !strings.Contains(got, "[pii:email]") {
		t.Fatalf("PII markers missing: %s", got)
	}
}

// R29-1: enforcing waits up to soEnforcingTimeout, so the advisory 200ms
// latency breaker tripped on healthy remote SO answers and blocked calls.
func TestR29EnforcingLatencyThresholdCoversSOBudget(t *testing.T) {
	rtr_setup(t)
	t.Setenv("WALSY_SO_MODE", "enforcing")
	t.Setenv("WALSY_SO_APPROVER", "test-approver")
	t.Setenv("WALSY_ROUTER_LATENCY_THRESHOLD_MS", "")
	routerReset()
	t.Cleanup(routerReset)
	for i := 0; i < 5; i++ {
		routerRecord("systemone", true, 600*time.Millisecond)
	}
	if routerBreakerOpen("systemone") {
		t.Fatalf("healthy enforcing latency opened breaker (threshold=%v)", routerState.latencyThreshold)
	}
	if routerState.latencyThreshold < soEnforcingTimeout {
		t.Fatalf("enforcing latency threshold %v below SO budget %v", routerState.latencyThreshold, soEnforcingTimeout)
	}
}
