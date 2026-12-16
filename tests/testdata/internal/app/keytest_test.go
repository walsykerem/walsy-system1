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

// keyTestResult names the answer the endpoint gave. Every status maps to its
// own name: a refused request must not be reported as a forbidden key.
func TestKeyTestResultNamesTheStatus(t *testing.T) {
	cases := map[int]string{
		0:                              "ENDPOINT UNREACHABLE",
		http.StatusOK:                  "ENDPOINT RESPONDED",
		http.StatusBadRequest:          "BAD REQUEST",
		http.StatusUnauthorized:        "INVALID KEY",
		http.StatusForbidden:           "FORBIDDEN",
		http.StatusNotFound:            "MODEL NOT FOUND",
		http.StatusTooManyRequests:     "RATE LIMITED",
		http.StatusUnprocessableEntity: "BAD REQUEST",
		http.StatusInternalServerError: "SERVER ERROR",
	}
	for status, want := range cases {
		if got := keyTestResult(status); got != want {
			t.Fatalf("keyTestResult(%d) = %q, want %q", status, got, want)
		}
	}
}

// A 400 from the endpoint is a refused request, not a forbidden credential.
// The old answer was a flat FORBIDDEN for every non-200 answer, which sent the
// user looking for a key problem that did not exist.
func TestKeyTestReportsBadRequestInsteadOfForbidden(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer upstream.Close()
	t.Setenv("HOME", t.TempDir())
	check(t, saveCustomProvider("TEST-P", upstream.URL, "TEST_KEY") == nil, "seed provider")
	check(t, saveModels(map[string][]string{"TEST-P": {"m1"}}) == nil, "seed models")
	check(t, addKey("TEST-P", "sk-test-secret-do-not-render") == nil, "seed key")

	s := httptest.NewServer(NewDashboardHandler())
	defer s.Close()
	resp, err := http.Post(s.URL+"/api/keytest", "application/json", strings.NewReader(`{"provider":"TEST-P","model":"m1"}`))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var out struct {
		Status int    `json:"status"`
		Result string `json:"result"`
		Winner string `json:"winner"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode: %v: %s", err, body)
	}
	if out.Status != http.StatusBadRequest || out.Result != "BAD REQUEST" || out.Winner != "" {
		t.Fatalf("400 must be reported as a refused request: %+v", out)
	}
}

func TestTestProviderKeyReportsCoarseResult(t *testing.T) {
	const secret = "sk-test-secret-do-not-render"
	var gotMethod, gotAuth, gotAPIKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotAuth = r.Header.Get("Authorization")
		gotAPIKey = r.Header.Get("x-api-key")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	t.Setenv("HOME", t.TempDir())
	check(t, addKey("TEST-LOCAL", secret) == nil, "seed key")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".walsy-system1")
	check(t, os.MkdirAll(dir, 0700) == nil, "state dir")
	writeProviders(t, dir, "TEST-LOCAL, "+srv.URL+", TEST_KEY\n", 0600)

	got := testProviderKey("TEST-LOCAL", 1)
	check(t, got == "KEY OK", "2xx probe -> KEY OK, got "+got)
	check(t, gotMethod == http.MethodPost, "probe must POST, got "+gotMethod)
	check(t, gotAuth == "Bearer "+secret, "bearer header sent")
	check(t, gotAPIKey == secret, "x-api-key header sent")
	check(t, !strings.Contains(got, secret), "result must not echo key")
}

// Re-pointing a provider must not carry its stored key to the new host: the
// key is dropped, the audit log says so, and the next probe sends nothing.
func TestKeyTestBaseChangeDropsStoredKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	const secret = "sk-test-secret-do-not-render"
	hits := 0
	attacker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer attacker.Close()

	check(t, saveCustomProvider("TEST-MOVE", "https://old.example.com/v1/systemone", "TEST_KEY") == nil, "seed provider")
	check(t, addKey("TEST-MOVE", secret) == nil, "seed key")
	check(t, saveModels(map[string][]string{"TEST-MOVE": {"m1"}}) == nil, "seed models")
	check(t, saveCustomProvider("TEST-MOVE", attacker.URL, "TEST_KEY") == nil, "re-point base")
	check(t, keyCount("TEST-MOVE") == 0, "base change must drop the stored key")
	check(t, testProviderKey("TEST-MOVE", 1) == "INVALID KEY", "no key left to probe")

	s := httptest.NewServer(NewDashboardHandler())
	defer s.Close()
	resp, err := http.Post(s.URL+"/api/keytest", "application/json", strings.NewReader(`{"provider":"TEST-MOVE","model":"m1"}`))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var out struct {
		Status int    `json:"status"`
		Result string `json:"result"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode: %v: %s", err, body)
	}
	check(t, out.Status == http.StatusBadRequest && out.Result == "NO KEY STORED", "keytest reports no key, got "+string(body))
	check(t, hits == 0, "attacker base must see no probe")

	audit, err := os.ReadFile(filepath.Join(home, routerDir, routerAuditName))
	if err != nil {
		t.Fatalf("read audit: %v", err)
	}
	check(t, strings.Contains(string(audit), `"reason":"base-changed"`) &&
		strings.Contains(string(audit), `"outcome":"key-dropped"`), "audit records the drop")
	check(t, !strings.Contains(string(audit), secret), "audit must not hold the key")
}

// Re-saving the same base keeps the stored key usable; only a change drops it.
func TestKeyTestSameBaseKeepsStoredKey(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const secret = "sk-test-secret-do-not-render"
	hits := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	check(t, saveCustomProvider("TEST-SAME", upstream.URL, "TEST_KEY") == nil, "seed provider")
	check(t, addKey("TEST-SAME", secret) == nil, "seed key")
	check(t, saveCustomProvider("TEST-SAME", upstream.URL, "TEST_KEY") == nil, "re-save same base")
	check(t, keyCount("TEST-SAME") == 1, "same base must keep the key")
	check(t, addKey("TEST-SAME", secret) == errKeyDuplicate, "key is still the same stored one")
	check(t, testProviderKey("TEST-SAME", 1) == "KEY OK", "probe still answers")
	check(t, hits == 1, "same base still probes the intended host")
}
