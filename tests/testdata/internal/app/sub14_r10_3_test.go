package app

import (
	"testing"
	"time"
)

func TestR10LowQualityOutcomeFailure(t *testing.T) {
	resetRouterForTest(t)
	old := routerOutcomes
	routerOutcomes = NewOutcomeTable(8)
	t.Cleanup(func() { routerOutcomes = old })

	d := &decisionBridge{pending: make(map[string]pendingRoute)}
	drive := func(id string, result string) RouterOutcome {
		resp := []byte(`{"jsonrpc":"2.0","id":` + id + `,"result":` + result + `}`)
		d.rememberPending(routerPendingKey("stdio", "client-request", rpcIDKey([]byte(id))), RouterDecision{Selected: "m1", Status: RouterSelected}, stateEnvelope{State: "x", Method: "tools/call"})
		d.routerPostCheck("stdio", resp, time.Millisecond)
		routerOutcomes.mu.Lock()
		defer routerOutcomes.mu.Unlock()
		if len(routerOutcomes.entries) == 0 {
			t.Fatal("no outcome recorded")
		}
		return routerOutcomes.entries[len(routerOutcomes.entries)-1]
	}
	low := drive("1", `{"content":[]}`)
	if low.Success || low.Feedback != "low_quality" {
		t.Fatalf("low quality outcome = %+v", low)
	}
	flag := drive("2", `{"content":[{"type":"text","text":"ok"}],"host_flag":"host-flag"}`)
	if flag.Success || flag.Feedback != "host_flag" {
		t.Fatalf("host flag outcome = %+v", flag)
	}
}
