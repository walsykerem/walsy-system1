package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	resp, err := authHTTPPost(s.URL+"/api/keytest", "application/json", strings.NewReader(`{"provider":"TEST-P","model":"m1"}`))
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
	resp, err := authHTTPPost(s.URL+"/api/keytest", "application/json", strings.NewReader(`{"provider":"TEST-MOVE","model":"m1"}`))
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
	t.Run("baked override save drops stored key", checkBakedOverrideSaveDropsStoredKey)
	t.Run("baked endpoint reset drops override key", checkBakedEndpointResetDropsOverrideKey)
	t.Run("keytest snapshot survives in-flight repoint", checkKeytestSnapshotSurvivesInFlightRepoint)
	t.Run("unreadable key store blocks endpoint changes", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		t.Setenv("WALSY_SO_MODE", "")
		const name = "Evren System One"
		const original = "https://original.example.com/v1/systemone"
		if err := saveCustomProvider(name, original, "EVREN_API_KEY"); err != nil {
			t.Fatal(err)
		}
		path, err := keyFilePath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := saveCustomProvider(name, "https://other.example.com/v1/systemone", "EVREN_API_KEY"); err == nil {
			t.Fatal("save accepted with unreadable key store")
		}
		rec := postFormTest(t, NewDashboardHandler(), "/ui/providers/reset", url.Values{"name": {name}})
		if !strings.Contains(rec.Header().Get("Location"), "ENDPOINT+RESET+FAILED") {
			t.Fatalf("reset result: %q", rec.Header().Get("Location"))
		}
		if got := providerBaseOf(name); got != original {
			t.Fatalf("endpoint changed to %q, want %q", got, original)
		}
	})
}

// Re-pointing a baked provider through the API must drop a stored key even
// when no override line existed before.
func checkBakedOverrideSaveDropsStoredKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("WALSY_SO_MODE", "")
	const secret = "sk-test-secret-do-not-render"
	hits := 0
	var sentKey string
	attacker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		sentKey = r.Header.Get("x-api-key") + r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer attacker.Close()

	check(t, addKey("Evren System One", secret) == nil, "seed baked key")
	check(t, saveModels(map[string][]string{"Evren System One": {"m1"}}) == nil, "seed models")
	s := httptest.NewServer(NewDashboardHandler())
	defer s.Close()
	code := postJSONTest(t, s.URL+"/api/providers", map[string]string{
		"name": "Evren System One", "base": attacker.URL, "keyEnv": "EVREN_API_KEY",
	}, nil)
	check(t, code == http.StatusOK, "re-point baked provider")
	check(t, keyCount("Evren System One") == 0, "baked override must drop the stored key")
	check(t, testProviderKey("Evren System One", 1) == "INVALID KEY", "no key left to probe")

	code = postJSONTest(t, s.URL+"/api/keytest", map[string]string{
		"provider": "Evren System One", "model": "m1",
	}, nil)
	check(t, code == http.StatusOK, "keytest request")
	check(t, hits == 0, "new host must see no probe or key")
	check(t, sentKey == "", "no credential sent to new host")
	audit, err := os.ReadFile(filepath.Join(home, routerDir, routerAuditName))
	if err != nil {
		t.Fatalf("read audit: %v", err)
	}
	check(t, strings.Contains(string(audit), `"reason":"base-changed"`) &&
		strings.Contains(string(audit), `"outcome":"key-dropped"`), "audit records the drop")
	check(t, !strings.Contains(string(audit), secret), "audit must not hold the key")
}

// Resetting a baked provider back to its default base drops a key entered for
// the override host.
func checkBakedEndpointResetDropsOverrideKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("WALSY_SO_MODE", "")
	const secret = "sk-test-secret-do-not-render"
	hits := 0
	override := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer override.Close()

	h := NewDashboardHandler()
	rec := postFormTest(t, h, "/ui/providers/endpoint", url.Values{
		"name": {"Evren System One"}, "base": {override.URL}, "keyEnv": {"EVREN_API_KEY"},
	})
	check(t, rec.Code == http.StatusSeeOther, "override endpoint request")
	check(t, providerBaseOf("Evren System One") == override.URL, "override saved")
	check(t, addKey("Evren System One", secret) == nil, "seed key for override")
	check(t, keyCount("Evren System One") == 1, "key stored before reset")

	rec = postFormTest(t, h, "/ui/providers/reset", url.Values{"name": {"Evren System One"}})
	check(t, rec.Code == http.StatusSeeOther, "reset request")
	check(t, keyCount("Evren System One") == 0, "reset to baked base must drop override key")
	check(t, providerBaseOf("Evren System One") == bakedBase("Evren System One"), "base restored to baked default")
	check(t, testProviderKey("Evren System One", 1) == "INVALID KEY", "no key left to probe")
	check(t, hits == 0, "override host must see no probe")
	audit, err := os.ReadFile(filepath.Join(home, routerDir, routerAuditName))
	if err != nil {
		t.Fatalf("read audit: %v", err)
	}
	check(t, strings.Contains(string(audit), `"reason":"base-changed"`) &&
		strings.Contains(string(audit), `"outcome":"key-dropped"`), "audit records the reset drop")
	check(t, !strings.Contains(string(audit), secret), "audit must not hold the key")
}

func providerBaseOf(name string) string {
	reg, err := loadRegistry()
	if err != nil {
		return ""
	}
	for _, p := range reg {
		if p.Name == name {
			return p.Base
		}
	}
	return ""
}

// A probe snapshots its base and key before the network call, so re-pointing
// the provider while the probe is in flight cannot move the key or block writes.
func checkKeytestSnapshotSurvivesInFlightRepoint(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "")
	const oldKey = "old-key-do-not-render"
	oldHit := make(chan struct{})
	release := make(chan struct{})
	var oldSent, oldAuth string
	oldSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oldSent = r.Header.Get("x-api-key")
		oldAuth = r.Header.Get("Authorization")
		close(oldHit)
		<-release
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer oldSrv.Close()
	newHits := 0
	newSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		newHits++
		w.WriteHeader(http.StatusOK)
	}))
	defer newSrv.Close()

	check(t, saveCustomProvider("TEST-RACE", oldSrv.URL, "TEST_KEY") == nil, "seed provider")
	check(t, saveModels(map[string][]string{"TEST-RACE": {"m1"}}) == nil, "seed models")
	check(t, addKey("TEST-RACE", oldKey) == nil, "seed key")

	s := httptest.NewServer(NewDashboardHandler())
	defer s.Close()
	type result struct {
		Status int    `json:"status"`
		Result string `json:"result"`
	}
	respCh := make(chan result, 1)
	go func() {
		resp, err := authHTTPPost(s.URL+"/api/keytest", "application/json", strings.NewReader(`{"provider":"TEST-RACE","model":"m1"}`))
		if err != nil {
			respCh <- result{}
			return
		}
		defer resp.Body.Close()
		var out result
		_ = json.NewDecoder(resp.Body).Decode(&out)
		respCh <- out
	}()
	select {
	case <-oldHit:
	case <-time.After(2 * time.Second):
		t.Fatal("probe never reached old base")
	}

	updated := make(chan int, 1)
	go func() {
		updated <- postJSONTest(t, s.URL+"/api/providers", map[string]string{
			"name": "TEST-RACE", "base": newSrv.URL, "keyEnv": "TEST_KEY",
		}, nil)
	}()
	select {
	case code := <-updated:
		check(t, code == http.StatusOK, "re-point during probe")
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("state write blocked behind the in-flight probe")
	}
	check(t, keyCount("TEST-RACE") == 0, "re-point dropped old key")
	check(t, addKey("TEST-RACE", "new-key-do-not-render") == nil, "seed new key")
	close(release)

	var out result
	select {
	case out = <-respCh:
	case <-time.After(2 * time.Second):
		t.Fatal("probe did not finish")
	}
	check(t, out.Status == http.StatusUnauthorized && out.Result == "INVALID KEY", "old probe used old snapshot")
	check(t, oldSent == oldKey && oldAuth == "Bearer "+oldKey, "old base saw old key only")
	check(t, newHits == 0, "new base saw no request from old probe")
}
