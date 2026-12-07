package app

// E2E decision-cache + router-context claim: one in-scope frame with promotion
// and final-support text must send one SO POST carrying gate + context probes
// in the same questions object; the identical replay must be a cache hit with
// no second POST and the same typed label.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type dcri_stub struct {
	srv    *httptest.Server
	mu     sync.Mutex
	bodies []map[string]any
}

func dcri_newStub(answer string) *dcri_stub {
	s := &dcri_stub{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		s.mu.Lock()
		s.bodies = append(s.bodies, body)
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answer)
	}))
	return s
}

func (s *dcri_stub) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.bodies)
}

func (s *dcri_stub) body(i int) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i < 0 || i >= len(s.bodies) {
		return nil
	}
	return s.bodies[i]
}

func dcri_env(t *testing.T, answer string) (*decisionBridge, *dcri_stub) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("WALSY_SO_ENDPOINT", "")
	t.Setenv("WALSY_ROUTER_DENY", "")
	t.Setenv("WALSY_ROUTER_RETRY_BUDGET", "1000000")
	t.Setenv("EVREN_API_KEY", "dcri-not-a-secret")
	routerReset()
	stub := dcri_newStub(answer)
	soConfigMu.Lock()
	old := soEndpoint
	soEndpoint = stub.srv.URL
	soConfigMu.Unlock()
	t.Cleanup(func() {
		soConfigMu.Lock()
		soEndpoint = old
		soConfigMu.Unlock()
		stub.srv.Close()
		routerReset()
	})
	return newDecisionBridge(), stub
}

// TestDcriE2EContextInjectionThenCacheHit pins both claims in one real flow:
// context support reaches the model in the first POST, and the replay reuses
// that decision without re-asking the model.
func TestDcriE2EContextInjectionThenCacheHit(t *testing.T) {
	d, stub := dcri_env(t, cch_answer(0.95))
	frame := cch_frame(1, "decide approval for final release gate", "")

	r1, dec1 := d.decideFrameDetailed(frame)
	cch_admitted(t, r1, "prime")
	if dec1.Choice != "yes" || dec1.Conf != 0.95 {
		t.Fatalf("prime typed decision = %+v, want yes/0.95", dec1)
	}
	if n := stub.count(); n != 1 {
		t.Fatalf("prime SO posts = %d, want 1", n)
	}

	body := stub.body(0)
	if body == nil {
		t.Fatal("prime SO POST body was not decoded")
	}
	questions, ok := body["questions"].(map[string]any)
	if !ok {
		t.Fatalf("SO POST has no questions object: %v", body)
	}
	for _, name := range []string{"gate", "go", "m1_approval", "final_complete"} {
		if _, ok := questions[name]; !ok {
			t.Fatalf("decision-support question %q missing from SO payload: %v", name, questions)
		}
	}
	for _, forbidden := range []string{"messages", "tasks"} {
		if _, ok := body[forbidden]; ok {
			t.Fatalf("SO payload split work into %q: %v", forbidden, body)
		}
	}
	stateText, _ := body["state"].(string)
	if !strings.Contains(stateText, "approval") || !strings.Contains(stateText, "final") {
		t.Fatalf("SO state lost the context it must judge: %q", stateText)
	}

	r2, dec2 := d.decideFrameDetailed(frame)
	if r2.Decision != decPin || r2.Reason != "cache-hit" {
		t.Fatalf("replay = decision=%q reason=%q, want pin/cache-hit", r2.Decision, r2.Reason)
	}
	if dec2.Choice != "yes" || r2.ConfBucket != "0.9" || dec2.Conf != 0.9 {
		t.Fatalf("cache hit lost typed decision: reason=%q bucket=%q dec=%+v", r2.Reason, r2.ConfBucket, dec2)
	}
	if n := stub.count(); n != 1 {
		t.Fatalf("replay SO posts = %d, want 1 (cache hit must not re-ask)", n)
	}
}
