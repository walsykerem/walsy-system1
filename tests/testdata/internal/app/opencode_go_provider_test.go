package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// OpenCode Go is a first-class baked slot: documented Go System One endpoint,
// standard OpenCode key env name, no key claimed until the operator adds one.
func TestOpenCodeGoProviderBakedAndKeyless(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	view, err := providerView()
	if err != nil {
		t.Fatal(err)
	}
	var found *dashboardProvider
	for i := range view.Providers {
		if view.Providers[i].Name == "OpenCode Go" {
			found = &view.Providers[i]
			break
		}
	}
	if found == nil {
		t.Fatal("OpenCode Go missing from provider list")
	}
	if found.Base != "https://opencode.ai/inference/go/systemone/v1/systemone" {
		t.Fatalf("base = %q", found.Base)
	}
	if found.KeyEnv != "OPENCODE_API_KEY" {
		t.Fatalf("key_env = %q", found.KeyEnv)
	}
	if !found.Baked {
		t.Fatal("OpenCode Go must be a built-in provider")
	}
	if found.KeySet {
		t.Fatal("OpenCode Go must not report a key before one is saved")
	}
	if !validProviderBase(found.Base) {
		t.Fatal("documented Go endpoint rejected by base validation")
	}
	// The Go decision model id is bare; opencode-go/ is the OpenCode client
	// prefix, not the model id sent in the System One body.
	if !validModel("jev-1.14") {
		t.Fatal("Go decision model id rejected")
	}
	if err := saveModels(map[string][]string{"OpenCode Go": {"jev-1.14"}}); err != nil {
		t.Fatal(err)
	}
	view, err = providerView()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range view.Providers {
		if p.Name == "OpenCode Go" {
			if len(p.Models) != 1 || p.Models[0] != "jev-1.14" {
				t.Fatalf("models = %v, want [jev-1.14]", p.Models)
			}
			return
		}
	}
	t.Fatal("OpenCode Go disappeared after saving its model")
}

// UI and JSON add-provider paths must land in the same backend registry and
// show up in the provider list with keyless status; a bad base is refused.
func TestAddProviderFlowUIToAPI(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	h := NewDashboardHandler()

	bad := postFormTest(t, h, "/ui/providers", addProviderForm(
		"E2E ADD", "http://remote.example.com/v1", "E2E_KEY"))
	if bad.Code != http.StatusOK || !strings.Contains(bad.Body.String(), "PROVIDER SAVE FAILED: BASE REJECTED") {
		t.Fatalf("invalid base: status = %d body = %q", bad.Code, bad.Body.String())
	}

	good := postFormTest(t, h, "/ui/providers", addProviderForm(
		"E2E ADD", "https://api.example.com/v1", "E2E_KEY"))
	if good.Code != http.StatusSeeOther || !strings.Contains(good.Header().Get("Location"), "msg=PROVIDER+SAVED") {
		t.Fatalf("valid save: status = %d location = %q", good.Code, good.Header().Get("Location"))
	}

	body, err := json.Marshal(saveProviderRequest{Name: "E2E JSON", Base: "https://api.example.com/v2", KeyEnv: "E2E_JSON_KEY"})
	if err != nil {
		t.Fatal(err)
	}
	req := dashRequest(http.MethodPost, "/api/providers", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	jsonRec := httptest.NewRecorder()
	h.ServeHTTP(jsonRec, req)
	if jsonRec.Code != http.StatusOK || !strings.Contains(jsonRec.Body.String(), `"ok":true`) {
		t.Fatalf("json save: status = %d body = %q", jsonRec.Code, jsonRec.Body.String())
	}

	list := httptest.NewRecorder()
	h.ServeHTTP(list, dashRequest(http.MethodGet, "/api/providers", nil))
	if list.Code != http.StatusOK {
		t.Fatalf("provider list: status = %d", list.Code)
	}
	var out providersResponse
	if err := json.Unmarshal(list.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	want := map[string]struct{ base, keyEnv string }{
		"E2E ADD":  {"https://api.example.com/v1", "E2E_KEY"},
		"E2E JSON": {"https://api.example.com/v2", "E2E_JSON_KEY"},
	}
	for name, fields := range want {
		found := false
		for _, p := range out.Providers {
			if p.Name != name {
				continue
			}
			found = true
			if p.Base != fields.base || p.KeyEnv != fields.keyEnv || p.KeySet || p.Baked {
				t.Fatalf("%s = %+v", name, p)
			}
		}
		if !found {
			t.Fatalf("provider list missing %s", name)
		}
	}
}
