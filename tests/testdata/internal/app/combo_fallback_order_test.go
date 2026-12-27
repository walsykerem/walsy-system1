package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"
)

// Combo fallback evidence on the real decision path: three fake providers in
// the operator's stored order, with only the failing ones failing over.
func TestComboDecisionFallbackOrder(t *testing.T) {
	cases := []struct {
		name       string
		statuses   [3]int
		wantOrder  []string
		wantChoice string
	}{
		{"first-answers", [3]int{200, 500, 500}, []string{"One"}, "yes"},
		{"second-answers", [3]int{500, 200, 500}, []string{"One", "Two"}, "yes"},
		{"third-answers", [3]int{500, 500, 200}, []string{"One", "Two", "Three"}, "yes"},
		{"all-fail", [3]int{500, 500, 500}, []string{"One", "Two", "Three"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			simGapPoolEnv(t, "advisory")
			oldTimeout := soTimeout
			soTimeout = 2 * time.Second
			t.Cleanup(func() { soTimeout = oldTimeout })

			var mu sync.Mutex
			var order []string
			names := []string{"One", "Two", "Three"}
			providers := make([]provider, len(names))
			for i := range names {
				i := i
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					order = append(order, names[i])
					mu.Unlock()
					if tc.statuses[i] != http.StatusOK {
						w.WriteHeader(tc.statuses[i])
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`))
				}))
				defer srv.Close()
				providers[i] = provider{Name: names[i], Base: srv.URL + "/v1/systemone", KeyEnv: "FIX11_" + names[i] + "_KEY"}
			}
			simGapPoolCombo(t, providers, "One\tmodel-one\nTwo\tmodel-two\nThree\tmodel-three\n")

			d := askSO("combo fallback probe")
			if d.Choice != tc.wantChoice {
				t.Fatalf("decision = %+v, want choice %q", d, tc.wantChoice)
			}
			mu.Lock()
			got := append([]string(nil), order...)
			mu.Unlock()
			if fmt.Sprint(got) != fmt.Sprint(tc.wantOrder) {
				t.Fatalf("provider order = %v, want %v", got, tc.wantOrder)
			}
		})
	}
	t.Run("same-endpoint-combo", func(t *testing.T) { testComboDecisionSharedEndpoint(t, false) })
	t.Run("same-endpoint-backstop", func(t *testing.T) { testComboDecisionSharedEndpoint(t, true) })
}

func testComboDecisionSharedEndpoint(t *testing.T, backstop bool) {
	t.Helper()
	simGapPoolEnv(t, "advisory")
	winner := "model-two"
	if backstop {
		winner = soProbeModel
	}
	oldTimeout := soTimeout
	soTimeout = 2 * time.Second
	t.Cleanup(func() { soTimeout = oldTimeout })

	var mu sync.Mutex
	var order []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		order = append(order, req.Model)
		mu.Unlock()
		if req.Model != winner {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`))
	}))
	t.Cleanup(srv.Close)
	base := srv.URL + "/v1/systemone"
	steps := "One\tmodel-one\nOne\tmodel-one\n"
	if backstop {
		oldBase := soEndpointDefaultBase
		soEndpointDefaultBase, soEndpoint = base, base
		t.Cleanup(func() { soEndpointDefaultBase = oldBase })
		t.Setenv("EVREN_API_KEY", "fixture-key")
	} else {
		steps += "One\tmodel-two\n"
	}
	simGapPoolCombo(t, []provider{{Name: "One", Base: base, KeyEnv: "FIX11_ONE_KEY"}}, steps)

	d := askSO("combo fallback probe")
	mu.Lock()
	got := slices.Clone(order)
	mu.Unlock()
	want := []string{"model-one", winner}
	if backstop {
		want = []string{winner}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("requested models = %v, want %v", got, want)
	}
	if d.Choice != "yes" || d.Conf != 0.95 {
		t.Fatalf("decision = %+v, want yes/0.95", d)
	}
}
