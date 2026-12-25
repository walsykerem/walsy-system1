package app

// E2E decision-cache hit calibration. Real decisionBridge + real route + real
// transport against a loopback httptest System One stub. No real SO call, no
// key read, no process restart. Every assertion is about the *reachable* hit
// ceiling: identical state -> hit, volatile-only difference -> hit, semantic
// difference -> miss, and no volatile field or key reordering may fabricate a
// hit across genuinely different states.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const cch_caps = `"need_label":true,"no_scratch":true,"safe":true,` +
	`"reversible":true,"authority":true,"calibrated":true,` +
	`"opt_in":true,"phase":"before-model"`

type cch_stub struct {
	srv    *httptest.Server
	mu     sync.Mutex
	posts  int
	answer string
}

func cch_newStub(answer string) *cch_stub {
	s := &cch_stub{answer: answer}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

func (s *cch_stub) serve(w http.ResponseWriter, r *http.Request) {
	_, _ = io.ReadAll(io.LimitReader(r.Body, 1<<20))
	s.mu.Lock()
	s.posts++
	answer := s.answer
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, answer)
}

func (s *cch_stub) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.posts
}

func (s *cch_stub) setAnswer(a string) {
	s.mu.Lock()
	s.answer = a
	s.mu.Unlock()
}

// cch_env returns a real bridge wired to a loopback SO stub. Every global it
// touches is restored on cleanup so co-located agents are unaffected.
func cch_env(t *testing.T, answer string) (*decisionBridge, *cch_stub) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("WALSY_SO_ENDPOINT", "")
	t.Setenv("WALSY_ROUTER_DENY", "")
	t.Setenv("WALSY_ROUTER_RETRY_BUDGET", "1000000")
	t.Setenv("EVREN_API_KEY", "cch-calib-not-a-secret")
	routerReset()
	stub := cch_newStub(answer)
	old := soEndpoint
	soEndpoint = stub.srv.URL
	t.Cleanup(func() {
		soEndpoint = old
		stub.srv.Close()
		routerReset()
	})
	return newDecisionBridge(), stub
}

func cch_answer(conf float64) string {
	b, _ := json.Marshal(map[string]any{
		"model": "clef",
		"answers": map[string]any{"gate": map[string]any{
			"type":          "choice",
			"choice":        "yes",
			"confidence":    conf,
			"probabilities": map[string]float64{"yes": conf, "no": 1 - conf},
		}},
	})
	return string(b)
}

// cch_frame builds an in-scope initialize frame. extra is appended verbatim
// inside params, e.g. `,"timestamp":1,"session_id":"s-1"`.
func cch_frame(id int, state, extra string) []byte {
	s, _ := json.Marshal(state)
	return []byte(`{"jsonrpc":"2.0","id":` + strconv.Itoa(id) +
		`,"method":"initialize","params":{"state":` + string(s) + `,` + cch_caps + extra + `}}`)
}

func cch_admitted(t *testing.T, r routeResult, what string) {
	t.Helper()
	if r.Decision != decPin || !r.Covered {
		t.Fatalf("%s: not admitted: decision=%q reason=%q covered=%v", what, r.Decision, r.Reason, r.Covered)
	}
}

func cch_hitRate(hits, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(hits) / float64(total)
}

// Hit rate on an identical-state reload loop: after the priming admit, every
// replay must be a strict cache hit with zero extra SO POSTs.
func TestCchIdenticalReloadHitRate(t *testing.T) {
	d, stub := cch_env(t, cch_answer(0.95))
	frame := cch_frame(1, "classify the release risk", "")
	r1 := d.decideFrame(frame)
	cch_admitted(t, r1, "prime")
	if stub.count() != 1 {
		t.Fatalf("prime POSTs = %d, want 1", stub.count())
	}

	const n = 500
	hits := 0
	for i := 0; i < n; i++ {
		r := d.decideFrame(frame)
		if r.Reason == "cache-hit" && r.Decision == decPin {
			hits++
			continue
		}
		t.Fatalf("replay %d missed: decision=%q reason=%q label=%q", i, r.Decision, r.Reason, r.Label)
	}
	rate := cch_hitRate(hits, n)
	t.Logf("CALIB identical reload: hits=%d/%d rate=%.4f posts=%d key=%s",
		hits, n, rate, stub.count(), gateKey(frame, soCapability()))
	if stub.count() != 1 {
		t.Fatalf("identical reload POSTs = %d, want 1", stub.count())
	}
	if hits != n {
		t.Fatalf("identical reload hit rate = %.4f, want 1.0", rate)
	}
}

// Volatile-only perturbation of a sibling field must still hit: the stripped
// field never enters the key. The volatile keys must be present as siblings on
// both sides (see TestCchNestedVolatileContainer for the container nuance).
func TestCchVolatilePerturbationHitRate(t *testing.T) {
	d, stub := cch_env(t, cch_answer(0.95))
	primed := `,"timestamp":1,"session_id":"s-1","client":"claude","request_id":"r-1",` +
		`"msg_ref":"m-1","tool_call_id":"t-1","date":"2020-01-01"`
	base := cch_frame(1, "classify the release risk", primed)
	cch_admitted(t, d.decideFrame(base), "prime")
	if stub.count() != 1 {
		t.Fatalf("prime POSTs = %d, want 1", stub.count())
	}

	variants := []string{
		`,"timestamp":987654321,"session_id":"s-2","client":"cursor","request_id":"r-2",` +
			`"msg_ref":"m-2","tool_call_id":"t-2","date":"2026-12-01"`,
		`,"time":"now","message_id":"mid-9","client_name":"windsurf","session-id":"weird",` +
			`"tool_result":"x","client_id":"cid","messageRef":"mr"`,
		`,"ts":0,"sessionId":"S","msgId":"M","requestId":"R","msgref":"z","date":"d"`,
	}
	hits := 0
	for i, v := range variants {
		r := d.decideFrame(cch_frame(100+i, "classify the release risk", v))
		if r.Reason != "cache-hit" || r.Decision != decPin {
			t.Errorf("volatile variant %d missed: decision=%q reason=%q", i, r.Decision, r.Reason)
			continue
		}
		hits++
	}
	rate := cch_hitRate(hits, len(variants))
	t.Logf("CALIB volatile-perturbed: hits=%d/%d rate=%.4f posts=%d", hits, len(variants), rate, stub.count())
	if hits != len(variants) {
		t.Fatalf("volatile hit rate = %.4f, want 1.0", rate)
	}
	if stub.count() != 1 {
		t.Fatalf("volatile variants POSTs = %d, want 1", stub.count())
	}
}

// A volatile keyword is stripped case/separator-insensitively (normKey), and a
// nested object holding only volatile siblings collapses to {} on both sides.
func TestCchNestedVolatileContainer(t *testing.T) {
	if canonicalState(`{"a":1,"meta":{"timestamp":5,"session_id":"x"}}`) !=
		canonicalState(`{"a":1,"meta":{"timestamp":6,"session_id":"y"}}`) {
		t.Fatal("nested volatile siblings were not stripped")
	}
	if canonicalState(`{"a":1,"TimeStamp":5}`) != canonicalState(`{"a":1}`) {
		t.Fatal("volatile key not matched in normalized form")
	}
	// Documented ceiling: a container present on one side only is NOT equal,
	// because the surviving empty object changes the key. Report-only probe.
	oneSide := canonicalState(`{"a":1}`)
	other := canonicalState(`{"a":1,"meta":{"timestamp":5}}`)
	t.Logf("CALIB nested-volatile-only-container: no-container==with-container? %v", oneSide == other)
}

// Key reordering and equivalent numeric spellings must alias to one cell.
func TestCchKeyReorderAndNumericAliasHitRate(t *testing.T) {
	d, stub := cch_env(t, cch_answer(0.95))
	base := `{"state":"classify the release risk","alpha":1,"beta":2,"n":1,` + cch_caps + `}`
	baseFrame := cch_frameRaw(1, base)
	cch_admitted(t, d.decideFrame(baseFrame), "prime")
	if stub.count() != 1 {
		t.Fatalf("prime POSTs = %d, want 1", stub.count())
	}

	equivalents := []string{
		`{"n":1,"beta":2,"alpha":1,"state":"classify the release risk",` + cch_caps + `}`,
		`{"beta":2,"state":"classify the release risk","n":1e0,"alpha":1,` + cch_caps + `}`,
		`{"alpha":1,"n":1.0,"state":"classify the release risk","beta":2,` + cch_caps + `}`,
	}
	hits := 0
	for i, s := range equivalents {
		r := d.decideFrame(cch_frameRaw(50+i, s))
		if r.Reason != "cache-hit" || r.Decision != decPin {
			t.Errorf("equivalent %d missed: decision=%q reason=%q", i, r.Decision, r.Reason)
			continue
		}
		hits++
	}
	rate := cch_hitRate(hits, len(equivalents))
	t.Logf("CALIB reorder+numeric alias: hits=%d/%d rate=%.4f posts=%d", hits, len(equivalents), rate, stub.count())
	if hits != len(equivalents) || stub.count() != 1 {
		t.Fatalf("reorder/numeric alias rate=%.4f posts=%d, want 1.0/1", rate, stub.count())
	}
}

// cch_frameRaw wraps a full state JSON (string + sibling fields) as a frame.
func cch_frameRaw(id int, stateJSON string) []byte {
	return []byte(`{"jsonrpc":"2.0","id":` + strconv.Itoa(id) +
		`,"method":"initialize","params":` + stateJSON + `}`)
}

// Genuinely different states must each take a fresh SO round-trip; a wrong
// cell would be a false hit.
func TestCchDifferentStateMissRate(t *testing.T) {
	d, stub := cch_env(t, cch_answer(0.95))
	states := []string{
		"classify the release risk",
		"classify the deploy window",
		"label the support ticket",
		"score the fraud signal",
		"rank the search result",
		"route the billing question",
		"triage the incident severity",
		"decide the merge gate",
		"moderate the chat message",
		"gate the tool call",
		"classify the journal entry",
		"label the customer intent",
	}
	for i, s := range states {
		r := d.decideFrame(cch_frame(i+1, s, ""))
		if r.Reason == "cache-hit" {
			t.Fatalf("state %q false hit across different states: %+v", s, r)
		}
		cch_admitted(t, r, "different "+s)
	}
	posts := stub.count()
	// One POST per distinct state, plus any retry the router admits (should be none).
	t.Logf("CALIB genuinely different: distinct=%d posts=%d cache-hit-rate=%.4f",
		len(states), posts, cch_hitRate(0, len(states)))
	if posts != len(states) {
		t.Fatalf("different-state POSTs = %d, want %d (no false hit, no coalescing)", posts, len(states))
	}
}

// The explicit no-false-hit proof: volatile perturbation and key reordering
// must land on the SAME cell (with the SAME label), while a semantic change
// must land on a DIFFERENT cell served by a fresh admission.
func TestCchNoFalseHitVolatileOrReorder(t *testing.T) {
	d, stub := cch_env(t, cch_answer(0.9))
	aJSON := `{"state":"classify the release risk","alpha":1,"beta":2,` +
		`"timestamp":1,"session_id":"s-1",` + cch_caps + `}`
	aJSON2 := `{"beta":2,"session_id":"s-2","state":"classify the release risk","timestamp":999,"alpha":1,` + cch_caps + `}`
	bJSON := `{"state":"classify the deploy window","alpha":1,"beta":2,"timestamp":2,"session_id":"s-1",` + cch_caps + `}`

	// Compare the two A spellings and the B spelling through the public frame path.
	if gateKey(cch_frameRaw(1, aJSON), soCapability()) != gateKey(cch_frameRaw(2, aJSON2), soCapability()) {
		t.Fatal("volatile+reorder changed the gate key (false miss)")
	}
	if gateKey(cch_frameRaw(1, aJSON), soCapability()) == gateKey(cch_frameRaw(3, bJSON), soCapability()) {
		t.Fatal("semantic change collapsed to the same gate key (false hit)")
	}

	ra := d.decideFrame(cch_frameRaw(1, aJSON))
	cch_admitted(t, ra, "A")
	if stub.count() != 1 {
		t.Fatalf("A POSTs = %d, want 1", stub.count())
	}
	ra2 := d.decideFrame(cch_frameRaw(2, aJSON2))
	if ra2.Reason != "cache-hit" || ra2.Label != ra.Label ||
		ra2.LastDecision.Choice != ra.LastDecision.Choice {
		t.Fatalf("A' should hit A's cell with A's exact label: got reason=%q label=%q choice=%q want label=%q choice=%q",
			ra2.Reason, ra2.Label, ra2.LastDecision.Choice, ra.Label, ra.LastDecision.Choice)
	}
	if stub.count() != 1 {
		t.Fatalf("A' POSTs = %d, want 1 (no re-ask)", stub.count())
	}
	rb := d.decideFrame(cch_frameRaw(3, bJSON))
	if rb.Reason == "cache-hit" {
		t.Fatal("B served from A's cell: false hit across different states")
	}
	cch_admitted(t, rb, "B")
	if stub.count() != 2 {
		t.Fatalf("B POSTs = %d, want 2 (B must re-ask)", stub.count())
	}
}

// Probe: the canonical string appends foldAlias(c) after the exact form, so a
// case/unicode-alias variant can never equal the exact form. Audit the key-size
// cost and the reachable alias ceiling; assert the exact-form reachable rule.
func TestCchAliasFoldingReachableCeiling(t *testing.T) {
	exact := canonicalState(`{"s":"AbC","n":1}`)
	lower := canonicalState(`{"s":"abc","n":1}`)
	t.Logf("CALIB alias: exact==lower? %v (exact.len=%d lower.len=%d)",
		exact == lower, len(exact), len(lower))
	if exact == lower {
		t.Log("alias folding is effective: case variants share a cell")
	} else {
		t.Log("alias folding is NOT reachable through canonicalState: exact form leads the key")
	}
	// foldAlias itself is deterministic and folds a case orbit to one rep.
	if foldAlias("AbC") != foldAlias("abc") || foldAlias("ABC") != foldAlias("abc") {
		t.Fatalf("foldAlias not case-insensitive: %q %q %q", foldAlias("AbC"), foldAlias("abc"), foldAlias("ABC"))
	}
	// The stated ceiling: byte-identical canonical form only. Any case change
	// is a miss by construction.
	if exact == "" || lower == "" {
		t.Fatal("canonicalState returned empty")
	}
}

// Direct canonNumber audit: equivalent numeric spellings collapse, distinct
// large integers do not, and exponent sign/letter handling is recorded.
func TestCchCanonNumberForms(t *testing.T) {
	equal := [][2]string{
		{"1", "1.0"}, {"1", "1e0"}, {"1", "1.00"}, {"1", "1E0"},
		{"10", "1e1"}, {"10", "10.0e0"}, {"10", "100e-1"},
		{"0", "-0"}, {"0", "0.0"}, {"0", "0e5"},
	}
	for _, p := range equal {
		if canonNumber(p[0]) != canonNumber(p[1]) {
			t.Errorf("canonNumber(%q)=%q != canonNumber(%q)=%q", p[0], canonNumber(p[0]), p[1], canonNumber(p[1]))
		}
	}
	if canonNumber("9007199254740992") == canonNumber("9007199254740993") {
		t.Fatal("distinct large integers collapsed")
	}
	t.Logf("CALIB canonNumber: 1=%q 1e0=%q 1E0=%q 100e-1=%q 1e+2=%q 100=%q",
		canonNumber("1"), canonNumber("1e0"), canonNumber("1E0"), canonNumber("100e-1"), canonNumber("1e+2"), canonNumber("100"))
}

// Shard spread over a large key population and the per-shard size ceiling.
func TestCchShardDistributionAndCeiling(t *testing.T) {
	const keys = 80000
	counts := [8]int{}
	for i := 0; i < keys; i++ {
		h := sha256.Sum256([]byte("cch-shard-" + strconv.Itoa(i)))
		counts[h[0]&7]++
	}
	min, max := counts[0], counts[0]
	for _, n := range counts {
		if n < min {
			min = n
		}
		if n > max {
			max = n
		}
	}
	spread := float64(max-min) / float64(keys)
	t.Logf("CALIB shard spread: counts=%v min=%d max=%d spread=%.4f", counts, min, max, spread)
	if spread > 0.01 {
		t.Fatalf("shard spread %.4f too wide (max=%d min=%d)", spread, max, min)
	}

	// Capacity: one decisionCache keeps at most cacheCapacity cells and evicts LRU.
	dc := newDecisionCache()
	for i := 0; i < cacheCapacity+200; i++ {
		dc.store(fmt.Sprintf("k%05d", i), cachedDecision{Choice: "yes", Reason: "margin=1"})
	}
	if dc.ll.Len() != cacheCapacity || len(dc.idx) != cacheCapacity {
		t.Fatalf("capacity not enforced: ll=%d idx=%d cap=%d", dc.ll.Len(), len(dc.idx), cacheCapacity)
	}
	if _, ok := dc.idx["k00000"]; ok {
		t.Fatal("oldest cell survived eviction")
	}
	if _, ok := dc.idx[fmt.Sprintf("k%05d", cacheCapacity+199)]; !ok {
		t.Fatal("newest cell was evicted")
	}
	t.Logf("CALIB capacity: kept=%d cap=%d evictedLru=%d", len(dc.idx), cacheCapacity, cacheCapacity+200-cacheCapacity)
}

// Sharded cache honours the per-shard ceiling and the warm map stays bounded.
func TestCchShardedCeilingAndWarmBound(t *testing.T) {
	c := newShardedCache()
	for i := 0; i < 8*cacheCapacity+1500; i++ {
		h := sha256.Sum256([]byte("cch-alloc-" + strconv.Itoa(i)))
		c.store(h, cachedDecision{Choice: "yes"})
	}
	total := 0
	for _, s := range c.shards {
		s.mu.Lock()
		n := s.ll.Len()
		if m := len(s.idx); m != n {
			t.Errorf("shard idx=%d ll=%d", m, n)
		}
		s.mu.Unlock()
		if n > cacheCapacity {
			t.Fatalf("shard exceeded cap: %d > %d", n, cacheCapacity)
		}
		total += n
	}
	if total > 8*cacheCapacity {
		t.Fatalf("total cells %d > %d", total, 8*cacheCapacity)
	}
	c.warmMu.Lock()
	warmN := len(c.warmHits)
	c.warmMu.Unlock()
	t.Logf("CALIB sharded ceiling: total=%d max=%d warmHits=%d", total, 8*cacheCapacity, warmN)
}

// Report the key sizes for a representative state.
func TestCchKeySize(t *testing.T) {
	state := `{"state":"classify the release risk with a longish description of the change",` +
		`"alpha":{"beta":[1,2,3,{"gamma":"delta"}]},"timestamp":1,"session_id":"s",` + cch_caps + `}`
	frame := cch_frameRaw(1, state)
	k := gateKeyBytes(frame, soCapability())
	hexKey := hex.EncodeToString(k[:])
	t.Logf("CALIB key size: sha256=%d bytes hexlen=%d canonicalLen(frame)=%d canonicalLen(state)=%d",
		len(k), len(hexKey), len(canonicalState(string(frame))), len(canonicalState(state)))
	if len(hexKey) != 64 || len(k) != 32 {
		t.Fatalf("gate key not 32 bytes: %d (%q)", len(k), hexKey)
	}
}

// normKey separator/case normalization, exercised directly.
func TestCchNormKey(t *testing.T) {
	groups := [][]string{
		{"session_id", "session-id", "sessionID", "Session Id", "SESSION_ID"},
		{"clientName", "client_name", "CLIENT-NAME"},
	}
	for _, g := range groups {
		want := normKey(g[0])
		for _, s := range g[1:] {
			if got := normKey(s); got != want {
				t.Errorf("normKey(%q)=%q != normKey(%q)=%q", s, got, g[0], want)
			}
		}
	}
	// Every volatile key must match its own normalized form.
	vs := make([]string, 0, len(volatileKeys))
	for k := range volatileKeys {
		vs = append(vs, k)
	}
	sort.Strings(vs)
	for _, k := range vs {
		if !volatileKeys[normKey(k)] {
			t.Errorf("volatile key %q not stable under normKey", k)
		}
	}
	t.Logf("CALIB normKey: %d volatile keys normalized-stable", len(vs))
}

// TestCchLargeIntGateKeyPrecision is the regression pin for the unwrapParams
// UseNumber fix (decision_bridge.go:578-591). Two int64 values that float64
// cannot tell apart must occupy different cells, so the second frame is asked
// upstream instead of being served from the first one's cell. The same value in
// a different spelling must still share a cell.
func TestCchLargeIntGateKeyPrecision(t *testing.T) {
	d, stub := cch_env(t, cch_answer(0.95))
	mk := func(id int, n string) []byte {
		return cch_frameRaw(id, `{"state":"classify the release risk","n":`+n+","+cch_caps+`}`)
	}

	// Exact round-trip through the gate key: distinct ints separate, one value
	// keeps one key regardless of spelling.
	k993 := gateKey(mk(1, "9007199254740993"), soCapability())
	k992 := gateKey(mk(1, "9007199254740992"), soCapability())
	k993f := gateKey(mk(1, "9007199254740993.0"), soCapability())
	if k993 == k992 {
		t.Fatalf("distinct int64 values share a gate key %s (float64 round-trip before hashing)", k993)
	}
	if k993 != k993f {
		t.Fatalf("same value spelled 1e0-style changed the gate key: %s vs %s", k993, k993f)
	}
	if canonicalState(`{"n":9007199254740993}`) == canonicalState(`{"n":9007199254740992}`) {
		t.Fatal("canonicalState collapsed two distinct int64 values")
	}
	if canonicalState(`{"n":9007199254740993}`) != canonicalState(`{"n":9007199254740993.0}`) {
		t.Fatal("canonicalState split one value across two spellings")
	}

	// E2E through the real bridge: prime ...993, then send ...992.
	cch_admitted(t, d.decideFrame(mk(1, "9007199254740993")), "prime")
	if stub.count() != 1 {
		t.Fatalf("prime POSTs = %d, want 1", stub.count())
	}
	r := d.decideFrame(mk(2, "9007199254740992"))
	if r.Reason == "cache-hit" {
		t.Fatalf("9007199254740992 served from 9007199254740993's cell: false hit")
	}
	cch_admitted(t, r, "distinct int")
	if stub.count() != 2 {
		t.Fatalf("distinct int POSTs = %d, want 2 (must re-ask upstream)", stub.count())
	}
	same := d.decideFrame(mk(3, "9007199254740993.0"))
	if same.Reason != "cache-hit" || stub.count() != 2 {
		t.Fatalf("same value spelled with a fraction must hit: reason=%q posts=%d", same.Reason, stub.count())
	}
	t.Logf("CALIB large-int: distinct-int hit=false posts=2 ; same-value-spelling hit=true key=%s", k993)
}

// TestCchReferentFoldTradeoff pins the foldKeyState boundary: polite/article
// rephrasing and the redundant "this same" collocation must stay hits, while a
// demonstrative swap names a different referent and must miss.
func TestCchReferentFoldTradeoff(t *testing.T) {
	probes := []struct {
		name             string
		prime, rephrased string
		wantHit          bool
	}{
		{"polite", "classify the release risk", "please kindly classify the release risk", true},
		{"article", "classify the release risk", "classify release risk", true},
		{"this-same-collocation", "classify the release risk", "classify this same release risk", true},
		{"demonstrative-referent", "decide this option", "decide that option", false},
	}
	safeHits, safeTotal, refMisses, refTotal := 0, 0, 0, 0
	for _, p := range probes {
		d, stub := cch_env(t, cch_answer(0.95))
		prime := cch_frameRaw(1, `{"state":"`+p.prime+`","n":7,`+cch_caps+`}`)
		alt := cch_frameRaw(2, `{"state":"`+p.rephrased+`","n":7,`+cch_caps+`}`)
		cch_admitted(t, d.decideFrame(prime), p.name+" prime")
		got := d.decideFrame(alt)
		hit := got.Reason == "cache-hit"
		if hit && stub.count() != 1 {
			t.Fatalf("%s: hit but posts=%d want 1", p.name, stub.count())
		}
		if !hit {
			cch_admitted(t, got, p.name+" rephrase")
		}
		t.Logf("CALIB referent fold: %-22s hit=%-5v want=%-5v posts=%d", p.name, hit, p.wantHit, stub.count())
		if hit != p.wantHit {
			t.Fatalf("%s: hit=%v want=%v (%q vs %q)", p.name, hit, p.wantHit, p.prime, p.rephrased)
		}
		if p.wantHit {
			safeHits++
			safeTotal++
		} else {
			safeTotal++
			refTotal++
			if !hit {
				refMisses++
			}
		}
	}
	t.Logf("CALIB referent fold group: rephrase hits=%d/%d, referent changes correctly missed=%d/%d",
		safeHits, safeTotal-refTotal, refMisses, refTotal)
}

// TestCchCanonicalStateExactForm pins the canonical string to its exact form:
// the dead foldAlias(c) suffix is gone, so the string equals the reference
// encoding byte for byte and case variants still stay distinct.
func TestCchCanonicalStateExactForm(t *testing.T) {
	reference := func(s string) string {
		var v any
		dec := json.NewDecoder(strings.NewReader(s))
		dec.UseNumber()
		if err := dec.Decode(&v); err != nil {
			return "raw:" + encString(s)
		}
		var b strings.Builder
		encodeCanon(stripVolatile(v), &b)
		return "v1:" + b.String()
	}
	for _, s := range []string{
		`{"s":"AbC","n":1}`,
		`{"b":2,"a":1,"timestamp":123,"session_id":"s-1"}`,
		`{bad json`,
	} {
		got, want := canonicalState(s), reference(s)
		if got != want {
			t.Fatalf("canonicalState(%q) = %q, want exact form %q (alias suffix must be gone)", s, got, want)
		}
		t.Logf("CALIB canonical bytes: exact=%d old-with-suffix=%d", len(got), len(got)+1+len(foldAlias(got)))
	}
	if canonicalState(`{"s":"AbC"}`) == canonicalState(`{"s":"abc"}`) {
		t.Fatal("case variants collapsed: canonicalState must keep them distinct")
	}
	if canonicalState(`{"s":"AbC"}`)+"\x00"+foldAlias(canonicalState(`{"s":"AbC"}`)) ==
		canonicalState(`{"s":"abc"}`)+"\x00"+foldAlias(canonicalState(`{"s":"abc"}`)) {
		t.Fatal("case variants were already equal with the old suffix; removal is not a no-op probe")
	}
}

func TestFix14HysteresisAdmitSurvivesCacheHit(t *testing.T) {
	d, stub := w28_env(t, w28_answer(0.87), 0)
	frame := w28_frame(1, "fix14 hysteresis first", "")
	w28_admitted(t, d.decideFrame(frame))
	stub.setAnswer(w28_answer(0.79))

	cached := d.decideFrame(frame)
	if cached.Decision != decPin || cached.Reason != "cache-hit" || !cached.Covered || cached.Abstained {
		t.Fatalf("cached admit = %s", w28_signature(cached))
	}
	if got := stub.count(); got != 1 {
		t.Fatalf("SO POSTs = %d, want 1 (replay served from cache)", got)
	}
	unrelated := d.decideFrame(w28_frame(2, "fix14 hysteresis second", ""))
	if unrelated.Decision == decPin || unrelated.Reason == "so-admit-hysteresis" {
		t.Fatalf("unrelated low-conf request promoted: %s", w28_signature(unrelated))
	}
}

func TestFix14HysteresisDoesNotPromoteUnrelatedRequest(t *testing.T) {
	d, stub := w28_env(t, w28_answer(0.87), 0)
	w28_admitted(t, d.decideFrame(w28_frame(1, "fix14 hysteresis first", "")))
	stub.setAnswer(w28_answer(0.79))

	frame := w28_frame(2, "fix14 hysteresis second", "")
	live := d.decideFrame(frame)
	if live.Decision == decPin || live.Reason == "so-admit-hysteresis" {
		t.Fatalf("unrelated request promoted by hysteresis: %s", w28_signature(live))
	}
	cached := d.decideFrame(frame)
	if cached.Decision != live.Decision || cached.Reason != live.Reason ||
		cached.Covered != live.Covered || cached.Abstained != live.Abstained ||
		cached.ConfBucket != live.ConfBucket || cached.Label != live.Label ||
		cached.Steer != live.Steer {
		t.Fatalf("cached replay = %s, live = %s", w28_signature(cached), w28_signature(live))
	}
	if got := stub.count(); got != 2 {
		t.Fatalf("SO POSTs = %d, want 2", got)
	}
}

func TestFix14ClaimIgnoresUnrelatedLivePID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv(dashboardOpenOptOut, "1")

	path, err := mcpInstanceClaimPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	const stale = `{"pid":1,"claimed_at":1}`
	if err := os.WriteFile(path, []byte(stale), 0600); err != nil {
		t.Fatal(err)
	}

	claim, claimPath, err := claimMCPInstance()
	if err != nil {
		t.Fatalf("claimMCPInstance error = %v, want takeover of stale unrelated claim", err)
	}
	if claimPath != path || claim.PID != os.Getpid() {
		t.Fatalf("claim = %+v path=%q, want self claim at %q", claim, claimPath, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) == stale {
		t.Fatal("instance.json still holds the stale unrelated claim")
	}

	self := `{"pid":` + strconv.Itoa(os.Getpid()) + `,"claimedAt":3}`
	if err := os.WriteFile(path, []byte(self), 0600); err != nil {
		t.Fatal(err)
	}
	claim, claimPath, err = claimMCPInstance()
	if !errors.Is(err, errMCPInstanceLive) {
		t.Fatalf("claimMCPInstance error = %v, want %v", err, errMCPInstanceLive)
	}
	if claimPath != path || claim.PID != os.Getpid() {
		t.Fatalf("claim = %+v path=%q, want reported live owner at %q", claim, claimPath, path)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != self {
		t.Fatalf("instance.json = %q, want unchanged %q", data, self)
	}
}

func TestLoopSimCacheHitKeepsTypedLabelAndSteer(t *testing.T) {
	stub := w25_env(t, soModeAdvisory)
	stub.setReply(loopChoiceReply("build", 0.9, 0.9))
	d := newDecisionBridge()

	first, decFirst := d.decideFrameDetailed(loopFrame(1, "loop sim cache one"))
	second, decSecond := d.decideFrameDetailed(loopFrame(2, "loop sim cache one"))

	if stub.count() != 1 {
		t.Fatalf("SO POST count = %d, want 1 for two identical decisions", stub.count())
	}
	if first.Reason != "so-admit" || second.Reason != "cache-hit" {
		t.Fatalf("reasons = %q then %q, want so-admit then cache-hit", first.Reason, second.Reason)
	}
	for i, r := range []routeResult{first, second} {
		if r.Decision != decPin || !r.Covered || r.Label != "build" || r.Steer != "continue" {
			t.Fatalf("decision %d = %+v, want pinned build/continue", i, r)
		}
	}
	if decFirst.Choice != "build" || decFirst.Conf != 0.9 {
		t.Fatalf("live typed decision = %+v, want build/0.9", decFirst)
	}
	if decSecond.Choice != "build" || decSecond.Conf != 0.9 {
		t.Fatalf("cached typed decision = %+v, want build/0.9", decSecond)
	}
}

func TestLoopSimDistinctStateNoCacheCollision(t *testing.T) {
	stub := w25_env(t, soModeAdvisory)
	d := newDecisionBridge()

	stub.setReply(loopChoiceReply("build", 0.9, 0.9))
	first, decFirst := d.decideFrameDetailed(loopFrame(1, "loop sim state one"))
	stub.setReply(loopChoiceReply("chat", 0.9, 0.9))
	second, decSecond := d.decideFrameDetailed(loopFrame(2, "loop sim state two"))

	if stub.count() != 2 {
		t.Fatalf("SO POST count = %d, want 2 for two distinct states", stub.count())
	}
	if first.Label != "build" || decFirst.Choice != "build" {
		t.Fatalf("first decision = %+v/%+v, want build", first, decFirst)
	}
	if second.Label != "chat" || decSecond.Choice != "chat" {
		t.Fatalf("second decision = %+v/%+v, want chat", second, decSecond)
	}
	if second.Reason != "registry-nonproceed" || second.Steer != "hand to main LLM" {
		t.Fatalf("second route = %+v, want registry-nonproceed with chat steer", second)
	}
}

func TestLoopSimLowConfidenceAbstainStable(t *testing.T) {
	stub := w25_env(t, soModeAdvisory)
	stub.setReply(loopChoiceReply("build", 0.6, 0.55))
	d := newDecisionBridge()

	first, decFirst := d.decideFrameDetailed(loopFrame(1, "loop sim low confidence"))
	second, decSecond := d.decideFrameDetailed(loopFrame(2, "loop sim low confidence"))

	if stub.count() != 1 {
		t.Fatalf("SO POST count = %d, want 1 for two identical weak decisions", stub.count())
	}
	for i, r := range []routeResult{first, second} {
		if r.Reason != "so-low-conf" || !r.Abstained || r.Label != "build" || r.Steer != "continue" {
			t.Fatalf("abstain %d = %+v, want stable build/continue", i, r)
		}
	}
	if decFirst.Choice != "build" || decSecond.Choice != "build" {
		t.Fatalf("typed choices = %q then %q, want build on both", decFirst.Choice, decSecond.Choice)
	}
}

func TestLoopSimConcurrentRepeatsSinglePost(t *testing.T) {
	stub := w25_env(t, soModeAdvisory)
	stub.setReply(loopChoiceReply("build", 0.9, 0.9))
	d := newDecisionBridge()

	const n = 16
	results := make([]routeResult, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r, _ := d.decideFrameDetailed(loopFrame(i+1, "loop sim concurrent repeat"))
			results[i] = r
		}(i)
	}
	wg.Wait()

	if stub.count() != 1 {
		t.Fatalf("SO POST count = %d, want 1 for %d concurrent repeats", stub.count(), n)
	}
	for i, r := range results {
		if r.Label != "build" || r.Steer != "continue" {
			t.Fatalf("concurrent decision %d = %+v, want build/continue", i, r)
		}
	}
}

func TestLoopSimModeFlipFailOpenVsFailClosed(t *testing.T) {
	for _, tc := range []struct {
		mode    string
		wantDec string
	}{
		{soModeAdvisory, decPass},
		{soModeEnforcing, decDeny},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			loopStatusEnv(t, tc.mode, 500)
			r := newDecisionBridge().decideFrame(loopPlainFrame(1, "loop sim degraded oracle"))
			if r.Reason != "so-degraded" || r.Decision != tc.wantDec || !r.Abstained {
				t.Fatalf("%s degraded decision = %+v, want %s/so-degraded/abstain", tc.mode, r, tc.wantDec)
			}
			if tc.mode == soModeEnforcing && !strings.Contains(r.Steer, "SO unavailable") {
				t.Fatalf("enforcing steer = %q, want explicit block text", r.Steer)
			}
		})
	}
}

func loopChoiceReply(choice string, conf, top float64) string {
	other := "chat"
	if choice == "chat" {
		other = "build"
	}
	b, _ := json.Marshal(map[string]any{"model": "clef", "answers": map[string]any{"gate": map[string]any{
		"type": "choice", "choice": choice, "confidence": conf,
		"probabilities": map[string]float64{choice: top, other: 1 - top},
	}}})
	return string(b)
}

func loopFrame(id int, state string) []byte {
	return w25_frame("tools/call", id, fmt.Sprintf(`"item":"intake.intent","state":%q,%s`, state, w25_caps))
}

func loopPlainFrame(id int, state string) []byte {
	return w25_frame("tools/call", id, fmt.Sprintf(`"state":%q,%s`, state, w25_caps))
}

func loopStatusEnv(t *testing.T, mode string, status int) {
	t.Helper()
	w25_env(t, mode)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	soEndpoint = srv.URL
}

func loopWaitReceipts(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(rcp_lines(t)) >= n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("receipts = %d, want >= %d", len(rcp_lines(t)), n)
}

func loopReceipts(t *testing.T) []receipt {
	t.Helper()
	lines := rcp_lines(t)
	out := make([]receipt, 0, len(lines))
	for _, line := range lines {
		var r receipt
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatalf("receipt line: %v", err)
		}
		out = append(out, r)
	}
	return out
}

// Untagged behavioural proofs for the System One decision path. Every helper
// carries the d1_ prefix so it cannot collide with the flat package namespace.
// This file runs in the default suite: no build tag.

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
	if strings.Contains(string(b), `"probe"`) {
		_, _ = fmt.Fprintf(w, `{"answers":{"probe":{"type":"choice","choice":"yes","confidence":%v}}}`, s.conf)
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
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeRouterConfig(t, home, "")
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

// TestReceiptHashChain proves the persisted chain links every receipt: a
// recomputation from the first line must reproduce each recorded head.
func TestReceiptHashChain(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	c := &receiptChain{}
	h1, err := c.appendReceipt(receipt{Event: "decision", Decision: decPin, Reason: "so-admit", Method: "tools/call"})
	if err != nil {
		t.Fatal(err)
	}
	h2, err := c.appendReceipt(receipt{Event: "decision", Decision: decPass, Reason: "so-no"})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, routerDir, "receipt.chain")
	di, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0700 {
		t.Fatalf("receipt dir perm = %o, want 700", di.Mode().Perm())
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0600 {
		t.Fatalf("receipt file perm = %o, want 600", fi.Mode().Perm())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
	if len(lines) != 2 {
		t.Fatalf("receipt lines = %d, want 2", len(lines))
	}
	var prev []byte
	for i, line := range lines {
		var r receipt
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatal(err)
		}
		if r.ResponseID != "none" {
			t.Fatalf("receipt %d response_id = %q, want none", i, r.ResponseID)
		}
		if r.Nonce == "" || r.Seq != i+1 || r.Prev != hex.EncodeToString(prev) {
			t.Fatalf("receipt %d bad nonce/seq/prev: %+v", i, r)
		}
		body, err := canonicalJSON(r)
		if err != nil {
			t.Fatal(err)
		}
		sum := chainHash(prev, body)
		want := []string{h1, h2}[i]
		if hex.EncodeToString(sum[:]) != want {
			t.Fatalf("receipt %d chain head mismatch: recomputed %x, stored %s", i, sum, want)
		}
		prev = sum[:]
	}
	if bytes.Contains(raw, []byte("NEVER")) || bytes.Contains(raw, []byte("audit.jsonl")) {
		t.Fatal("receipt chain leaked a fabricated id or audit.jsonl name")
	}
}

// TestYC7Requires: Requires is a local-only declaration and must never reach
// the wire. No shipped producer emits untrusted_text/tool_output, so SO calls
// are NOT gated on it.
func TestYC7Requires(t *testing.T) {
	b, err := json.Marshal(soQuestion{Type: "choice", Instructions: "pick", Criteria: map[string]string{"yes": "go"}, Requires: []string{"untrusted_text", "tool_output"}})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("requires")) || bytes.Contains(b, []byte("untrusted_text")) || bytes.Contains(b, []byte("tool_output")) {
		t.Fatalf("Requires leaked onto the SO wire: %s", b)
	}
	// A normal decision item never gains a Requires gate: SO calls go through.
	q := decisionItem{Gate: true, Q: decisionQ{Instructions: "pick", Labels: map[string]string{"yes": "go"}}}.question()
	qb, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(qb, []byte("requires")) || bytes.Contains(qb, []byte("untrusted_text")) || bytes.Contains(qb, []byte("tool_output")) {
		t.Fatalf("decision item question gated SO on Requires: %s", qb)
	}
}

// TestYC8StrictDecode rejects duplicate/case-variant keys, two documents, an
// oversized frame and unknown top-level keys instead of last-wins parsing.
func TestYC8StrictDecode(t *testing.T) {
	cases := map[string]string{
		"duplicate":    `{"answers":{},"answers":{}}`,
		"case-variant": `{"answers":{},"ANSWERS":{}}`,
		"two-docs":     `{"answers":{}} {"answers":{}}`,
		"unknown":      `{"answers":{},"routed_model":"other"}`,
	}
	for name, raw := range cases {
		if _, err := strictObject([]byte(raw), 1<<20, map[string]bool{"model": true, "answers": true, "usage": true}); err == nil {
			t.Errorf("%s: strict SO decode accepted %s", name, raw)
		}
	}
	if _, err := strictObject([]byte(`{"answers":{},"model":"clef"}`), 1<<20, map[string]bool{"model": true, "answers": true, "usage": true}); err != nil {
		t.Fatalf("valid SO answer rejected: %v", err)
	}
	if _, err := strictObject(bytes.Repeat([]byte("a"), 1<<20), 1<<20, nil); err == nil {
		t.Fatal("oversized SO body accepted")
	}
	if _, err := decodeFrame([]byte(`{"method":"x","METHOD":"y"}`)); err == nil {
		t.Fatal("decodeFrame accepted a case-variant duplicate key")
	}
	d := &decisionBridge{}
	r := d.decideFrame(bytes.Repeat([]byte("x"), maxHTTPFrame+16))
	if !r.Passthrough || r.Reason != "frame-too-large" {
		t.Fatalf("oversized frame decision = %+v, want passthrough frame-too-large", r)
	}
	if _, err := decodeFrame([]byte(`{"method":"x","params":{"pad":"` + strings.Repeat("a", 2<<20) + `"}}`)); err != nil {
		t.Fatalf("valid 2 MiB frame rejected by decodeFrame: %v", err)
	}
}

// TestFA5PreflightAdvisory: preflight is a shadow. It can add a source-tagged
// metric/audit line after the real decision, but cannot change that decision.
func TestFA5PreflightAdvisory(t *testing.T) {
	resetRouterForTest(t)
	p := preflightVerdict{Reason: "so-pending", Ambiguous: true}
	real := routeResult{Decision: decPin, Reason: "so-admit", Covered: true, ConfBucket: "0.9"}
	var buf bytes.Buffer
	captureMetricOut(t, &buf)
	recordPreflight(p, real, newPreflightCalibration())
	if real.Decision != decPin || real.Reason != "so-admit" || !real.Covered || real.ConfBucket != "0.9" {
		t.Fatalf("preflight mutated the real decision: %+v", real)
	}
	if !strings.Contains(buf.String(), `"source":"preflight"`) {
		t.Fatalf("shadow metric missing source=preflight: %s", buf.String())
	}
	if strings.Contains(buf.String(), `"confidence"`) {
		t.Fatalf("raw confidence leaked into metric: %s", buf.String())
	}
	path := filepath.Join(os.Getenv("HOME"), routerDir, routerAuditName)
	audit, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(audit, []byte(`"source":"preflight"`)) {
		t.Fatalf("shadow audit missing source field: %s", audit)
	}
}

// TestSkipReceiptNamesLayer0: named Layer 0/static outcomes are never chained
// as SO decisions, and emitting them writes no receipt file.
func TestSkipReceiptNamesLayer0(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, r := range []routeResult{
		passResult("layer0-scope", false), passResult("layer0-static", false),
		{Reason: "registry-local"}, {Reason: "ledger-complete"}, {Passthrough: true},
	} {
		if receiptWorthy(r) {
			t.Fatalf("named layer0/static result was receipt-worthy: %+v", r)
		}
	}
	d := &decisionBridge{chain: &receiptChain{}}
	d.emitReceipt(passResult("layer0-static", false), "tools/call", "read_file")
	if _, err := os.Stat(filepath.Join(home, routerDir, "receipt.chain")); !os.IsNotExist(err) {
		t.Fatalf("receipt written for a named layer0 result: %v", err)
	}
	if !receiptWorthy(routeResult{Decision: decPin, Reason: "so-admit"}) {
		t.Fatal("a real SO admit was not receipt-worthy")
	}

	// M4: a relayed pass chains as pass, a refusal as deny; every non-admit
	// is never chained as a deny.
	d = &decisionBridge{chain: &receiptChain{}}
	d.emitReceiptDetailed(passResult("so-degraded", true), "tools/call", "read_file",
		receiptDetails{Force: true})
	d.emitReceiptDetailed(routeResult{Decision: decDeny, Reason: "unread-write"},
		"tools/call", "write_file", receiptDetails{Force: true})
	lines := w03_receiptLines(t, home)
	if len(lines) != 2 {
		t.Fatalf("want 2 chained receipts, got %d", len(lines))
	}
	var relayed, refused receipt
	if err := json.Unmarshal([]byte(lines[0]), &relayed); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &refused); err != nil {
		t.Fatal(err)
	}
	if relayed.AdmitDeny != "pass" || relayed.Outcome != "so-degraded" {
		t.Fatalf("relayed abstain chained as %q/%q", relayed.AdmitDeny, relayed.Outcome)
	}
	if refused.AdmitDeny != "deny" {
		t.Fatalf("refusal chained as %q", refused.AdmitDeny)
	}

	// H2: AdmitDeny, Outcome, Item, GateKey and LatencyMS are signed, so a
	// tampered receipt no longer verifies.
	d = &decisionBridge{chain: &receiptChain{}}
	d.oraclePin = []byte("h2-signing-pin")
	signed := receipt{Event: "decision", Decision: decPin, Reason: "so-admit", AdmitDeny: "admit",
		Outcome: "so-admit", Item: "read_file", GateKey: "aabb", LatencyMS: 42}
	signed.Signature = d.receiptSignature(signed)
	if !d.receiptSignatureValid(signed) {
		t.Fatal("freshly signed receipt did not verify")
	}
	for _, tamper := range []func(r *receipt){
		func(r *receipt) { r.AdmitDeny = "deny" },
		func(r *receipt) { r.Outcome = "so-no" },
		func(r *receipt) { r.Item = "write_file" },
		func(r *receipt) { r.GateKey = "ccdd" },
		func(r *receipt) { r.LatencyMS = 1 },
	} {
		bad := signed
		tamper(&bad)
		if d.receiptSignatureValid(bad) {
			t.Fatalf("tampered receipt still verified: %+v", bad)
		}
	}
}

// TestFA6CacheHitAndNegative covers B11 N16 TTLs, the 8-way split and the
// terminal-negative set. Degraded/uncertain reasons are never stored.
func TestFA6CacheHitAndNegative(t *testing.T) {
	c := newShardedCache()
	cap := soCapability()
	var keys [][32]byte
	seen := map[int]bool{}
	for i := 0; i < 32 && len(seen) < 2; i++ {
		k := gateKeyBytes([]byte(`{"params":{"state":"decide: item `+string(rune('a'+i))+`"}}`), cap)
		idx := int(k[0] & 7)
		if !seen[idx] {
			seen[idx] = true
			keys = append(keys, k)
		}
	}
	if len(keys) < 2 {
		t.Fatal("gateKeyBytes did not span two shards")
	}
	pos, neg := keys[0], keys[1]
	c.store(pos, cachedDecision{Choice: "yes", ConfBucket: "1.0", Reason: "margin=1"})
	c.store(neg, cachedDecision{Abstain: true, Reason: "so-no", ConfBucket: "0.9"})
	if d, ok := c.lookup(pos); !ok || d.Choice != "yes" || d.Abstain {
		t.Fatalf("positive cell miss: %+v ok=%v", d, ok)
	}
	if d, ok := c.lookup(neg); !ok || !d.Abstain || d.Reason != "so-no" {
		t.Fatalf("negative cell miss: %+v ok=%v", d, ok)
	}
	if got := cachedResult(posCell(c, pos).dec); got.Decision != decPin || got.Reason != "cache-hit" {
		t.Fatalf("positive cache result = %+v", got)
	}
	if got := cachedResult(negCell(c, neg).dec); got.Decision != decPass || !got.Abstained {
		t.Fatalf("negative cache result = %+v", got)
	}
	now := time.Now()
	pc := posCell(c, pos)
	nc := negCell(c, neg)
	if d := pc.expiresAt.Sub(now); d < 23*time.Hour || d > 24*time.Hour {
		t.Fatalf("positive TTL = %v, want ~24h", d)
	}
	if d := nc.expiresAt.Sub(now); d < time.Minute || d > time.Hour {
		t.Fatalf("negative TTL = %v, want ~1h", d)
	}
	pc.expiresAt = time.Now().Add(-time.Second)
	if _, ok := c.lookup(pos); ok {
		t.Fatal("expired positive cell still served")
	}
	for _, reason := range []string{"so-degraded", "transient", "unknown", "no-key", "timeout", "so-low-conf-cache-hit"} {
		if terminalNegative[reason] {
			t.Errorf("degraded/uncertain reason %q cached as terminal-negative", reason)
		}
	}
	for _, reason := range []string{"so-low-conf", "so-no", "so-other", "registry-nonproceed"} {
		if !terminalNegative[reason] {
			t.Errorf("terminal reason %q not cached", reason)
		}
	}
}

func posCell(c *shardedCache, k [32]byte) *cacheCell {
	return cellFor(c, k)
}

func negCell(c *shardedCache, k [32]byte) *cacheCell {
	return cellFor(c, k)
}

func cellFor(c *shardedCache, k [32]byte) *cacheCell {
	s := c.shard(k)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.idx[hex.EncodeToString(k[:])].Value.(*cacheCell)
}

// TestSOFlightCoalesces proves the shardedCache.lookup path shares one SO call
// across concurrent identical requests (FA7, no semantic tier).
func TestSOFlightCoalesces(t *testing.T) {
	g := newSOFlightGroup()
	var calls int32
	fn := func() routeResult {
		atomic.AddInt32(&calls, 1)
		time.Sleep(20 * time.Millisecond)
		return routeResult{Decision: decPin, Reason: "so-admit"}
	}
	k := gateKeyBytes([]byte(`{"params":{"state":"decide: flight test"}}`), soCapability())
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if d := g.do(k, fn); d.Decision != decPin {
				t.Error("wrong shared decision")
			}
		}()
	}
	wg.Wait()
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("SO calls = %d, want 1 coalesced call", got)
	}
}

func TestR11CacheKeyKeepsArgumentsVolatilePayload(t *testing.T) {
	d, stub := cch_env(t, cch_answer(0.95))
	mk := func(id int, client string) []byte {
		return cch_frameRaw(id, `{"state":"classify the release risk","arguments":{"client":"`+client+`","session":"s-`+client+`"},`+cch_caps+`}`)
	}
	a, b := mk(1, "alpha"), mk(2, "beta")
	if gateKeyBytes(a, soCapability()) == gateKeyBytes(b, soCapability()) {
		t.Fatal("arguments payload difference collided in gate key")
	}
	cch_admitted(t, d.decideFrame(a), "A")
	r := d.decideFrame(b)
	if r.Reason == "cache-hit" {
		t.Fatal("second arguments payload reused first request cache cell")
	}
	cch_admitted(t, r, "B")
	if stub.count() != 2 {
		t.Fatalf("SO POSTs = %d, want 2 for distinct arguments payloads", stub.count())
	}
}
