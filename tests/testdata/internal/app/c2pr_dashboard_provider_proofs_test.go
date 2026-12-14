package app

// Untagged end-to-end proofs for the dashboard path: the rendered add-provider
// control, a real HTTP form POST through the dashboard mux, the persisted
// registry row, and the same row reached by the decision pool. Every helper
// carries the c2_ prefix so it cannot collide with the flat package namespace.
// pe1_soendpoint_reject_test.go owns the baked-base probe table and d1 owns the
// unit-level SO call sites; this file covers the dashboard-to-decision link.

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// c2StubSO is a real loopback System One endpoint. It records every POST so the
// "exactly one POST per decision" claim is checked on the wire, not inferred.
type c2StubSO struct {
	url string
	mu  sync.Mutex
	n   int
	got []string
}

func (s *c2StubSO) handler(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	s.mu.Lock()
	s.n++
	s.got = append(s.got, string(b))
	s.mu.Unlock()
	_, _ = fmt.Fprint(w, `{"answers":{"gate":{"type":"choice","choice":"inside","confidence":0.95}}}`)
}

func (s *c2StubSO) posts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n
}

func (s *c2StubSO) bodies() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.got, "\n")
}

// c2ServeSO starts the stub. It is not pinned as soEndpoint: the dashboard-added
// provider must be the pool entry the decision reaches, with the default
// soEndpoint kept intact so soPool reads the combo.
func c2ServeSO(t *testing.T) *c2StubSO {
	t.Helper()
	s := &c2StubSO{}
	srv := httptest.NewServer(http.HandlerFunc(s.handler))
	s.url = srv.URL
	t.Cleanup(srv.Close)
	return s
}

// c2Hermetic pins HOME and every SO/router knob before any router state is read.
func c2Hermetic(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	t.Setenv("EVREN_API_KEY", "c2pr-proof-key")
	t.Setenv("WALSY_SO_ENDPOINT", "")
	t.Setenv("WALSY_ROUTER_RETRY_BUDGET", "20")
	routerReset()
}

// c2RealClient refuses redirects so the dashboard's 303 is inspected, not
// followed.
func c2RealClient() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

// c2PostForm submits a real same-origin form POST, the way the rendered page
// does.
func c2PostForm(t *testing.T, client *http.Client, target, origin string, form url.Values) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// c2Get reads one dashboard page over real HTTP.
func c2Get(t *testing.T, client *http.Client, target string) (int, string) {
	t.Helper()
	resp, err := client.Get(target)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func c2RegistryRow(t *testing.T, name string) (provider, bool) {
	t.Helper()
	reg, err := loadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range reg {
		if p.Name == name {
			return p, true
		}
	}
	return provider{}, false
}

// TestC2PRAddProviderButtonRoutesDecision drives the rendered + ADD PROVIDER
// control over real HTTP, proves the row persisted and is listed, then proves
// the same row is the base the next decision actually POSTs to exactly once.
func TestC2PRAddProviderButtonRoutesDecision(t *testing.T) {
	c2Hermetic(t)
	stub := c2ServeSO(t)
	oldEndpoint := soEndpoint
	t.Cleanup(func() { soEndpoint = oldEndpoint })

	srv, host := dashboardTestServer(t)
	client := c2RealClient()
	origin := "http://" + host

	// The home document must render the control this test drives.
	status, home := c2Get(t, client, srv.URL+"/")
	if status != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", status)
	}
	for _, want := range []string{`action="/ui/providers"`, "ADD PROVIDER", `name="keyEnv"`} {
		if !strings.Contains(home, want) {
			t.Fatalf("home document missing add-provider control %q", want)
		}
	}

	const name = "C2PR Local Judge"
	base := stub.url + "/v1/systemone"
	resp, _ := c2PostForm(t, client, srv.URL+"/ui/providers", origin, url.Values{
		"name":   {name},
		"base":   {base},
		"keyEnv": {"C2PR_KEY"},
	})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("real POST /ui/providers = %d, want 303", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/?msg=PROVIDER+SAVED" {
		t.Fatalf("add-provider redirect = %q, want saved toast", loc)
	}

	row, ok := c2RegistryRow(t, name)
	if !ok {
		t.Fatal("added provider missing from the reloaded registry")
	}
	if row.Base != base || row.KeyEnv != "C2PR_KEY" {
		t.Fatalf("persisted row = %+v, want base %q keyEnv C2PR_KEY", row, base)
	}

	// The row is listed and its sheet link resolves through the dashboard mux.
	status, home = c2Get(t, client, srv.URL+"/")
	if status != http.StatusOK || !strings.Contains(home, name) {
		t.Fatalf("home after save: status %d, lists provider %v", status, strings.Contains(home, name))
	}
	status, sheet := c2Get(t, client, srv.URL+"/ui/providers/sheet?name="+url.QueryEscape(name))
	if status != http.StatusOK || !strings.Contains(sheet, base) {
		t.Fatalf("provider sheet: status %d, shows base %v", status, strings.Contains(sheet, base))
	}

	// A model and a combo step are what link a registry row into the SO pool.
	if resp, _ := c2PostForm(t, client, srv.URL+"/ui/providers/models", origin, url.Values{
		"name": {name}, "action": {"add"}, "model": {"c2/clef"},
	}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("add model = %d, want 303", resp.StatusCode)
	}
	if resp, _ := c2PostForm(t, client, srv.URL+"/ui/combo/add", origin, url.Values{
		"provider": {name}, "model": {"c2/clef"},
	}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("add combo step = %d, want 303", resp.StatusCode)
	}

	// Only the default endpoint grows soPool from the combo.
	soEndpoint = soEndpointDefaultBase
	pooled := false
	for _, c := range soPool() {
		if c.Name == name {
			pooled = true
			if c.Base != base {
				t.Fatalf("pool candidate base = %q, want the dashboard row %q", c.Base, base)
			}
		}
	}
	if !pooled {
		t.Fatalf("dashboard-added provider is not in the decision pool: %+v", soPool())
	}

	// One decision, through the real hub; the pool's first candidate is this row.
	out := toolsDecide("intake.scope", "c2pr dashboard added provider must judge this state", "before-model", false)
	if !strings.Contains(out, `"label":"inside"`) || !strings.Contains(out, `"admitted":true`) {
		t.Fatalf("toolsDecide reply = %s, want admitted inside", out)
	}
	if got := stub.posts(); got != 1 {
		t.Fatalf("decision made %d SO POSTs, want exactly 1", got)
	}
	if !strings.Contains(stub.bodies(), "dashboard added provider must judge") {
		t.Fatalf("SO wire body missing the decision state: %q", stub.bodies())
	}
}

// TestC2PRFullRegistryLinksRenderSheets walks every provider the dashboard
// serves, proves its base passes the outbound boundary, its /systemone rows are
// the wire path the decision hub uses, and both its home entry and sheet link
// resolve. A base or link that drifts away from the rest is caught here.
func TestC2PRFullRegistryLinksRenderSheets(t *testing.T) {
	c2Hermetic(t)
	h := NewDashboardHandler()

	view, err := providerView()
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Providers) != len(bakedProviders) {
		t.Fatalf("fresh HOME lists %d providers, want the %d baked ones", len(view.Providers), len(bakedProviders))
	}

	home := httptest.NewRecorder()
	h.ServeHTTP(home, dashRequest(http.MethodGet, "/", nil))
	if home.Code != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", home.Code)
	}
	homeBody := home.Body.String()

	seen := make(map[string]bool, len(view.Providers))
	for _, p := range view.Providers {
		if p.Name == "" {
			t.Fatal("registry row with an empty name")
		}
		if seen[p.Name] {
			t.Fatalf("registry name %q listed twice", p.Name)
		}
		seen[p.Name] = true

		if reason := SOEndpointRejectReason(p.Base); reason != "" {
			t.Fatalf("%s base %q rejected: %s", p.Name, p.Base, reason)
		}
		if strings.HasSuffix(p.Base, "/v1/systemone") && !isSOEndpoint(p.Base) {
			t.Fatalf("%s base %q is not the SO decision wire path", p.Name, p.Base)
		}
		if !strings.Contains(homeBody, p.Name) {
			t.Fatalf("%s missing from the home provider list", p.Name)
		}

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, dashRequest(http.MethodGet, "/ui/providers/sheet?name="+url.QueryEscape(p.Name), nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s sheet link = %d, want 200", p.Name, rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, p.Name) || !strings.Contains(body, `action="/ui/providers/endpoint"`) {
			t.Fatalf("%s sheet did not render its own config form", p.Name)
		}
	}
}
