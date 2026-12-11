package app

// Focused E2E simulation of System One router claims: keyless override refusal
// and cache/decision context on the outbound wire. The keyless case uses a
// no-wire transport so no external endpoint is contacted.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

type sre2eNoWire struct{ hits int }

func (s *sre2eNoWire) RoundTrip(*http.Request) (*http.Response, error) {
	s.hits++
	return nil, errors.New("sre2e: unexpected SO POST")
}

func sre2eEnv(t *testing.T, mode string) {
	t.Helper()
	simGapPoolEnv(t, mode)
	t.Setenv("WALSY_SO_ENDPOINTS", "")
	fixResetEndpointStats(t)
}

func TestWaveRouterE2EThreeClaims(t *testing.T) {
	t.Run("keyless-validated-override-fails-closed", func(t *testing.T) {
		sre2eEnv(t, soModeAdvisory)
		const remote = "https://validated.invalid/v1/systemone"
		if reason := baseRejectReason(remote); reason != "" {
			t.Fatalf("override rejected by URL validation: %s", reason)
		}
		t.Setenv("WALSY_SO_ENDPOINT", remote)
		t.Setenv("EVREN_API_KEY", "sre2e-dummy-key")
		if got := soEndpointDefault(); got != remote {
			t.Fatalf("validated override = %q, want %q", got, remote)
		}
		oldEndpoint := soEndpoint
		soEndpoint = remote
		t.Cleanup(func() { soEndpoint = oldEndpoint })

		pool := soPool()
		if len(pool) != 1 || pool[0].Base != remote {
			t.Fatalf("override pool has %d candidates, want one on %q", len(pool), remote)
		}
		if pool[0].Key != "" {
			t.Fatal("keyless remote override acquired a credential")
		}
		noWire := &sre2eNoWire{}
		oldClient := soClient
		soClient = &http.Client{Transport: noWire, CheckRedirect: refuseRedirect}
		t.Cleanup(func() { soClient = oldClient })

		dec, ok := soAskCandidate(context.Background(), pool[0], "keyless override proof",
			soQuestion{Type: "choice", Criteria: map[string]string{"yes": "admit", "no": "pass"}},
			map[string]soQuestion{"gate": {Type: "choice", Criteria: map[string]string{"yes": "admit", "no": "pass"}}},
			50*time.Millisecond)
		if ok || dec.Choice != "" || dec.Reason != "" {
			t.Fatalf("keyless override produced a decision: choice=%q reason=%q ok=%v", dec.Choice, dec.Reason, ok)
		}
		if noWire.hits != 0 {
			t.Fatalf("keyless override attempted %d SO POSTs, want 0", noWire.hits)
		}
	})

	t.Run("cache-and-decision-context-on-wire", func(t *testing.T) {
		t.Setenv("WALSY_SO_ENDPOINTS", "")
		d, stub := dcri_env(t, cch_answer(0.95))
		r, dec := d.decideFrameDetailed(cch_frame(1, "decide approval for final release gate", ""))
		cch_admitted(t, r, "wire context")
		if dec.Choice != "yes" || dec.Conf != 0.95 {
			t.Fatalf("typed decision = %+v, want yes/0.95", dec)
		}
		if n := stub.count(); n != 1 {
			t.Fatalf("SO posts = %d, want 1", n)
		}
		body := stub.body(0)
		if body == nil {
			t.Fatal("SO POST body was not decoded")
		}
		questions, ok := body["questions"].(map[string]any)
		if !ok {
			t.Fatal("SO POST has no questions object")
		}
		for _, name := range []string{"gate", "go", "m1_approval", "final_complete"} {
			if _, ok := questions[name]; !ok {
				t.Fatalf("decision context question %q missing from SO payload", name)
			}
		}
		stateText, _ := body["state"].(string)
		for _, token := range []string{"so_session_id=", "so_prompt_cache_key="} {
			if !strings.Contains(stateText, token) {
				t.Fatalf("cache context %q missing from SO state", token)
			}
		}
		for _, forbidden := range []string{"session_id", "prompt_cache_key"} {
			if _, ok := body[forbidden]; ok {
				t.Fatalf("cache context leaked to forbidden top-level key %q", forbidden)
			}
		}
		if model, _ := body["model"].(string); model == "" {
			t.Fatal("SO POST has no model")
		}
		var stateObj map[string]json.RawMessage
		if json.Unmarshal([]byte(stateText), &stateObj) == nil {
			if _, ok := stateObj["so_cache_contract"]; !ok {
				t.Fatal("JSON SO state lost so_cache_contract")
			}
		}
	})
}
