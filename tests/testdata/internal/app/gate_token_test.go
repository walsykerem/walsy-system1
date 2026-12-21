package app

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// gateTokenTestEnv makes HOME hermetic, clears router state and the process
// token counter, and restores both after the test.
func gateTokenTestEnv(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EVREN_API_KEY", "test-key")
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("WALSY_ROUTER_TOKEN_BUDGET", "")
	routerReset()
	t.Cleanup(routerReset)
	orig := soEndpoint
	t.Cleanup(func() { soEndpoint = orig })

	soTokenMu.Lock()
	old := soTokenN
	soTokenN = 0
	soTokenMu.Unlock()
	t.Cleanup(func() {
		soTokenMu.Lock()
		soTokenN = old
		soTokenMu.Unlock()
	})
}

// gateTokenStub points the real gate at an httptest SO that reports usage and
// counts how many requests actually reached it.
func gateTokenStub(t *testing.T, hits *int, usage string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		(*hits)++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.9}},"usage":` + usage + `}`))
	}))
	t.Cleanup(srv.Close)
	soEndpoint = srv.URL
}

func gateTokenQuestion() soQuestion {
	return soQuestion{Type: "choice", Criteria: map[string]string{"yes": "admit", "no": "pass"}}
}

func TestSOTokenAccountingSumsPromptAndCompletion(t *testing.T) {
	gateTokenTestEnv(t)
	hits := 0
	gateTokenStub(t, &hits, `{"evren":{"prompt_tokens":7,"completion_tokens":5}}`)

	if d := askSOQ("x", gateTokenQuestion()); d.Choice != "yes" {
		t.Fatalf("stub answer not observed through the real gate: %+v", d)
	}
	if got := soTokensUsed(); got != 12 {
		t.Fatalf("token counter = %d, want prompt 7 + completion 5 = 12", got)
	}
}

func TestSOTokenCapBlocksOnlyWhenConfigured(t *testing.T) {
	gateTokenTestEnv(t)
	hits := 0
	gateTokenStub(t, &hits, `{"prompt_tokens":10}`)
	q := gateTokenQuestion()

	for i := 0; i < 2; i++ {
		if d := askSOQ("x", q); d.Reason != "" {
			t.Fatalf("uncapped call %d refused: %+v", i, d)
		}
	}
	if hits != 2 {
		t.Fatalf("uncapped calls reached SO %d times, want 2", hits)
	}

	t.Setenv("WALSY_ROUTER_TOKEN_BUDGET", "0")
	if d := askSOQ("x", q); d.Reason != "" {
		t.Fatalf("explicit zero cap must not block: %+v", d)
	}
	if hits != 3 {
		t.Fatalf("zero-cap call reached SO %d times total, want 3", hits)
	}

	t.Setenv("WALSY_ROUTER_TOKEN_BUDGET", strconv.FormatInt(soTokensUsed(), 10))
	if d := askSOQ("x", q); d.Reason != "so-budget" {
		t.Fatalf("cap at the used total did not block: %+v", d)
	}
	if hits != 3 {
		t.Fatalf("capped call still reached SO: hits = %d, want 3", hits)
	}
}
