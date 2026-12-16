package app

// Dashboard log E2E. Drives the real handler over loopback httptest with an
// isolated HOME. RUN COMBO and a tools-bridge decision must land on the same
// log surface; no live endpoint, key or browser is involved.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestE2ERunComboAndMCPDecisionReachDashboardLogs(t *testing.T) {
	srv, home := feServer(t)
	c := feClient(t)

	var hits atomic.Int32
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer probe.Close()

	dir := filepath.Join(home, routerDir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	reg := fmt.Sprintf("LocalProbe,%s,E2E_DUMMY_KEY\n", probe.URL)
	if err := os.WriteFile(filepath.Join(dir, "providers.txt"), []byte(reg), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "combo.txt"), []byte("LocalProbe\tlocal-model\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// The sheet's RUN button posts here; this is the exact control path.
	run := feForm(t, c, srv, "/ui/combo/run", nil)
	if run.code != http.StatusOK {
		t.Fatalf("POST /ui/combo/run = %d: %s", run.code, run.body)
	}
	if !strings.Contains(run.body, "WINNER ON ROUND") || hits.Load() == 0 {
		t.Fatalf("combo did not probe the local endpoint: %s", run.body)
	}

	// The tools bridge writes this same audit file for an MCP decision.
	routerAudit("gate", "tool", "system1_decide", "decision", "admit",
		"reason", "so-go", "source", "mcp")

	api := feGet(t, c, srv, "/api/logs")
	var rows []auditRow
	if api.code != http.StatusOK || json.Unmarshal([]byte(api.body), &rows) != nil {
		t.Fatalf("GET /api/logs = %d: %s", api.code, api.body)
	}
	combo, gate := false, false
	for _, row := range rows {
		combo = combo || (row.Event == "call" && row.Method == "combo")
		gate = gate || (row.Event == "gate" && row.Tool == "system1_decide" &&
			row.Decision == "admit" && row.Reason == "so-go" && row.Source == "mcp")
	}
	if !combo || !gate {
		t.Errorf("/api/logs missing complete rows (combo=%t, gate=%t): %s", combo, gate, api.body)
	}
	if strings.Contains(strings.ToLower(api.body), "e2e_dummy_key") {
		t.Error("/api/logs leaked the probe key")
	}

	// Both transports share one LOGS sheet, even while the in-memory ring
	// holds the combo call.
	ui := feGet(t, c, srv, "/ui/logs")
	if ui.code != http.StatusOK {
		t.Fatalf("GET /ui/logs = %d", ui.code)
	}
	combo, gate = false, false
	for _, row := range strings.Split(ui.body, "</tr>") {
		if !strings.Contains(row, `class="log-usage"`) {
			continue
		}
		combo = combo || strings.Contains(row, "<td>combo</td>")
		gate = gate || (strings.Contains(row, "<td>gate</td>") && strings.Contains(row, "system1_decide") &&
			strings.Contains(row, "admit") && strings.Contains(row, "so-go") && strings.Contains(row, "mcp"))
	}
	if !combo || !gate {
		t.Errorf("/ui/logs missing complete rows (combo=%t, gate=%t)", combo, gate)
	}
}

func TestE2EBlockedControlsStayBlocked(t *testing.T) {
	srv, _ := feServer(t)

	// Cross-origin key probing must be rejected like every other write.
	bad := feCrossOrigin(t, feClient(t), srv, "/api/keytest",
		`{"provider":"TEST-P","model":"m1"}`)
	if bad.code != http.StatusBadRequest {
		t.Errorf("cross-origin POST /api/keytest = %d, want 400", bad.code)
	}
	// Same-origin-shaped CLI request (no Origin) still works.
	ok := feJSON(t, feClient(t), srv, "/api/keytest",
		`{"provider":"TEST-P","model":"m1"}`)
	if ok.code != http.StatusOK {
		t.Errorf("POST /api/keytest = %d, want 200: %s", ok.code, ok.body)
	}
}
