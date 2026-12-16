package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func edgeSOStub(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(io.LimitReader(r.Body, 1<<20))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.93,"criteria":{"yes":"admit","no":"pass","other":"ambiguous"},"probabilities":{"yes":0.93,"no":0.04,"other":0.03}}},"usage":{}}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func edgeCapsParams(name string) map[string]any {
	return map[string]any{
		"name":       name,
		"arguments":  map[string]any{},
		"state":      "classify this request",
		"phase":      "before_model",
		"need_label": true,
		"no_scratch": true,
		"safe":       true,
		"reversible": true,
		"authority":  true,
		"calibrated": true,
		"opt_in":     true,
	}
}

func TestEdgeHTTPPromotionMissingNotification202(t *testing.T) {
	so := edgeSOStub(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EVREN_API_KEY", "edge-dummy-key")
	t.Setenv("WALSY_SO_ENDPOINT", so.URL)
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	old := soEndpoint
	soEndpoint = so.URL
	t.Cleanup(func() { soEndpoint = old })
	t.Cleanup(routerReset)
	routerReset()

	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  "tools/call",
		"params":  edgeCapsParams("sim.tool"),
	})
	if err != nil {
		t.Fatal(err)
	}
	h := mcpHTTPHandlerUpstream("")
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("promotion-blocked notification status = %d, want 202; body %q", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("promotion-blocked notification body = %q, want empty", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); strings.Contains(ct, "application/json") {
		t.Fatalf("promotion-blocked notification content-type = %q, want no JSON", ct)
	}
}

func TestEdgeHTTPPromotionMissingUppercaseMethod(t *testing.T) {
	so := edgeSOStub(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EVREN_API_KEY", "edge-dummy-key")
	t.Setenv("WALSY_SO_ENDPOINT", so.URL)
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	old := soEndpoint
	soEndpoint = so.URL
	t.Cleanup(func() { soEndpoint = old })
	t.Cleanup(routerReset)
	routerReset()

	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      7,
		"method":  "Tools/Call",
		"params":  edgeCapsParams("sim.tool"),
	})
	if err != nil {
		t.Fatal(err)
	}
	h := mcpHTTPHandlerUpstream("")
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "promotion preconditions missing") {
		t.Fatalf("uppercase promotion check = %d %q, want promotion refusal", rec.Code, rec.Body.String())
	}
}

func TestEdgeHTTPDeniedGateConsumesNoSessionPin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EVREN_API_KEY", "")
	t.Setenv("WALSY_ROUTER_DENY", "read_file")
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	t.Cleanup(routerReset)
	routerReset()

	h := mcpHTTPHandlerUpstream("")
	denied := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_file"}}`)
	for i := 0; i < maxSessionPins+8; i++ {
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(denied))
		req.Header.Set(mcpSessionHeader, "denied-"+strconv.Itoa(i))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "-32001") {
			t.Fatalf("denied request %d = %d %q, want gate refusal", i, rec.Code, rec.Body.String())
		}
	}

	legit, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      99,
		"method":  "initialize",
		"params":  edgeCapsParams(""),
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(legit))
	req.Header.Set(mcpSessionHeader, "legit-after-denied")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), legit) {
		t.Fatalf("legitimate session after gate refusals = %d %q, want 200 echoed frame", rec.Code, rec.Body.String())
	}
}

func TestEdgeHTTPNotification202KeepsUpstreamSessionHeader(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EVREN_API_KEY", "")
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	t.Cleanup(routerReset)
	routerReset()

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(mcpSessionHeader, "up-session-42")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":null,"result":{}}`)
	}))
	t.Cleanup(up.Close)

	h := mcpHTTPHandlerUpstream(up.URL)
	note := []byte(`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`)
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(note))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted || rec.Body.Len() != 0 {
		t.Fatalf("upstream notification = %d %q, want 202 empty body", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get(mcpSessionHeader); got != "up-session-42" {
		t.Fatalf("%s = %q, want upstream session header preserved on 202", mcpSessionHeader, got)
	}
	if ct := rec.Header().Get("Content-Type"); strings.Contains(ct, "application/json") {
		t.Fatalf("202 notification content-type = %q, want no JSON", ct)
	}
}
