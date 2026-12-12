package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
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
}
