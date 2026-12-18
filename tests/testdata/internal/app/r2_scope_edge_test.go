package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestR2ToolsDecideInvalidArgsNeverReachSO(t *testing.T) {
	cases := []struct {
		name string
		args string
	}{
		{"missing state", `{"item":"intake.intent"}`},
		{"missing item", `{"state":"classify this request"}`},
		{"empty args", `{}`},
		{"empty state", `{"item":"intake.intent","state":""}`},
		{"non-string state", `{"item":"intake.intent","state":5}`},
		{"non-string phase", `{"item":"intake.intent","state":"x","phase":7}`},
		{"non-bool strict", `{"item":"intake.intent","state":"x","strict":"yes"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := w25_env(t, "advisory")
			var out bytes.Buffer
			frame := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"system1_decide","arguments":%s}}`, tc.args)
			runToolsServer(strings.NewReader(frame+"\n"), &out)
			if got := stub.count(); got != 0 {
				t.Fatalf("invalid decide args reached System One: %d POST(s); reply=%s", got, out.String())
			}
			if strings.TrimSpace(out.String()) == "" {
				t.Fatal("invalid decide args produced no reply")
			}
		})
	}
}

func TestR2DashboardDecodeRequestContentTypeMediaType(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	post := func(name, contentType string) int {
		body := fmt.Sprintf(`{"name":%q,"text":"hello"}`, name)
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/prompts", strings.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		rec := httptest.NewRecorder()
		NewDashboardHandler().ServeHTTP(rec, req)
		return rec.Code
	}
	if code := post("r2-ct-upper", "Application/JSON; Charset=UTF-8"); code != http.StatusOK {
		t.Fatalf("Application/JSON rejected: status %d", code)
	}
	if code := post("r2-ct-notjson", "application/jsonschema"); code != http.StatusBadRequest {
		t.Fatalf("application/jsonschema accepted: status %d", code)
	}
}

func TestR2KeytestAcceptsAny2xx(t *testing.T) {
	for _, status := range []int{http.StatusCreated, http.StatusNoContent} {
		t.Run(fmt.Sprintf("status_%d", status), func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
			}))
			defer upstream.Close()
			if err := saveCustomProvider("R2-2XX", upstream.URL, "R2_2XX_KEY"); err != nil {
				t.Fatal(err)
			}
			if err := saveModels(map[string][]string{"R2-2XX": {"probe-model"}}); err != nil {
				t.Fatal(err)
			}
			if err := saveKey("R2-2XX", "sk-r2-key"); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/keytest", strings.NewReader(`{"provider":"R2-2XX","model":"probe-model"}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			NewDashboardHandler().ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("keytest HTTP status = %d body=%s", rec.Code, rec.Body.String())
			}
			var out struct {
				Status int    `json:"status"`
				Result string `json:"result"`
				Winner string `json:"winner"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("keytest body not JSON: %v %q", err, rec.Body.String())
			}
			if out.Status != http.StatusOK || out.Winner != "probe-model" || out.Result != "WINNER probe-model" {
				t.Fatalf("upstream %d keytest = %+v, want WINNER probe-model", status, out)
			}
		})
	}
}

func TestR2ComboSlashProviderUsesConfiguredModel(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := saveModels(map[string][]string{"ORG/PROVIDER": {"typesafe/jev-1.14"}}); err != nil {
		t.Fatal(err)
	}
	if got := comboModel(ComboStep{Name: "ORG/PROVIDER"}); got != "typesafe/jev-1.14" {
		t.Fatalf("slash provider model = %q, want configured typesafe/jev-1.14", got)
	}
	if got := comboModel(ComboStep{Name: "p/cloudflare/clef"}); got != "clef" {
		t.Fatalf("legacy provider/model name model = %q, want clef", got)
	}
}

func TestR2ReleaseAcceptsProviderEcho(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "advisory")
	t.Setenv("EVREN_API_KEY", "r2-release-key")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"clef","provider":"evren","answers":{"release":{"type":"Choice","choice":" Complete ","confidence":0.95}}}`))
	}))
	defer upstream.Close()
	origEndpoint, origClient := soEndpoint, soClient
	soEndpoint, soClient = upstream.URL, upstream.Client()
	defer func() { soEndpoint, soClient = origEndpoint, origClient }()

	body := `{"criteria":{"f1_build_equivalence":true,"verify_pass":true,"so_final_complete":true,"m1_approval":true}}`
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/release", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	NewDashboardHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("release status = %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		StableRelease bool `json:"stable_release"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("release body not JSON: %v %q", err, rec.Body.String())
	}
	if !out.StableRelease {
		t.Fatalf("provider/type variant complete SO reply rejected: %s", rec.Body.String())
	}
}

func TestR2PrefixWriterChunkBoundary(t *testing.T) {
	var buf bytes.Buffer
	p := &prefixWriter{w: &buf, prefix: []byte("upstream: ")}
	if _, err := p.Write([]byte("hel")); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Write([]byte("lo\n{\"seq\":9}\n")); err != nil {
		t.Fatal(err)
	}
	want := "upstream: hello\nupstream: {\"seq\":9}\n"
	if got := buf.String(); got != want {
		t.Fatalf("prefixWriter output = %q, want %q", got, want)
	}
}

func TestR2DashboardReachableRejectsNonLoopback(t *testing.T) {
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	addr := fmt.Sprintf("0.0.0.0:%d", port)
	if dashboardReachable(addr) {
		t.Fatalf("non-loopback dashboard addr %q accepted as reachable", addr)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "dashboard-open.json")
	prev, _ := json.Marshal(dashboardClaim{PID: os.Getpid(), Addr: addr})
	if err := os.WriteFile(path, prev, 0600); err != nil {
		t.Fatal(err)
	}
	got, ok, err := claimOwner(path, dashboardClaim{PID: 42, Addr: "127.0.0.1:12345"}, func(c dashboardClaim) bool {
		return processAlive(c.PID) && dashboardReachable(c.Addr)
	})
	if err != nil {
		t.Fatal(err)
	}
	if !ok || got.PID != 42 {
		t.Fatalf("claimOwner = %+v ok=%v, want replaced non-loopback claim", got, ok)
	}

	hit := make(chan struct{}, 1)
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv2 := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case hit <- struct{}{}:
		default:
		}
		w.WriteHeader(http.StatusInternalServerError)
	})}
	go func() { _ = srv2.Serve(ln2) }()
	defer srv2.Close()
	if !dashboardReachable(ln2.Addr().String()) {
		t.Fatal("listening loopback dashboard not reachable")
	}
	select {
	case <-hit:
		t.Fatal("reachability probe hit dashboard HTTP handler")
	default:
	}
}

func TestR2BuildSOStateKeepsToolArgumentsWithoutStringState(t *testing.T) {
	raw := `{"method":"tools/call","tool":"read_file","arguments":{"path":"/tmp/proof"},"opt_in":true}`
	state, err := buildSOStateDetailed(raw)
	if err != nil {
		t.Fatal(err)
	}
	var e stateEnvelope
	if err := json.Unmarshal([]byte(state), &e); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e.State, `"arguments"`) || !strings.Contains(e.State, "/tmp/proof") {
		t.Fatalf("tool arguments dropped from SO state: %q", e.State)
	}
	if e.State == "decide: " || strings.TrimSpace(e.State) == "decide:" {
		t.Fatalf("empty prompt synthesized a shadowing state: %q", e.State)
	}
}
