package app

// E2E decision-cache hit calibration. Real decisionBridge + real route + real
// transport against a loopback httptest System One stub. No real SO call, no
// key read, no process restart. Every assertion is about the *reachable* hit
// ceiling: identical state -> hit, volatile-only difference -> hit, semantic
// difference -> miss, and no volatile field or key reordering may fabricate a
// hit across genuinely different states.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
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
