package app

// Untagged behavioural proofs for the System One decision path. Every helper
// carries the d1_ prefix so it cannot collide with the flat package namespace.
// This file runs in the default suite: no build tag.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// d1Caps is the full opt-in set an enforcing frame needs to reach the SO layer.
const d1Caps = `"need_label":true,"no_scratch":true,"safe":true,"reversible":true,"authority":true,"calibrated":true,"opt_in":true,"phase":"before-model"`

// d1Stub is a real local System One endpoint. The choice is what the "model"
// answers; every request body is retained for wire assertions.
type d1Stub struct {
	choice string
	conf   float64
	status int

	url   string
	posts atomic.Int64
	mu    sync.Mutex
	seen  []string
}

func (s *d1Stub) handler(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	s.posts.Add(1)
	s.mu.Lock()
	s.seen = append(s.seen, string(b))
	s.mu.Unlock()
	if s.status != 0 {
		w.WriteHeader(s.status)
		return
	}
	_, _ = fmt.Fprintf(w, `{"answers":{"gate":{"type":"choice","choice":%q,"confidence":%v}}}`, s.choice, s.conf)
}

func (s *d1Stub) requests() int { return int(s.posts.Load()) }

func (s *d1Stub) bodies() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.seen, "\n")
}

// d1Hermetic pins HOME and every SO/budget knob before any router state is read.
func d1Hermetic(t *testing.T, mode, budget string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", mode)
	t.Setenv("EVREN_API_KEY", "d1-proof-key")
	t.Setenv("WALSY_SO_ENDPOINT", "")
	t.Setenv("WALSY_ROUTER_RETRY_BUDGET", budget)
	routerReset()
}

// d1Serve starts a real httptest SO endpoint and points the process's SO
// globals at it, so a decision POST is a real HTTP round trip.
func d1Serve(t *testing.T, choice string, conf float64) *d1Stub {
	t.Helper()
	s := &d1Stub{choice: choice, conf: conf}
	srv := httptest.NewServer(http.HandlerFunc(s.handler))
	s.url = srv.URL
	oldEndpoint, oldClient := soEndpoint, soClient
	soEndpoint, soClient = srv.URL, srv.Client()
	t.Cleanup(func() {
		soEndpoint, soClient = oldEndpoint, oldClient
		srv.Close()
	})
	return s
}

// d1Frame builds one tools/call JSON-RPC frame carrying the full capability set.
func d1Frame(id int, state string) []byte {
	return []byte(fmt.Sprintf(
		`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"state":%q,"item":"intake.scope","name":"d1_read","arguments":{"path":"d1.txt"},%s}}`,
		id, state, d1Caps))
}

// d1Decide drives the real checked decision hook with a session-pinned identity.
func d1Decide(t *testing.T, d *decisionBridge, frame []byte) (routeResult, soDecision) {
	t.Helper()
	ident, ok := d.refreshIdentityForSession("")
	if !ok {
		t.Fatal("refreshIdentityForSession refused an empty session id")
	}
	return d.decideFrameDetailedChecked(frame, ident)
}

// d1DecisionReq is the request body system1_decide hands to decideFull.
func d1DecisionReq(state string) []byte {
	b, _ := json.Marshal(map[string]any{
		"state": state, "phase": "before-model", "item": "intake.scope", "method": "tools/call",
		"need_label": true, "no_scratch": true, "safe": true, "reversible": true,
		"authority": true, "calibrated": true, "opt_in": true,
	})
	return b
}

// d1Bridge drives the real stdio interceptor; each call is one live session.
func d1Bridge(frames ...[]byte) ([]string, []string) {
	var in bytes.Buffer
	for _, f := range frames {
		in.Write(f)
		in.WriteByte('\n')
	}
	var clientOut, upstream bytes.Buffer
	bridgeStdio(&in, &clientOut, &upstream, strings.NewReader(""))
	split := func(text string) []string {
		text = strings.TrimSpace(text)
		if text == "" {
			return nil
		}
		return strings.Split(text, "\n")
	}
	return split(clientOut.String()), split(upstream.String())
}

// TestD1SORoutesDecision proves a real frame reaches the SO endpoint and the
// answer routes the decision, both through the checked frame hook and decideFull.
func TestD1SORoutesDecision(t *testing.T) {
	d1Hermetic(t, soModeAdvisory, "20")
	stub := d1Serve(t, "inside", 0.95)
	d := newDecisionBridge()
	frame := d1Frame(1, "d1-proof classify this request inside scope")

	r, dec := d1Decide(t, d, frame)
	if stub.requests() != 1 {
		t.Fatalf("SO POSTs = %d, want 1", stub.requests())
	}
	if r.Decision != decPin || r.Reason != "so-admit" || r.Label != "inside" {
		t.Fatalf("frame decision = %+v, want pin/so-admit/label=inside", r)
	}
	if dec.Choice != "inside" || dec.Conf != 0.95 {
		t.Fatalf("SO answer = %+v, want inside/0.95", dec)
	}
	if wire := stub.bodies(); !strings.Contains(wire, "d1-proof classify this request inside scope") {
		t.Fatalf("SO wire body did not carry the frame state: %q", wire)
	}

	// decideFull: the same hub, entered the way system1_decide enters it.
	before := stub.requests()
	r2, dec2 := newDecisionBridge().decideFull(d1DecisionReq("d1-proof classify this request inside scope"))
	if stub.requests() != before+1 {
		t.Fatalf("decideFull SO POSTs = %d, want %d", stub.requests(), before+1)
	}
	if r2.Decision != decPin || r2.Reason != "so-admit" || dec2.Choice != "inside" {
		t.Fatalf("decideFull = %+v / %+v, want pin/so-admit/inside", r2, dec2)
	}
}

// TestD1CacheShortCircuitsSecondSO proves a repeated identical decision is
// served from the local cache with no second SO POST.
func TestD1CacheShortCircuitsSecondSO(t *testing.T) {
	d1Hermetic(t, soModeAdvisory, "20")
	stub := d1Serve(t, "inside", 0.95)
	d := newDecisionBridge()
	frame := d1Frame(7, "d1-proof classify cache short circuit inside scope")

	first, _ := d1Decide(t, d, frame)
	if first.Reason != "so-admit" {
		t.Fatalf("first decision = %+v, want so-admit", first)
	}
	if stub.requests() != 1 {
		t.Fatalf("first decision SO POSTs = %d, want 1", stub.requests())
	}

	second, dec := d1Decide(t, d, frame)
	if stub.requests() != 1 {
		t.Fatalf("second identical decision made %d SO POSTs, want 1 (served from cache)", stub.requests())
	}
	if second.Reason != "cache-hit" || second.Decision != decPin {
		t.Fatalf("second decision = %+v, want cache-hit/pin", second)
	}
	if second.ConfBucket != "0.9" || dec.Choice != "inside" {
		t.Fatalf("cached answer = %+v / %+v, want bucket 0.9 label inside", second, dec)
	}
}

// TestD1ComboFalloverReturnsDecision proves the ordered failover loop skips a
// failing primary, skips an empty base, and still returns a decision.
func TestD1ComboFalloverReturnsDecision(t *testing.T) {
	d1Hermetic(t, soModeAdvisory, "20")
	dead := d1Serve(t, "inside", 0.95)
	dead.status = 500
	backup := d1Serve(t, "yes", 0.95)

	out := RunCombo([]ComboStep{
		{Name: "d1-primary", Base: dead.url + "/systemone", Key: "d1-primary-key"},
		{Name: "d1-backup", Base: backup.url + "/systemone", Key: "d1-backup-key"},
	}, 2*time.Second)
	if out.Winner != "d1-backup" {
		t.Fatalf("combo winner = %q, want d1-backup; steps = %+v", out.Winner, out.Steps)
	}
	if out.Tried != 2 || out.Rounds != 1 {
		t.Fatalf("combo tried=%d rounds=%d, want 2/1", out.Tried, out.Rounds)
	}
	if len(out.Steps) != 2 || out.Steps[0].OK || !out.Steps[1].OK {
		t.Fatalf("combo steps = %+v, want primary failed and backup ok", out.Steps)
	}
	if out.Steps[0].Status != "500 Internal Server Error" {
		t.Fatalf("primary status = %q, want 500 Internal Server Error", out.Steps[0].Status)
	}

	// An empty base is skipped without a request, then the next step answers.
	skip := RunCombo([]ComboStep{
		{Name: "d1-empty", Base: ""},
		{Name: "d1-backup", Base: backup.url + "/systemone"},
	}, 2*time.Second)
	if skip.Winner != "d1-backup" || skip.Steps[0].Status != "no_base" || skip.Steps[0].OK {
		t.Fatalf("empty-base combo = %+v, want d1-empty no_base then d1-backup win", skip)
	}
}

// TestD1PinIdentity proves the session identity pin is the SO endpoint+key hash.
func TestD1PinIdentity(t *testing.T) {
	d1Hermetic(t, soModeAdvisory, "20")
	stub := d1Serve(t, "inside", 0.95)
	d := newDecisionBridge()

	pin, endpoint := d.pinIdentity()
	if endpoint != stub.url {
		t.Fatalf("pinned endpoint = %q, want %q", endpoint, stub.url)
	}
	if len(pin) != 32 {
		t.Fatalf("pin length = %d, want 32", len(pin))
	}
	if !bytes.Equal(pin, soOracleIdentity()) {
		t.Fatalf("pin = %x, want soOracleIdentity() = %x", pin, soOracleIdentity())
	}
	var zero [32]byte
	if bytes.Equal(pin, zero[:]) {
		t.Fatal("pin is the zero hash; identity was not set")
	}
}

// TestD1ToolsDecideLiteralReplies pins toolsDecide's exact JSON, covering the
// admit, non-proceed, strict, timeout, unavailable, unknown and local branches.
func TestD1ToolsDecideLiteralReplies(t *testing.T) {
	d1Hermetic(t, soModeAdvisory, "20")
	const state = "the edit stays inside this repo"
	cases := []struct {
		name   string
		item   string
		state  string
		phase  string
		strict bool
		frame  []soDecision
		want   string
	}{
		{
			name: "admit", item: "intake.scope", state: state, phase: "before-model",
			frame: []soDecision{{Choice: "inside", Conf: 0.95}},
			want:  `{"item":"intake.scope","label":"inside","confidence":0.95,"admitted":true,"proceed_labels":["inside"],"action":"continue"}`,
		},
		{
			name: "non-proceed", item: "intake.scope", state: state, phase: "before-model",
			frame: []soDecision{{Choice: "outside", Conf: 0.9}},
			want:  `{"item":"intake.scope","label":"outside","confidence":0.9,"admitted":false,"proceed_labels":["inside"],"action":"BLOCK and ask the human","steer":"BLOCK and ask the human"}`,
		},
		{
			name: "strict-boundary", item: "intake.scope", state: state, phase: "before-model", strict: true,
			frame: []soDecision{{Choice: "inside", Conf: 0.8}},
			want:  `{"item":"intake.scope","label":"inside","confidence":0.8,"admitted":false,"proceed_labels":["inside"],"action":"continue","steer":"continue"}`,
		},
		{
			name: "timeout", item: "intake.scope", state: state, phase: "before-model",
			frame: []soDecision{{TimedOut: true}},
			want:  `{"error":"model timeout"}`,
		},
		{
			name: "unavailable", item: "intake.scope", state: state, phase: "before-model",
			frame: []soDecision{{}},
			want:  `{"error":"model unavailable or answer outside the item's label set"}`,
		},
		{
			name: "unknown-item", item: "d1.no.such.item", state: state, phase: "before-model",
			want: `{"error":"unknown item"}`,
		},
		{
			name: "local", item: "tools.pick", state: state, phase: "before-model",
			want: `{"item":"tools.pick","admitted":false,"steer":"decide locally, no model call","local":true}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := toolsDecide(tc.item, tc.state, tc.phase, tc.strict, tc.frame...)
			if got != tc.want {
				t.Fatalf("toolsDecide = %s, want %s", got, tc.want)
			}
		})
	}

	// Live path: no frame-level answer, so toolsDecide makes the SO call itself.
	stub := d1Serve(t, "inside", 0.95)
	want := `{"item":"intake.scope","label":"inside","confidence":0.95,"admitted":true,"proceed_labels":["inside"],"action":"continue"}`
	if got := toolsDecide("intake.scope", state, "before-model", false); got != want {
		t.Fatalf("live toolsDecide = %s, want %s", got, want)
	}
	if stub.requests() != 1 {
		t.Fatalf("live toolsDecide SO POSTs = %d, want 1", stub.requests())
	}
}

// TestD1BridgeStdioPostsToSO proves the real stdio bridge POSTs to SO for an
// in-scope frame and forwards it when the answer admits.
func TestD1BridgeStdioPostsToSO(t *testing.T) {
	d1Hermetic(t, soModeEnforcing, "20")
	stub := d1Serve(t, "inside", 0.95)

	replies, forwarded := d1Bridge(d1Frame(3, "d1-proof classify inside scope via the real bridge"))
	if len(forwarded) != 1 || !strings.Contains(forwarded[0], `"id":3`) {
		t.Fatalf("forwarded = %q, want the one in-scope frame", forwarded)
	}
	if len(replies) != 0 {
		t.Fatalf("client replies = %q, want none for an admitted enforcing frame", replies)
	}
	if stub.requests() != 1 {
		t.Fatalf("SO POSTs = %d, want 1", stub.requests())
	}
	if !strings.Contains(stub.bodies(), "via the real bridge") {
		t.Fatalf("SO wire body missing the frame state: %q", stub.bodies())
	}
}
