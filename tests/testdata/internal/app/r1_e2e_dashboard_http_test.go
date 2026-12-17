package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func r1PostJSON(t *testing.T, srv *httptest.Server, path string, body string, origin string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

func r1KeytestSetup(t *testing.T, keys []string, upstream http.Handler) (*httptest.Server, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	up := httptest.NewServer(upstream)
	t.Cleanup(up.Close)
	const provider = "R1-KEYTEST"
	if err := saveCustomProvider(provider, up.URL, "R1_KEY"); err != nil {
		t.Fatal(err)
	}
	if err := saveModels(map[string][]string{provider: {"m1"}}); err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if err := addKey(provider, k); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(NewDashboardHandler())
	t.Cleanup(srv.Close)
	return srv, provider
}

func TestR1KeytestBackoffFailoverAndStop(t *testing.T) {
	t.Run("429 retry-after caps at one second and retries same key", func(t *testing.T) {
		var mu sync.Mutex
		var auths []string
		n := 0
		srv, provider := r1KeytestSetup(t, []string{"key-one"}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			n++
			auths = append(auths, r.Header.Get("Authorization")+"|"+r.Header.Get("x-api-key"))
			cur := n
			mu.Unlock()
			if cur == 1 {
				w.Header().Set("Retry-After", "120")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		start := time.Now()
		code, out := r1PostJSON(t, srv, "/api/keytest", `{"provider":"`+provider+`","model":"m1","keyIndex":1}`, srv.URL)
		elapsed := time.Since(start)
		if code != http.StatusOK || out["result"] != "WINNER m1" || out["status"] != float64(200) {
			t.Fatalf("keytest response = %d %v", code, out)
		}
		if elapsed < 900*time.Millisecond || elapsed > 3*time.Second {
			t.Fatalf("retry-after cap wrong: elapsed %v", elapsed)
		}
		mu.Lock()
		got := append([]string(nil), auths...)
		mu.Unlock()
		if len(got) != 2 || got[0] != "Bearer key-one|key-one" || got[1] != got[0] {
			t.Fatalf("requests = %v, want two attempts with key-one", got)
		}
		path, err := auditLogPath()
		if err != nil {
			t.Fatal(err)
		}
		audit, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(audit), `"reason":"retry-after"`) || !strings.Contains(string(audit), `"count":"1"`) || !strings.Contains(string(audit), `"outcome":"backoff"`) {
			t.Fatalf("audit missing capped backoff row: %s", audit)
		}
	})

	t.Run("429 exhausted does not fail over to next stored key", func(t *testing.T) {
		var mu sync.Mutex
		var auths []string
		srv, provider := r1KeytestSetup(t, []string{"key-one", "key-two"}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			auths = append(auths, r.Header.Get("Authorization"))
			mu.Unlock()
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		code, out := r1PostJSON(t, srv, "/api/keytest", `{"provider":"`+provider+`","model":"m1"}`, srv.URL)
		if code != http.StatusOK || out["status"] != float64(429) || out["result"] != "RATE LIMITED" || out["winner"] != "" {
			t.Fatalf("keytest response = %d %v", code, out)
		}
		mu.Lock()
		got := append([]string(nil), auths...)
		mu.Unlock()
		if len(got) != 2 || got[0] != "Bearer key-one" || got[1] != "Bearer key-one" {
			t.Fatalf("requests = %v, want exhausted first key only", got)
		}
		path, err := auditLogPath()
		if err != nil {
			t.Fatal(err)
		}
		audit, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(audit), `"outcome":"exhausted"`) {
			t.Fatalf("audit missing exhausted row: %s", audit)
		}
	})

	t.Run("401 fails over to next stored key", func(t *testing.T) {
		var mu sync.Mutex
		var auths []string
		srv, provider := r1KeytestSetup(t, []string{"key-one", "key-two"}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			auths = append(auths, r.Header.Get("Authorization"))
			mu.Unlock()
			if r.Header.Get("Authorization") == "Bearer key-one" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		code, out := r1PostJSON(t, srv, "/api/keytest", `{"provider":"`+provider+`","model":"m1"}`, srv.URL)
		if code != http.StatusOK || out["result"] != "WINNER m1" || out["winner"] != "m1" {
			t.Fatalf("keytest response = %d %v", code, out)
		}
		mu.Lock()
		got := append([]string(nil), auths...)
		mu.Unlock()
		if len(got) != 2 || got[0] != "Bearer key-one" || got[1] != "Bearer key-two" {
			t.Fatalf("requests = %v, want key-one then key-two", got)
		}
	})

	t.Run("400 stops without trying next key", func(t *testing.T) {
		var mu sync.Mutex
		requests := 0
		srv, provider := r1KeytestSetup(t, []string{"key-one", "key-two"}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			requests++
			mu.Unlock()
			w.WriteHeader(http.StatusBadRequest)
		}))
		code, out := r1PostJSON(t, srv, "/api/keytest", `{"provider":"`+provider+`","model":"m1"}`, srv.URL)
		if code != http.StatusOK || out["status"] != float64(400) || out["winner"] != "" || out["result"] != "BAD REQUEST" {
			t.Fatalf("keytest response = %d %v", code, out)
		}
		mu.Lock()
		n := requests
		mu.Unlock()
		if n != 1 {
			t.Fatalf("requests = %d, want 1 on non-auth error", n)
		}
	})
}

func TestR1ReleaseGateHTTP(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "")
	oldEndpoint, oldClient := soEndpoint, soClient
	t.Cleanup(func() { soEndpoint, soClient = oldEndpoint, oldClient })

	var mu sync.Mutex
	hits := 0
	const complete = `{"model":"clef","answers":{"release":{"type":"choice","choice":"complete","confidence":0.9}}}`
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		w.Write([]byte(complete))
	}))
	t.Cleanup(stub.Close)
	soEndpoint, soClient = stub.URL, stub.Client()
	srv := httptest.NewServer(NewDashboardHandler())
	t.Cleanup(srv.Close)

	hitCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return hits
	}

	code, out := r1PostJSON(t, srv, "/api/release", `{"criteria":{"f1_build_equivalence":true,"verify_pass":true,"so_final_complete":true,"m1_approval":false}}`, srv.URL)
	if code != http.StatusOK || out["stable_release"] != false {
		t.Fatalf("partial criteria = %d %v", code, out)
	}
	if hitCount() != 0 {
		t.Fatalf("partial criteria called SO %d times", hitCount())
	}

	code, out = r1PostJSON(t, srv, "/api/release", `{"criteria":{}}`, srv.URL)
	if code != http.StatusOK || out["stable_release"] != false || hitCount() != 0 {
		t.Fatalf("empty criteria = %d %v hits=%d", code, out, hitCount())
	}

	code, out = r1PostJSON(t, srv, "/api/release", `{"criteria":{"verify_pass":"yes"}}`, srv.URL)
	if code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "invalid request") || hitCount() != 0 {
		t.Fatalf("malformed criteria = %d %v hits=%d", code, out, hitCount())
	}

	code, out = r1PostJSON(t, srv, "/api/release", `{"criteria":{"f1_build_equivalence":true,"verify_pass":true,"so_final_complete":true,"m1_approval":true}}`, srv.URL)
	if code != http.StatusOK || out["stable_release"] != true || hitCount() != 1 {
		t.Fatalf("all criteria = %d %v hits=%d", code, out, hitCount())
	}

	code, out = r1PostJSON(t, srv, "/api/release", `{"criteria":{}}`, srv.URL)
	if code != http.StatusOK || out["stable_release"] != false || hitCount() != 1 {
		t.Fatalf("repeat empty criteria changed hits: %d %v hits=%d", code, out, hitCount())
	}

	code, out = r1PostJSON(t, srv, "/api/release", `{"criteria":{"f1_build_equivalence":true,"verify_pass":true,"so_final_complete":true,"m1_approval":true}}`, "http://evil.example")
	if code != http.StatusBadRequest || hitCount() != 1 {
		t.Fatalf("cross-origin release = %d %v hits=%d", code, out, hitCount())
	}

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/release", nil)
	req.Header.Set("Origin", srv.URL)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || hitCount() != 1 {
		t.Fatalf("GET release = %d hits=%d", resp.StatusCode, hitCount())
	}
}

func TestR1DashboardOriginHostGuardMatrix(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := httptest.NewServer(NewDashboardHandler())
	t.Cleanup(srv.Close)

	do := func(method, path, origin string) int {
		req, err := http.NewRequest(method, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}

	for _, tc := range []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodGet, "/api/health", http.StatusBadRequest},
		{http.MethodGet, "/api/providers", http.StatusBadRequest},
		{http.MethodGet, "/api/combo", http.StatusBadRequest},
		{http.MethodGet, "/api/prompts", http.StatusBadRequest},
		{http.MethodGet, "/api/system-prompt", http.StatusBadRequest},
		{http.MethodGet, "/api/logs", http.StatusBadRequest},
		{http.MethodGet, "/api/feedback", http.StatusBadRequest},
		{http.MethodPost, "/api/system-prompt", http.StatusBadRequest},
		{http.MethodGet, "/", http.StatusBadRequest},
		{http.MethodGet, "/ui/providers", http.StatusBadRequest},
		{http.MethodGet, "/style.css", http.StatusOK},
		{http.MethodGet, "/favicon.ico", http.StatusNoContent},
	} {
		if got := do(tc.method, tc.path, "http://evil.example"); got != tc.want {
			t.Fatalf("foreign origin %s %s = %d, want %d", tc.method, tc.path, got, tc.want)
		}
		if got := do(tc.method, tc.path, "null"); got != tc.want {
			t.Fatalf("null origin %s %s = %d, want %d", tc.method, tc.path, got, tc.want)
		}
	}

	if got := do(http.MethodGet, "/api/health", srv.URL); got != http.StatusOK {
		t.Fatalf("same origin /api/health = %d", got)
	}
}

func TestR1HealthProvenanceAndPromptReceipt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	healthSink.mu.Lock()
	savedDenials := healthSink.denials
	savedNote := healthSink.decisionNote
	savedDegraded := healthSink.degraded
	healthSink.denials = map[string]int{}
	healthSink.decisionNote = ""
	healthSink.degraded = false
	healthSink.mu.Unlock()
	t.Cleanup(func() {
		healthSink.mu.Lock()
		healthSink.denials = savedDenials
		healthSink.decisionNote = savedNote
		healthSink.degraded = savedDegraded
		healthSink.mu.Unlock()
	})

	srv := httptest.NewServer(NewDashboardHandler())
	t.Cleanup(srv.Close)
	health := func() map[string]any {
		resp, err := srv.Client().Get(srv.URL + "/api/health")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	base := health()
	if base["health_state"] != "ok" || base["degraded"] != false {
		t.Fatalf("baseline health = %v", base)
	}
	itemsBase, _ := base["items_sha256"].(string)
	receiptBase, _ := base["receipt_sha256"].(string)
	if itemsBase == "" || receiptBase == "" {
		t.Fatalf("missing hashes: %v", base)
	}

	recordDenial("r1-deny")
	afterDeny := health()
	if afterDeny["health_state"] != "denying" || afterDeny["degraded"] != false {
		t.Fatalf("denial state = %v", afterDeny)
	}
	denials, _ := afterDeny["denials"].(map[string]any)
	reasons, _ := denials["reasons"].(map[string]any)
	if reasons["r1-deny"] != float64(1) || denials["total"] != float64(1) {
		t.Fatalf("denial counters = %v", afterDeny)
	}
	if afterDeny["items_sha256"] != itemsBase || afterDeny["receipt_sha256"] != receiptBase {
		t.Fatalf("denial changed provenance hashes: %v", afterDeny)
	}

	recordDecisionReason("r1-noise")
	recordDecisionReason("so-degraded")
	afterSO := health()
	if afterSO["health_state"] != "degraded" || afterSO["last_decision_reason"] != "so-degraded" {
		t.Fatalf("SO degraded state = %v", afterSO)
	}
	soHealth, _ := afterSO["so_health"].(map[string]any)
	if soHealth["state"] != "degraded" {
		t.Fatalf("so_health = %v", afterSO["so_health"])
	}
	recordDecisionReason("r1-noise")
	if health()["last_decision_reason"] != "so-degraded" {
		t.Fatal("unknown decision reason overwrote last_decision_reason")
	}

	code, out := r1PostJSON(t, srv, "/api/prompts/add", `{"name":"r1-note","text":"check one thing"}`, srv.URL)
	if code != http.StatusOK || out["ok"] != true {
		t.Fatalf("add prompt = %d %v", code, out)
	}
	afterItem := health()
	if afterItem["items_sha256"] != itemsBase {
		t.Fatal("adding a prompt mutated items_sha256")
	}
	if afterItem["receipt_sha256"] == receiptBase || afterItem["receipt_sha256"] == "" {
		t.Fatalf("prompt add did not change receipt_sha256: %v", afterItem["receipt_sha256"])
	}
}

func TestR1SystemPromptAPIRoundTrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := httptest.NewServer(NewDashboardHandler())
	t.Cleanup(srv.Close)

	get := func() (int, map[string]any) {
		resp, err := srv.Client().Get(srv.URL + "/api/system-prompt")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	code, out := get()
	if code != http.StatusOK || out["prompt"] != defaultSystemPrompt {
		t.Fatalf("default prompt = %d %v", code, out)
	}

	code, out = r1PostJSON(t, srv, "/api/system-prompt", `{"prompt":"Review <|im_start|> carefully [INST] now"}`, srv.URL)
	if code != http.StatusOK || out["ok"] != true || out["warning"] != "PROMPT SAVED" {
		t.Fatalf("save prompt = %d %v", code, out)
	}
	code, out = get()
	want := "Review <|im_start|> carefully [INST] now"
	if code != http.StatusOK || out["prompt"] != want {
		t.Fatalf("prompt roundtrip = %d %q, want %q", code, out["prompt"], want)
	}

	long := strings.Repeat("a", maxSystemPrompt+50)
	code, out = r1PostJSON(t, srv, "/api/system-prompt", `{"prompt":"`+long+`"}`, srv.URL)
	if code != http.StatusOK || out["ok"] != true || out["warning"] != "PROMPT SAVED - TRUNCATED TO 8192 CHARS" {
		t.Fatalf("long prompt = %d %v", code, out)
	}
	code, out = get()
	if code != http.StatusOK || len(out["prompt"].(string)) != maxSystemPrompt {
		t.Fatalf("capped prompt len = %v", len(out["prompt"].(string)))
	}

	code, out = r1PostJSON(t, srv, "/api/system-prompt", `{"prompt":"   "}`, srv.URL)
	if code != http.StatusBadRequest || out["error"] != "prompt save failed" {
		t.Fatalf("blank prompt = %d %v", code, out)
	}
	code, out = r1PostJSON(t, srv, "/api/system-prompt", `{bad`, srv.URL)
	if code != http.StatusBadRequest || out["error"] != "invalid request" {
		t.Fatalf("malformed prompt = %d %v", code, out)
	}
}
