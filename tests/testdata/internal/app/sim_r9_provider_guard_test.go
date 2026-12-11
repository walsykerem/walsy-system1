//go:build archive

package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// R9 provider guards: null params and steer-block receipts.
func TestSimR9ProviderGuard(t *testing.T) {
	t.Run("FIX1_null_params_no_panic", func(t *testing.T) {
		f := frame{Method: "tools/call", Params: json.RawMessage("null")}
		raw := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":null}`)
		var m map[string]any
		if err := json.Unmarshal(unwrapParams(raw, f), &m); err != nil {
			t.Fatalf("FIX1: invalid JSON: %v", err)
		}
		if m["method"] != "tools/call" {
			t.Fatalf("FIX1: null params yielded %v", m)
		}
	})

	t.Run("FIX2_enforcing_steer_block_receipt_deny_steer_block", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("WALSY_SO_MODE", "enforcing")
		t.Setenv("WALSY_SO_APPROVER", "sim-r9-owner")
		t.Setenv("EVREN_API_KEY", "sim-r9-test-key")
		t.Setenv("WALSY_SO_ENDPOINT", "")
		t.Setenv("WALSY_SO_ENDPOINTS", "")
		t.Setenv("WALSY_ROUTER_DENY", "")
		t.Setenv("WALSY_ROUTER_RETRY_BUDGET", "9")
		t.Setenv("WALSY_ROUTER_MIRROR_URL", "")
		routerReset()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			_, _ = io.WriteString(w, `{"answers":{"gate":{"type":"choice","choice":"outside","confidence":0.95}}}`)
		}))
		oldEndpoint := soEndpoint
		soEndpoint = srv.URL
		t.Cleanup(func() { soEndpoint = oldEndpoint; srv.Close(); routerReset() })

		d := newDecisionBridge()
		raw := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"state":"request outside scope","item":"intake.scope","name":"sim_read","arguments":{"path":"sim.txt"},"need_label":true,"no_scratch":true,"safe":true,"reversible":true,"authority":true,"calibrated":true,"opt_in":true,"phase":"before-model"}}`)
		r, _ := d.decideFrameDetailedInner(raw)
		if r.Decision == decPin || r.Steer == "" {
			t.Fatalf("FIX2: expected steer-blocked pass, got %+v", r)
		}
		if _, blocked := d.enforcingGate(raw); !blocked {
			t.Fatalf("FIX2: frame not blocked")
		}

		data, err := os.ReadFile(filepath.Join(home, ".walsy-system1", "receipt.chain"))
		if err != nil {
			t.Fatalf("FIX2: read receipt chain: %v", err)
		}
		found := false
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var e receipt
			if err := json.Unmarshal([]byte(line), &e); err != nil || e.Event != "decision" {
				continue
			}
			found = true
			if e.AdmitDeny != "deny" || e.Outcome != "steer-block" {
				t.Fatalf("FIX2: receipt = %q/%q, want deny/steer-block", e.AdmitDeny, e.Outcome)
			}
		}
		if !found {
			t.Fatalf("FIX2: no decision receipt")
		}
	})
}
