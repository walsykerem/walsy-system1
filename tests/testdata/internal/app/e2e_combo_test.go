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
)

// Combo end to end: the real dashboard handlers, the real combo state file in a
// temp HOME, and a loopback upstream that answers with a chosen status. Only
// loopback hosts are contacted (no external network). Helpers are cmb_-prefixed
// so they never collide with other package tests.

// cmbUpstream answers every probe with code.
func cmbUpstream(t *testing.T, code int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// cmbProvider registers a loopback provider so providerExists accepts it.
func cmbProvider(t *testing.T, name, base string) {
	t.Helper()
	env := "CMB_" + strings.ReplaceAll(name, "-", "_") + "_KEY"
	if err := saveCustomProvider(name, base, env); err != nil {
		t.Fatalf("register %s: %v", name, err)
	}
}

// cmbSave stores the ordered combo through the real /api/combo handler.
func cmbSave(t *testing.T, c *http.Client, srv *httptest.Server, steps ...comboStepJSON) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"steps": steps})
	if err != nil {
		t.Fatalf("marshal steps: %v", err)
	}
	if r := feJSON(t, c, srv, "/api/combo", string(payload)); r.code != http.StatusOK {
		t.Fatalf("save combo: %d %s", r.code, r.body)
	}
}

// cmbModel makes provider's configured model visible to the probe.
func cmbModel(t *testing.T, home, provider, model string) {
	t.Helper()
	dir := filepath.Join(home, routerDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir state: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "models.txt"), []byte(provider+"\t"+model+"\n"), 0o600); err != nil {
		t.Fatalf("write models: %v", err)
	}
}

// cmbBytes is the exact persisted combo file.
func cmbBytes(t *testing.T, home string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, routerDir, "combo.txt"))
	if err != nil {
		t.Fatalf("read combo.txt: %v", err)
	}
	return string(b)
}

// cmbRun posts the real combo-run form and returns the rendered result page.
func cmbRun(t *testing.T, c *http.Client, srv *httptest.Server) string {
	t.Helper()
	r := feForm(t, c, srv, "/ui/combo/run", nil)
	if r.code != http.StatusOK {
		t.Fatalf("POST /ui/combo/run: %d %s", r.code, r.body)
	}
	return r.body
}

// cmbSection slices one rendered list out of a page.
func cmbSection(t *testing.T, body, marker, end string) string {
	t.Helper()
	i := strings.Index(body, marker)
	if i < 0 {
		t.Fatalf("marker %q missing from page", marker)
	}
	rest := body[i:]
	j := strings.Index(rest, end)
	if j < 0 {
		t.Fatalf("end %q missing after %q", end, marker)
	}
	return rest[:j+len(end)]
}

// cmbRows counts rendered combo probe rows.
func cmbRows(t *testing.T, body string) int {
	t.Helper()
	return strings.Count(cmbSection(t, body, `id="combo-steps"`, "</ul>"), `<li class="step`)
}

// Keyless probes count a non-404 4xx as live; 404 and 5xx fail over.
func TestCmbRunKeylessStatusMatrix(t *testing.T) {
	cases := []struct {
		name   string
		code   int
		live   bool
		status string
	}{
		{"200", http.StatusOK, true, "200 OK"},
		{"400", http.StatusBadRequest, true, "400 Bad Request"},
		{"401", http.StatusUnauthorized, true, "401 Unauthorized"},
		{"403", http.StatusForbidden, true, "403 Forbidden"},
		{"404", http.StatusNotFound, false, "404 Not Found"},
		{"422", http.StatusUnprocessableEntity, true, "422 Unprocessable Entity"},
		{"429", http.StatusTooManyRequests, true, "429 Too Many Requests"},
		{"500", http.StatusInternalServerError, false, "500 Internal Server Error"},
		{"503", http.StatusServiceUnavailable, false, "503 Service Unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := feServer(t)
			up := cmbUpstream(t, tc.code)
			cmbProvider(t, "CMB-A", up.URL)
			c := feClient(t)
			cmbSave(t, c, srv, comboStepJSON{Provider: "CMB-A"})
			body := cmbRun(t, c, srv)
			if tc.live {
				if !strings.Contains(body, "WINNER ON ROUND 1: CMB-A") {
					t.Fatalf("%s must win:\n%s", tc.status, body)
				}
				if !strings.Contains(body, tc.status+" | endpoint reachable") {
					t.Fatalf("want %q reachable:\n%s", tc.status, body)
				}
				return
			}
			if strings.Contains(body, "WINNER ON ROUND") {
				t.Fatalf("%s must not win:\n%s", tc.status, body)
			}
			if !strings.Contains(body, "NO WINNER AFTER 3 ROUNDS") {
				t.Fatalf("want no winner after %d rounds:\n%s", comboMaxRounds, body)
			}
			if !strings.Contains(body, tc.status+" | non-2xx response") {
				t.Fatalf("want non-2xx detail for %q:\n%s", tc.status, body)
			}
			if n := cmbRows(t, body); n != comboMaxRounds {
				t.Fatalf("want %d probe rows, got %d:\n%s", comboMaxRounds, n, body)
			}
		})
	}
}

// A key makes 401/403 mean a bad key and every other non-2xx mean a bad
// request, so a valid key on a healthy endpoint is the only winner.
func TestCmbRunKeyedStatusMatrix(t *testing.T) {
	const key = "sk-cmb-probe"
	cases := []struct {
		name   string
		code   int
		live   bool
		detail string
	}{
		{"200", http.StatusOK, true, "key accepted"},
		{"400", http.StatusBadRequest, false, "non-2xx response"},
		{"401", http.StatusUnauthorized, false, "key rejected"},
		{"403", http.StatusForbidden, false, "key rejected"},
		{"404", http.StatusNotFound, false, "non-2xx response"},
		{"422", http.StatusUnprocessableEntity, false, "non-2xx response"},
		{"429", http.StatusTooManyRequests, false, "non-2xx response"},
		{"500", http.StatusInternalServerError, false, "non-2xx response"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := feServer(t)
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// The stored key travels in both accepted header shapes.
				if r.Header.Get("x-api-key") != key || r.Header.Get("Authorization") != "Bearer "+key {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				w.WriteHeader(tc.code)
			}))
			t.Cleanup(up.Close)
			cmbProvider(t, "CMB-K", up.URL)
			if err := saveKey("CMB-K", key); err != nil {
				t.Fatalf("save key: %v", err)
			}
			c := feClient(t)
			cmbSave(t, c, srv, comboStepJSON{Provider: "CMB-K"})
			body := cmbRun(t, c, srv)
			if tc.live {
				if !strings.Contains(body, "WINNER ON ROUND 1: CMB-K") || !strings.Contains(body, tc.detail) {
					t.Fatalf("want %q winner:\n%s", tc.detail, body)
				}
			} else {
				if strings.Contains(body, "WINNER ON ROUND") {
					t.Fatalf("key must fail over on %s:\n%s", tc.detail, body)
				}
				if !strings.Contains(body, "NO WINNER AFTER 3 ROUNDS") {
					t.Fatalf("want no winner after %d rounds:\n%s", comboMaxRounds, body)
				}
				if !strings.Contains(body, tc.detail) {
					t.Fatalf("want detail %q:\n%s", tc.detail, body)
				}
			}
			if strings.Contains(body, key) {
				t.Fatalf("combo page leaked the key:\n%s", body)
			}
		})
	}
}

// A closed port is a dead endpoint, not a winner, and is retried every round.
func TestCmbRunUnreachable(t *testing.T) {
	srv, _ := feServer(t)
	gone := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	base := gone.URL
	gone.Close()
	cmbProvider(t, "CMB-GONE", base)
	c := feClient(t)
	cmbSave(t, c, srv, comboStepJSON{Provider: "CMB-GONE"})
	body := cmbRun(t, c, srv)
	if strings.Contains(body, "WINNER ON ROUND") {
		t.Fatalf("closed port must not win:\n%s", body)
	}
	if !strings.Contains(body, "NO WINNER AFTER 3 ROUNDS") {
		t.Fatalf("want no winner after %d rounds:\n%s", comboMaxRounds, body)
	}
	if n := strings.Count(body, "request failed"); n != comboMaxRounds {
		t.Fatalf("want %d failed probes, got %d:\n%s", comboMaxRounds, n, body)
	}
}

// No stored combo is an empty run, not an error page.
func TestCmbRunEmptyCombo(t *testing.T) {
	srv, _ := feServer(t)
	body := cmbRun(t, feClient(t), srv)
	// An empty combo is an empty run, not a loser: the verdict must say so.
	if !strings.Contains(body, "NO COMBO STEPS TO RUN") {
		t.Fatalf("want empty-run verdict:\n%s", body)
	}
	if n := cmbRows(t, body); n != 0 {
		t.Fatalf("want no probe rows, got %d:\n%s", n, body)
	}
}

// The persisted file is the contract: tab-separated, weight only when set, 0600.
func TestCmbSaveGetPersistBytes(t *testing.T) {
	srv, home := feServer(t)
	up := cmbUpstream(t, http.StatusOK)
	cmbProvider(t, "CMB-A", up.URL)
	cmbProvider(t, "CMB-B", up.URL)
	c := feClient(t)
	cmbSave(t, c, srv, comboStepJSON{Provider: "CMB-A", Model: "m1", Weight: 7}, comboStepJSON{Provider: "CMB-B"})
	if got, want := cmbBytes(t, home), "CMB-A\tm1\t7\nCMB-B\t\n"; got != want {
		t.Fatalf("combo.txt = %q, want %q", got, want)
	}
	st, err := os.Stat(filepath.Join(home, routerDir, "combo.txt"))
	if err != nil {
		t.Fatalf("stat combo.txt: %v", err)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		t.Fatalf("combo.txt mode = %o, want 600", perm)
	}
	var got struct {
		Steps []comboStepJSON `json:"steps"`
	}
	r := feGet(t, c, srv, "/api/combo")
	if r.code != http.StatusOK {
		t.Fatalf("GET /api/combo: %d %s", r.code, r.body)
	}
	if err := json.Unmarshal([]byte(r.body), &got); err != nil {
		t.Fatalf("decode combo: %v (%s)", err, r.body)
	}
	if len(got.Steps) != 2 || got.Steps[0] != (comboStepJSON{Provider: "CMB-A", Model: "m1", Weight: 7}) ||
		got.Steps[1] != (comboStepJSON{Provider: "CMB-B"}) {
		t.Fatalf("GET round-trip = %+v", got.Steps)
	}
}

// UP/DOWN/X move the persisted order; an out-of-range index changes nothing.
func TestCmbMoveOrderRoundTrip(t *testing.T) {
	srv, home := feServer(t)
	up := cmbUpstream(t, http.StatusOK)
	for _, name := range []string{"CMB-A", "CMB-B", "CMB-C"} {
		cmbProvider(t, name, up.URL)
	}
	c := feClient(t)
	cmbSave(t, c, srv, comboStepJSON{Provider: "CMB-A"}, comboStepJSON{Provider: "CMB-B"}, comboStepJSON{Provider: "CMB-C"})
	if got := cmbBytes(t, home); got != "CMB-A\t\nCMB-B\t\nCMB-C\t\n" {
		t.Fatalf("saved order = %q", got)
	}
	move := func(action string, index string, want string) {
		t.Helper()
		r := feForm(t, c, srv, "/ui/combo", url.Values{"action": {action}, "index": {index}})
		if r.code != http.StatusSeeOther {
			t.Fatalf("%s %s: %d %s", action, index, r.code, r.body)
		}
		if got := cmbBytes(t, home); got != want {
			t.Fatalf("after %s %s = %q, want %q", action, index, got, want)
		}
	}
	move("up", "2", "CMB-A\t\nCMB-C\t\nCMB-B\t\n")
	move("down", "0", "CMB-C\t\nCMB-A\t\nCMB-B\t\n")
	move("remove", "1", "CMB-C\t\nCMB-B\t\n")
	list := cmbSection(t, feGet(t, c, srv, "/").body, `id="combo-list"`, "</ol>")
	if i, j := strings.Index(list, "CMB-C"), strings.Index(list, "CMB-B"); i < 0 || j < 0 || i > j {
		t.Fatalf("home list does not show the persisted order:\n%s", list)
	}
	before := cmbBytes(t, home)
	feFlash(t, feForm(t, c, srv, "/ui/combo", url.Values{"action": {"remove"}, "index": {"9"}}), "INVALID FIELD")
	if got := cmbBytes(t, home); got != before {
		t.Fatalf("out-of-range remove rewrote the combo: %q", got)
	}
}

// Fail-over walks the stored order and stops at the first live step.
func TestCmbFailoverOrder(t *testing.T) {
	srv, _ := feServer(t)
	dead := cmbUpstream(t, http.StatusInternalServerError)
	missing := cmbUpstream(t, http.StatusNotFound)
	live := cmbUpstream(t, http.StatusOK)
	cmbProvider(t, "CMB-A", dead.URL)
	cmbProvider(t, "CMB-B", missing.URL)
	cmbProvider(t, "CMB-C", live.URL)
	c := feClient(t)
	cmbSave(t, c, srv, comboStepJSON{Provider: "CMB-A"}, comboStepJSON{Provider: "CMB-B"}, comboStepJSON{Provider: "CMB-C"})
	body := cmbRun(t, c, srv)
	if !strings.Contains(body, "WINNER ON ROUND 1: CMB-C") {
		t.Fatalf("want CMB-C on round 1:\n%s", body)
	}
	steps := cmbSection(t, body, `id="combo-steps"`, "</ul>")
	if n := cmbRows(t, body); n != 3 {
		t.Fatalf("want 3 probe rows, got %d:\n%s", n, steps)
	}
	a, b, c3 := strings.Index(steps, "CMB-A"), strings.Index(steps, "CMB-B"), strings.Index(steps, "CMB-C")
	if !(a >= 0 && a < b && b < c3) {
		t.Fatalf("probe order is not A,B,C:\n%s", steps)
	}
}

// One full lap of failures then a winner: round 2, and the trace keeps both.
func TestCmbWinnerOnRoundTwo(t *testing.T) {
	srv, _ := feServer(t)
	dead := cmbUpstream(t, http.StatusInternalServerError)
	var hits int
	flaky := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if hits == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(flaky.Close)
	cmbProvider(t, "CMB-A", dead.URL)
	cmbProvider(t, "CMB-B", flaky.URL)
	c := feClient(t)
	cmbSave(t, c, srv, comboStepJSON{Provider: "CMB-A"}, comboStepJSON{Provider: "CMB-B"})
	body := cmbRun(t, c, srv)
	if !strings.Contains(body, "WINNER ON ROUND 2: CMB-B") {
		t.Fatalf("want CMB-B on round 2:\n%s", body)
	}
	if n := cmbRows(t, body); n != 4 {
		t.Fatalf("want 4 probe rows (2 steps x 2 rounds), got %d:\n%s", n, body)
	}
}

// Two dead steps are probed for every round, then the run gives up.
func TestCmbNoWinnerAfterRounds(t *testing.T) {
	srv, _ := feServer(t)
	a := cmbUpstream(t, http.StatusInternalServerError)
	b := cmbUpstream(t, http.StatusServiceUnavailable)
	cmbProvider(t, "CMB-A", a.URL)
	cmbProvider(t, "CMB-B", b.URL)
	c := feClient(t)
	cmbSave(t, c, srv, comboStepJSON{Provider: "CMB-A"}, comboStepJSON{Provider: "CMB-B"})
	body := cmbRun(t, c, srv)
	if !strings.Contains(body, "NO WINNER AFTER 3 ROUNDS") {
		t.Fatalf("want no winner after %d rounds:\n%s", comboMaxRounds, body)
	}
	if n := cmbRows(t, body); n != 2*comboMaxRounds {
		t.Fatalf("want %d probe rows, got %d:\n%s", 2*comboMaxRounds, n, body)
	}
}

// A 2xx from an SO endpoint must carry a real answers object; a plain 2xx from
// any other endpoint only has to be reachable.
func TestCmbSOBodyValidation(t *testing.T) {
	cases := []struct {
		name string
		body string
		live bool
	}{
		{"answers", `{"answers":{"probe":{"type":"choice","choice":"yes","confidence":0.9}}}`, true},
		{"no-answers", `{"ok":true}`, false},
		{"empty-answers", `{"answers":{}}`, false},
		{"empty-body", ``, false},
		{"not-json", `ok`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := feServer(t)
			var path string
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path = r.URL.Path
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(up.Close)
			cmbProvider(t, "CMB-SO", up.URL+"/v1/systemone")
			c := feClient(t)
			cmbSave(t, c, srv, comboStepJSON{Provider: "CMB-SO"})
			page := cmbRun(t, c, srv)
			if path != "/v1/systemone" {
				t.Fatalf("probe path = %q", path)
			}
			if tc.live {
				if !strings.Contains(page, "WINNER ON ROUND 1: CMB-SO") || !strings.Contains(page, "endpoint reachable") {
					t.Fatalf("valid answers must win:\n%s", page)
				}
				return
			}
			if strings.Contains(page, "WINNER ON ROUND") {
				t.Fatalf("malformed SO body must not win:\n%s", page)
			}
			if !strings.Contains(page, "invalid system one response") {
				t.Fatalf("want SO body rejection:\n%s", page)
			}
		})
	}
	t.Run("non-so-2xx", func(t *testing.T) {
		srv, _ := feServer(t)
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		t.Cleanup(up.Close)
		cmbProvider(t, "CMB-PLAIN", up.URL)
		c := feClient(t)
		cmbSave(t, c, srv, comboStepJSON{Provider: "CMB-PLAIN"})
		if page := cmbRun(t, c, srv); !strings.Contains(page, "WINNER ON ROUND 1: CMB-PLAIN") {
			t.Fatalf("non-SO 2xx is reachability only:\n%s", page)
		}
	})
}

// The step's model id is sent verbatim as JSON, not trimmed or re-derived.
func TestCmbProbeBodyModelVerbatim(t *testing.T) {
	srv, _ := feServer(t)
	var body, ctype string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body, ctype = string(b), r.Header.Get("Content-Type")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(up.Close)
	cmbProvider(t, "CMB-M", up.URL)
	c := feClient(t)
	cmbSave(t, c, srv, comboStepJSON{Provider: "CMB-M", Model: "cloudflare/clef"})
	cmbRun(t, c, srv)
	if !strings.Contains(body, `"model":"cloudflare/clef"`) {
		t.Fatalf("probe body = %s", body)
	}
	if !strings.HasPrefix(ctype, "application/json") {
		t.Fatalf("probe content type = %q", ctype)
	}
}

// A step without a model asks for a model the provider actually serves; the SO
// default is only the last resort.
func TestCmbProbeModelFromRegistry(t *testing.T) {
	srv, home := feServer(t)
	var body string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(up.Close)
	cmbProvider(t, "CMB-M", up.URL)
	cmbModel(t, home, "CMB-M", "typesafe/jev-1.14")
	c := feClient(t)
	cmbSave(t, c, srv, comboStepJSON{Provider: "CMB-M"})
	cmbRun(t, c, srv)
	if !strings.Contains(body, `"model":"typesafe/jev-1.14"`) {
		t.Fatalf("probe asked for the wrong model: %s", body)
	}
}

// /api/combo/run takes explicit names, falls back to the stored combo, and caps
// the list; the JSON outcome is the same one the UI renders.
func TestCmbAPIComboRun(t *testing.T) {
	srv, _ := feServer(t)
	dead := cmbUpstream(t, http.StatusInternalServerError)
	live := cmbUpstream(t, http.StatusOK)
	cmbProvider(t, "CMB-A", dead.URL)
	cmbProvider(t, "CMB-B", live.URL)
	c := feClient(t)

	r := feJSON(t, c, srv, "/api/combo/run", `{"names":["CMB-A","CMB-B"]}`)
	if r.code != http.StatusOK {
		t.Fatalf("names run: %d %s", r.code, r.body)
	}
	var out ComboOutcome
	if err := json.Unmarshal([]byte(r.body), &out); err != nil {
		t.Fatalf("decode outcome: %v (%s)", err, r.body)
	}
	if out.Winner != "CMB-B" || out.Rounds != 1 || len(out.Steps) != 2 || out.Tried != 2 {
		t.Fatalf("names outcome = %+v", out)
	}

	cmbSave(t, c, srv, comboStepJSON{Provider: "CMB-B"})
	r = feJSON(t, c, srv, "/api/combo/run", `{}`)
	if r.code != http.StatusOK {
		t.Fatalf("stored run: %d %s", r.code, r.body)
	}
	var stored ComboOutcome
	if err := json.Unmarshal([]byte(r.body), &stored); err != nil {
		t.Fatalf("decode stored outcome: %v (%s)", err, r.body)
	}
	if stored.Winner != "CMB-B" || stored.Rounds != 1 || stored.Tried != 1 ||
		len(stored.Steps) != 1 || stored.Steps[0].Name != "CMB-B" || !stored.Steps[0].OK {
		t.Fatalf("stored outcome = %+v", stored)
	}

	names := make([]string, maxComboSteps+1)
	for i := range names {
		names[i] = "CMB-A"
	}
	payload, err := json.Marshal(map[string]any{"names": names})
	if err != nil {
		t.Fatal(err)
	}
	r = feJSON(t, c, srv, "/api/combo/run", string(payload))
	if r.code != http.StatusBadRequest || !strings.Contains(r.body, "too many names") {
		t.Fatalf("over-long names: %d %s", r.code, r.body)
	}
}

// The run endpoint is a write: GET and cross-origin POST are refused.
func TestCmbRunRejectsUnsafeRequests(t *testing.T) {
	srv, home := feServer(t)
	c := feClient(t)
	if r := feGet(t, c, srv, "/ui/combo/run"); r.code != http.StatusBadRequest {
		t.Fatalf("GET /ui/combo/run: %d %s", r.code, r.body)
	}
	if r := feCrossOrigin(t, c, srv, "/ui/combo/run", ""); r.code != http.StatusBadRequest {
		t.Fatalf("cross-origin run: %d %s", r.code, r.body)
	}
	if _, err := os.Stat(filepath.Join(home, routerDir, "combo.txt")); !os.IsNotExist(err) {
		t.Fatalf("rejected run touched state: %v", err)
	}
}

// Deleting a provider or model must not leave it in the combo (pruneCombo).
func TestCmbPruneVanishedModels(t *testing.T) {
	srv, home := feServer(t)
	up := cmbUpstream(t, http.StatusOK)
	cmbProvider(t, "CMB-A", up.URL)
	cmbProvider(t, "CMB-B", up.URL)
	c := feClient(t)
	cmbSave(t, c, srv, comboStepJSON{Provider: "CMB-A", Model: "m1"},
		comboStepJSON{Provider: "CMB-A", Model: "m2"}, comboStepJSON{Provider: "CMB-B", Model: "m1"})
	if err := pruneCombo("CMB-A", "m1"); err != nil {
		t.Fatalf("prune model: %v", err)
	}
	if got, want := cmbBytes(t, home), "CMB-A\tm2\nCMB-B\tm1\n"; got != want {
		t.Fatalf("after pruning a model = %q, want %q", got, want)
	}
	if err := pruneCombo("CMB-B", ""); err != nil {
		t.Fatalf("prune provider: %v", err)
	}
	if got, want := cmbBytes(t, home), "CMB-A\tm2\n"; got != want {
		t.Fatalf("after pruning a provider = %q, want %q", got, want)
	}
	before := cmbBytes(t, home)
	if err := pruneCombo("CMB-B", "m9"); err != nil {
		t.Fatalf("prune absent: %v", err)
	}
	if got := cmbBytes(t, home); got != before {
		t.Fatalf("pruning an absent step rewrote the file: %q", got)
	}
}

// A real SO envelope can exceed the old 4 KiB read: it must still win. A body
// past the cap is refused for its size, not reported as a malformed response.
func TestCmbSOBodySizeCap(t *testing.T) {
	soBody := func(pad int) string {
		return `{"answers":{"probe":{"type":"choice","choice":"yes","confidence":0.9}},"session_id":"` + strings.Repeat("a", pad) + `"}`
	}
	cases := []struct {
		name   string
		body   string
		live   bool
		detail string
	}{
		{"valid-8kib", soBody(8 << 10), true, "endpoint reachable"},
		{"over-cap", soBody(maxProbeBody), false, "system one response too large"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := feServer(t)
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(up.Close)
			cmbProvider(t, "CMB-SO", up.URL+"/v1/systemone")
			c := feClient(t)
			cmbSave(t, c, srv, comboStepJSON{Provider: "CMB-SO"})
			page := cmbRun(t, c, srv)
			if tc.live {
				if !strings.Contains(page, "WINNER ON ROUND 1: CMB-SO") || !strings.Contains(page, tc.detail) {
					t.Fatalf("a %d byte answers body must win:\n%s", len(tc.body), page)
				}
				return
			}
			if strings.Contains(page, "WINNER ON ROUND") {
				t.Fatalf("an oversized body must not win:\n%s", page)
			}
			if !strings.Contains(page, tc.detail) {
				t.Fatalf("want size reason %q:\n%s", tc.detail, page)
			}
			if strings.Contains(page, "invalid system one response") {
				t.Fatalf("size refusal was reported as a parse error:\n%s", page)
			}
		})
	}
}

// saveCombo must agree with loadCombo: a name the reader would drop is refused
// instead of being written and silently lost on the next read.
func TestCmbSaveRejectsOverlongProvider(t *testing.T) {
	_, home := feServer(t)
	boundary := strings.Repeat("P", maxProviderNameLen)
	if err := saveCombo([]stateStep{{Provider: boundary}}); err != nil {
		t.Fatalf("name at the limit rejected: %v", err)
	}
	if got, want := cmbBytes(t, home), boundary+"\t\n"; got != want {
		t.Fatalf("combo.txt = %q, want %q", got, want)
	}
	steps, err := loadCombo()
	if err != nil || len(steps) != 1 || steps[0].Provider != boundary {
		t.Fatalf("reader disagrees with writer: %+v (%v)", steps, err)
	}
	overlong := strings.Repeat("Q", maxProviderNameLen+1)
	err = saveCombo([]stateStep{{Provider: overlong}})
	if err == nil {
		t.Fatalf("over-long provider name was accepted")
	}
	if !strings.Contains(err.Error(), "too long") {
		t.Fatalf("error does not name the problem: %v", err)
	}
	if strings.Contains(err.Error(), overlong) {
		t.Fatalf("error echoed the rejected name: %v", err)
	}
	if got, want := cmbBytes(t, home), boundary+"\t\n"; got != want {
		t.Fatalf("refused save replaced the good combo: %q", got)
	}
}

// The circuit breaker is keyed by the full step name (provider/model), so a
// dead model must not lock out its live sibling.
func TestCmbBreakerKeyedByModel(t *testing.T) {
	srv, _ := feServer(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), `"model":"m1"`) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(up.Close)
	cmbProvider(t, "CMB-A", up.URL)
	c := feClient(t)

	cmbSave(t, c, srv, comboStepJSON{Provider: "CMB-A", Model: "m1"})
	if page := cmbRun(t, c, srv); !strings.Contains(page, "NO WINNER AFTER 3 ROUNDS") {
		t.Fatalf("dead model must exhaust the rounds:\n%s", page)
	}
	// Same provider, other model: its own (closed) breaker still wins.
	cmbSave(t, c, srv, comboStepJSON{Provider: "CMB-A", Model: "m2"})
	if page := cmbRun(t, c, srv); !strings.Contains(page, "WINNER ON ROUND 1: CMB-A/m2") {
		t.Fatalf("a model break must not lock out the provider:\n%s", page)
	}
	// The dead model's own breaker is open and is skipped without a request.
	cmbSave(t, c, srv, comboStepJSON{Provider: "CMB-A", Model: "m1"})
	page := cmbRun(t, c, srv)
	if strings.Contains(page, "WINNER ON ROUND") || !strings.Contains(page, "circuit_open | recent failures") {
		t.Fatalf("expected an open circuit for CMB-A/m1:\n%s", page)
	}
	if n := cmbRows(t, page); n != comboMaxRounds {
		t.Fatalf("want %d skipped rows, got %d:\n%s", comboMaxRounds, n, page)
	}
}
