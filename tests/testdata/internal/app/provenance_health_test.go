package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProvenanceHealthClearsDegradedAndAggregatesBreakers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("WALSY_ROUTER_BREAKER_THRESHOLD", "1")
	t.Setenv("WALSY_ROUTER_BREAKER_COOLDOWN", "10ms")
	routerReset()
	t.Cleanup(routerReset)
	isolateHealthSinkZZ(t)
	if err := saveCombo([]stateStep{{Provider: "OpenRouter", Model: "zz-health-model"}}); err != nil {
		t.Fatal(err)
	}

	recordDecisionReason("so-degraded")
	routerRecord("systemone", false)
	fp := healthFingerprint()
	if fp["health_state"] != "degraded" || fp["ok"] != false || fp["degraded"] != true {
		t.Fatalf("degraded fingerprint = %#v", fp)
	}

	time.Sleep(30 * time.Millisecond)
	fp = healthFingerprint()
	if fp["health_state"] != "ok" || fp["ok"] != true || fp["degraded"] != false {
		t.Fatalf("recovered fingerprint = %#v", fp)
	}

	routerRecord("OpenRouter", false)
	routerRecord("OpenRouter/zz-health-model", false)
	routerRecord("mcp-tool-zz", false)
	fp = healthFingerprint()
	soh, ok := fp["so_health"].(map[string]any)
	if !ok {
		t.Fatalf("so_health type = %T", fp["so_health"])
	}
	if got := soh["providers"].(map[string]bool)["OpenRouter"]; !got {
		t.Fatalf("provider breaker not aggregated: %#v", soh["providers"])
	}
	if got := soh["combo"].(map[string]bool)["OpenRouter/zz-health-model"]; !got {
		t.Fatalf("combo breaker not aggregated: %#v", soh["combo"])
	}
	if got := soh["mcp_upstream"].(map[string]bool)["mcp-tool-zz"]; !got {
		t.Fatalf("mcp upstream breaker not aggregated: %#v", soh["mcp_upstream"])
	}
	if got := soh["breakers"].(map[string]bool)["OpenRouter"]; !got {
		t.Fatalf("breaker snapshot missing provider: %#v", soh["breakers"])
	}

	routerAudit("gate", "id", "req-zz-health")
	data, err := os.ReadFile(filepath.Join(home, routerDir, routerAuditName))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"trace_id":"req-zz-health"`) {
		t.Fatalf("audit row has no trace_id: %s", data)
	}
}

// isolateHealthSinkZZ keeps a shared-process test from inheriting another
// test's denial counts, then puts the previous sink back.
func isolateHealthSinkZZ(t *testing.T) {
	t.Helper()
	healthSink.mu.Lock()
	prevDenials, prevNote, prevDegraded := healthSink.denials, healthSink.decisionNote, healthSink.degraded
	healthSink.denials = map[string]int{}
	healthSink.decisionNote = ""
	healthSink.degraded = false
	healthSink.mu.Unlock()
	t.Cleanup(func() {
		healthSink.mu.Lock()
		healthSink.denials, healthSink.decisionNote, healthSink.degraded = prevDenials, prevNote, prevDegraded
		healthSink.mu.Unlock()
	})
}
