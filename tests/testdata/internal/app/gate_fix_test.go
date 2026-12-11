package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func fixResetEndpointStats(t *testing.T) {
	t.Helper()
	soEndpointMu.Lock()
	old := make(map[string]struct {
		ewma float64
		n    int
		bad  bool
	}, len(soEndpointLatency))
	for k, v := range soEndpointLatency {
		old[k] = v
	}
	oldCursor := soProbeCursor
	soEndpointLatency = make(map[string]struct {
		ewma float64
		n    int
		bad  bool
	})
	soProbeCursor = 0
	soEndpointMu.Unlock()
	t.Cleanup(func() {
		soEndpointMu.Lock()
		soEndpointLatency = old
		soProbeCursor = oldCursor
		soEndpointMu.Unlock()
	})
}

// C: when every candidate is bad, rotate one bounded probe at a time. A second
// endpoint that recovered must be asked again instead of staying unreachable.
func TestGateFixRotatesWhenAllEndpointsBad(t *testing.T) {
	w29_base(t)
	fixResetEndpointStats(t)
	t.Setenv("HOME", t.TempDir()) // no receipt writes in this pure selector test
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer first.Close()
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer second.Close()
	t.Setenv("WALSY_SO_ENDPOINTS", first.URL+","+second.URL)
	oldEndpoint := soEndpoint
	soEndpoint = soEndpointDefault()
	t.Cleanup(func() { soEndpoint = oldEndpoint })

	soRecordEndpoint(first.URL, time.Millisecond, false)
	soRecordEndpoint(second.URL, time.Millisecond, false)
	if got := soSelectEndpoint(); got != first.URL {
		t.Fatalf("first probe = %q, want %q", got, first.URL)
	}
	if got := soSelectEndpoint(); got != second.URL {
		t.Fatalf("second probe = %q, want %q (all-bad rotation never reached it)", got, second.URL)
	}
	if got := soSelectEndpoint(); got != first.URL {
		t.Fatalf("rotation wrapped to %q, want %q", got, first.URL)
	}

	soRecordEndpoint(second.URL, 5*time.Millisecond, true)
	if got := soSelectEndpoint(); got != second.URL {
		t.Fatalf("recovered endpoint = %q, want %q", got, second.URL)
	}

	soRecordEndpoint(first.URL, time.Millisecond, true)
	if got := soSelectEndpoint(); got != first.URL {
		t.Fatalf("healthy fastest endpoint = %q, want %q", got, first.URL)
	}
}

// E: a remote candidate without a key must fail closed before any POST. The
// explicit WALSY_SO_ENDPOINTS override used to bypass the pool's key check.
func TestGateFixRemoteKeylessCandidateNeverContacts(t *testing.T) {
	w29_base(t)
	fixResetEndpointStats(t)
	cand := soCandidate{Name: "systemone", Base: "https://example.invalid/v1/systemone", Key: "", Model: soProbeModel}
	dec, ok := soAskCandidate(context.Background(), cand, "state", w29_question, map[string]soQuestion{"gate": w29_question}, 50*time.Millisecond)
	if ok || dec.Choice != "" {
		t.Fatalf("keyless remote candidate was accepted: dec=%+v ok=%v", dec, ok)
	}
}
