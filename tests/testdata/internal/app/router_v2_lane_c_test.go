package app

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func laneCSet() CandidateSet {
	return NewCandidateSet("lane-c", []Candidate{{
		ID: "model:acme/fast", Kind: CandidateModel, Name: "acme", Provider: "acme",
		Model: "fast", Tier: "cheap", QualityTier: "cheap",
		Available: true, Verified: true, Risk: "low",
		DataPolicy: &DataPolicy{Tenant: "acme", Region: "eu"},
	}})
}

func laneCAsk(state string, q soQuestion) soDecision {
	probs := make(map[string]float64, len(q.Criteria))
	choice := ""
	for id := range q.Criteria {
		if choice == "" {
			choice = id
		}
		probs[id] = 0.1
	}
	if choice != "" {
		probs[choice] = 1
	}
	return soDecision{Choice: choice, Conf: 1, Probabilities: probs, MarginKnown: true, Margin: 1}
}

func laneCAuditRows(t *testing.T, home string) []map[string]string {
	t.Helper()
	f, err := os.Open(filepath.Join(home, routerDir, routerAuditName))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var rows []map[string]string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var row map[string]string
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return rows
}

func laneCReceiptRows(t *testing.T, home string) []map[string]any {
	t.Helper()
	f, err := os.Open(filepath.Join(home, routerDir, routerReceiptName))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var rows []map[string]any
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var row map[string]any
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestSchemaHashCoversAdvertisedInputSchema(t *testing.T) {
	name := "system1_decide"
	schema, ok := mcpToolInputSchema(name)
	if !ok {
		t.Fatalf("%s must advertise an input schema", name)
	}
	body, err := canonicalJSON(schema)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(append([]byte("tool-schema\x00"), body...))
	if got, want := schemaHashForTool(name), hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("schema hash = %s, want inputSchema digest %s", got, want)
	}
	fallback := sha256.Sum256([]byte("tool-schema\x00" + name))
	if schemaHashForTool(name) == hex.EncodeToString(fallback[:]) {
		t.Fatal("advertised schema must not hash by name alone")
	}
	if schemaHash("same", map[string]any{"a": 1}) == schemaHash("same", map[string]any{"a": 2}) {
		t.Fatal("same tool name with different schemas must not share a hash")
	}
}

func TestRouterMetricCarriesPolicyVersionAndTrace(t *testing.T) {
	m := routerV2MetricFields(&RouterDecision{PolicyVersion: 2, TraceID: "0123456789abcdef",
		SpanID: "fedcba9876543210", PolicyHash: "abcdef0123456789"})
	if m.RouterV2PolicyVersion != "2" || m.RouterV2TraceID != "0123456789abcdef" || m.RouterV2SpanID != "fedcba9876543210" {
		t.Fatalf("metric lost policy version or trace: %+v", m)
	}
}

func TestCachedAdmitKeepsRealReason(t *testing.T) {
	in := routeResult{Decision: decPin, Reason: "so-admit", ConfBucket: "0.9",
		Label: "yes", Covered: true, StrictPass: true}
	cell := cacheResult(in)
	if cell.Reason != "so-admit" {
		t.Fatalf("cached admit reason = %q, want the real so-admit", cell.Reason)
	}
	out := cachedResult(cell)
	if out.Reason != "cache-hit" {
		t.Fatalf("cache hit label = %q, want cache-hit", out.Reason)
	}
	if out.ConfBucket != "0.9" || out.Label != "yes" || !out.StrictPass {
		t.Fatalf("cached admit lost its shape: %+v", out)
	}
	// The real reason is what lets a hit replay hysteresis with the live confidence.
	hys := cacheResult(routeResult{Reason: "so-admit-hysteresis", ConfBucket: "0.8",
		Label: "yes", LastDecision: soDecision{Choice: "yes", Conf: 0.8}})
	if got := cachedResult(hys); got.Reason != "so-admit-hysteresis" || got.ConfBucket != "0.8" {
		t.Fatalf("cached hysteresis lost its reason: %+v", got)
	}
}

func TestShadowRolloutRecordsDecisionWithoutActing(t *testing.T) {
	home := t.TempDir()
	withGoroutineHome(home, func() {
		policy := DefaultRouterPolicy()
		policy.Rollout.Mode = "shadow"
		policy.Rollout.ExperimentID = "lane-c-shadow"
		res, handled := routeV2(`{"prompt":"hello"}`, stateEnvelope{}, laneCSet(), policy, laneCAsk)
		if handled {
			t.Fatalf("shadow mode must not take over the request: %+v", res)
		}
		if res.Decision == decPin || res.Steer != "" {
			t.Fatalf("shadow mode applied an action: %+v", res)
		}
		receipts := laneCReceiptRows(t, home)
		if len(receipts) != 1 {
			t.Fatalf("shadow receipts = %d, want 1", len(receipts))
		}
		trace, _ := receipts[0]["trace_id"].(string)
		if trace == "" || receipts[0]["policy_version"] != float64(2) {
			t.Fatalf("receipt missing trace or policy version: %+v", receipts[0])
		}
		if receipts[0]["status"] != "selected" || receipts[0]["selected"] == "" {
			t.Fatalf("shadow decision was not recorded: %+v", receipts[0])
		}
		rows := laneCAuditRows(t, home)
		found := false
		for _, row := range rows {
			if row["event"] != "router_v2" || row["mode"] != "shadow" {
				continue
			}
			found = true
			if row["trace_id"] != trace {
				t.Fatalf("audit trace %q != receipt trace %q", row["trace_id"], trace)
			}
			if row["span_id"] == "" || row["policy_version"] != "2" {
				t.Fatalf("audit missing span or policy version: %+v", row)
			}
		}
		if !found {
			t.Fatalf("no shadow audit row in %+v", rows)
		}
	})
}

func TestRolloutOffSkipsRouterV2(t *testing.T) {
	policy := DefaultRouterPolicy()
	policy.Rollout.Mode = "off"
	if _, handled := routeV2(`{"prompt":"hello"}`, stateEnvelope{}, laneCSet(), policy, laneCAsk); handled {
		t.Fatal("rollout off must leave the request to the live path")
	}
}

func TestOverrideValuesReachAudit(t *testing.T) {
	home := t.TempDir()
	withGoroutineHome(home, func() {
		e := stateEnvelope{Override: &requestOverride{Tenant: "acme", Region: "eu"}}
		routeV2(`{"prompt":"hello"}`, e, laneCSet(), DefaultRouterPolicy(), laneCAsk)
		found := false
		for _, row := range laneCAuditRows(t, home) {
			if row["event"] != "override" {
				continue
			}
			found = true
			if row["tenant"] != "acme" || row["region"] != "eu" || row["reason"] != "applied" {
				t.Fatalf("override audit lost its values: %+v", row)
			}
		}
		if !found {
			t.Fatal("no override audit row")
		}
	})
}

func TestHealthyAnswerClearsDegradedHealth(t *testing.T) {
	clearDegradedHealth()
	defer clearDegradedHealth()
	recordDecisionReason("so-degraded")
	if fp := healthFingerprint(); fp["degraded"] != true {
		t.Fatalf("degraded flag not set: %+v", fp["health_state"])
	}
	res := routeDecision(soDecision{Choice: "yes", Conf: 0.9, MarginKnown: true, Margin: 0.8,
		Probabilities: map[string]float64{"yes": 0.9, "no": 0.1}}, nil, 0.55, nil)
	if res.Reason != "so-admit" {
		t.Fatalf("healthy answer routed to %q, want so-admit", res.Reason)
	}
	if fp := healthFingerprint(); fp["degraded"] != false || fp["last_decision_reason"] != "" {
		t.Fatalf("degraded flag survived a healthy answer: %+v", fp)
	}
}
