package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// A cached admit must keep the live reason in the cell; "margin=1" was a
// placeholder that no margin ever produced.
func TestCachedAdmitKeepsLiveReason(t *testing.T) {
	live := routeResult{
		Decision: decPin, Reason: "so-admit", ConfBucket: "0.9",
		Label: "allow", LastDecision: soDecision{Choice: "yes", Conf: 0.9},
	}
	cell := cacheResult(live)
	if cell.Reason != "so-admit" {
		t.Fatalf("cached reason = %q, want so-admit", cell.Reason)
	}
	if got := cachedResult(cell); got.Reason != "cache-hit" || got.Decision != decPin {
		t.Fatalf("hit = %+v, want a cache-hit admit", got)
	}
}

func TestMaskedRelayFrameMasksSecrets(t *testing.T) {
	frame := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"write","arguments":{"api_key":"sk-live-1234567890","content":"hello"}}}`)
	got := string(maskedRelayFrame(frame))
	if strings.Contains(got, "sk-live-1234567890") {
		t.Fatalf("masked frame leaked the secret: %s", got)
	}
	if !strings.Contains(got, "hello") {
		t.Fatalf("masked frame dropped ordinary content: %s", got)
	}
	if got := string(maskedRelayFrame([]byte("not json"))); got != `{}` {
		t.Fatalf("undecodable frame = %q, want {}", got)
	}
}

func TestTraceSpanCorrelatesExchange(t *testing.T) {
	req := frame{ID: json.RawMessage(`7`), Raw: []byte(`{"jsonrpc":"2.0","id":7,"method":"tools/call"}`)}
	resp := frame{ID: json.RawMessage(`7`), Raw: []byte(`{"jsonrpc":"2.0","id":7,"result":{}}`)}
	trace, span := traceSpanFor(req, "decision")
	if trace == "" || span == "" {
		t.Fatal("empty trace/span")
	}
	if got := traceIDFor(resp); got != trace {
		t.Fatalf("response trace = %q, want %q", got, trace)
	}
	if other := spanIDFor(trace, req, "gate"); other == span {
		t.Fatal("different events must get different spans")
	}
}

func TestMetricCarriesPolicyVersion(t *testing.T) {
	var buf bytes.Buffer
	captureMetricOut(t, &buf)
	emitMetric(metric{Seq: 1, PID: 2, Decision: "passthrough"})
	var got map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("bad json: %v (%s)", err, buf.String())
	}
	if got["policy_version"] != policyVersion() {
		t.Fatalf("policy_version = %v, want %s", got["policy_version"], policyVersion())
	}
}

func TestReceiptPolicyAndTraceFieldsStayCanonical(t *testing.T) {
	old := receipt{Seq: 1, Nonce: "n", Prev: "p", Event: "decision", Source: "so",
		ResponseID: "none", GateKey: "g", Item: "i", Phase: "tools/call",
		Choice: "yes", AdmitDeny: "admit", Outcome: "so-admit", FrameID: "1", TS: "t"}
	oldBody, err := canonicalJSON(old)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(oldBody), "policy_version") || strings.Contains(string(oldBody), "trace_id") {
		t.Fatalf("empty labels must stay out of the canonical body: %s", oldBody)
	}
	rec := old
	rec.PolicyVersion = policyVersion()
	rec.TraceID = "0123456789abcdef0123456789abcdef"
	rec.SpanID = "0123456789abcdef"
	body, err := canonicalJSON(rec)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"policy_version":"`+policyVersion()+`"`) ||
		!strings.Contains(string(body), `"trace_id":"0123456789abcdef0123456789abcdef"`) {
		t.Fatalf("new labels missing from canonical body: %s", body)
	}
}

func TestInvalidMCPSessionIDHeader(t *testing.T) {
	for _, bad := range []string{"", "a b", "a\tb", "a\"b", "a,b", "a\\b", "a\x7fb", strings.Repeat("x", maxSessionIDLen+1)} {
		if validSessionID(bad) {
			t.Fatalf("accepted invalid Mcp-Session-Id %q", bad)
		}
	}
	if !validSessionID("sess-01.abc_def") {
		t.Fatal("rejected a valid Mcp-Session-Id")
	}
}

func TestTransportServerTimeoutFields(t *testing.T) {
	srv := newTransportServer("", http.NotFoundHandler(), httpWriteTimeout)
	if srv.ReadHeaderTimeout != httpReadHeaderTimeout ||
		srv.ReadTimeout != httpReadTimeout ||
		srv.WriteTimeout != httpWriteTimeout ||
		srv.IdleTimeout != httpIdleTimeout {
		t.Fatalf("server timeouts = %+v", srv)
	}
	if upstreamHTTPTimeout >= srv.WriteTimeout {
		t.Fatalf("upstream timeout %v >= write timeout %v", upstreamHTTPTimeout, srv.WriteTimeout)
	}
}

func TestRouterKeyRefExpiry(t *testing.T) {
	pool := NewRouterKeyRefPool()
	now := time.Unix(5000, 0)
	slots := routerKeySlots(2)
	pool.Burn("a", "0", now)
	pool.Burn("a", "1", now)
	if _, ok := pool.Select("a", slots, now.Add(time.Minute)); ok {
		t.Fatal("burned slots selected before expiry")
	}
	if slot, ok := pool.Select("a", slots, now.Add(5*time.Minute)); !ok || slot == "" {
		t.Fatal("burned slots never expired")
	}
}

func TestLocalFallbackEndToEnd(t *testing.T) {
	set := NewCandidateSet("fallback", []Candidate{
		{ID: "tool.a", Kind: CandidateTool, Name: "a", Available: true, Risk: "low"},
		{ID: "tool.b", Kind: CandidateTool, Name: "b", Available: true, Risk: "low"},
	})
	dec, err := SelectWithFallback(set, DefaultRouterPolicy(), "tools/call write a file",
		func([]Candidate) map[string]float64 { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if dec.Reason != "local_fallback" || dec.Stage != "local" || dec.JEVChoice == "" {
		t.Fatalf("fallback decision = %+v", dec)
	}
}

func TestLoadRouterReplayInputs(t *testing.T) {
	path := t.TempDir() + "/router-decisions.jsonl"
	rec := RouterDecision{
		Status: RouterSelected, Selected: "tool.b", Reason: "highest_score",
		Candidates: []string{"tool.a", "tool.b"}, Stage: "final",
		PolicyHash: DefaultRouterPolicy().Hash(),
	}
	if err := AppendRouterReceipt(path, rec); err != nil {
		t.Fatal(err)
	}
	inputs, err := LoadRouterReplayInputs(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(inputs) != 1 || inputs[0].Selected != "tool.b" || len(inputs[0].Candidates) != 2 {
		t.Fatalf("inputs = %+v", inputs)
	}
	replayed, err := inputs[0].Replay(DefaultRouterPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if replayed.Selected != "tool.b" {
		t.Fatalf("replayed selected = %q, want tool.b (%+v)", replayed.Selected, replayed)
	}
}

func TestLoadRouterReplayInputsRejectsTamperedChain(t *testing.T) {
	path := t.TempDir() + "/router-decisions.jsonl"
	if err := AppendRouterReceipt(path, RouterDecision{
		Status: RouterSelected, Selected: "tool.b", Candidates: []string{"tool.a", "tool.b"},
	}); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Replace(body, []byte(`"selected":"tool.b"`), []byte(`"selected":"tool.a"`), 1)
	if bytes.Equal(body, tampered) {
		t.Fatal("tamper point not found")
	}
	if err := os.WriteFile(path, tampered, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRouterReplayInputs(path); err == nil {
		t.Fatal("tampered chain loaded")
	}
}
