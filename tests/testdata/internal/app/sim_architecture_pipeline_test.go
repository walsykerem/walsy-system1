//go:build archive

package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestSimArchitecturePipeline(t *testing.T) {
	layers := []struct {
		name   string
		file   string
		symbol string
	}{
		{"stdio", "internal/app/transport_stdio.go", "relayStdio"},
		{"unix", "internal/app/transport_unix.go", "serveUnix"},
		{"http", "internal/app/transport_http.go", "serveHTTP"},
		{"dashboard", "internal/app/dashboard.go", "startDashboardWithMCP"},
		{"tools", "internal/app/mcp_tools.go", "runToolsServer"},
		{"bridge", "internal/app/decision_bridge.go", "decideFrameDetailedInner"},
		{"route", "internal/app/route.go", "buildState"},
		{"gate", "internal/app/gate.go", "soDecision"},
		{"cache", "internal/app/cache.go", "newShardedCache"},
		{"skeleton", "internal/app/state_skeleton.go", "buildStateSkeleton"},
	}
	var trace []string
	for _, l := range layers {
		b, err := os.ReadFile(l.file)
		if err != nil {
			t.Fatalf("%s: %v", l.file, err)
		}
		if !strings.Contains(string(b), l.symbol) {
			t.Fatalf("%s missing %s", l.file, l.symbol)
		}
		trace = append(trace, l.name)
	}

	stub := w25_env(t, "advisory")
	stub.setReply(loopChoiceReply("go", 0.9, 0.95))
	frame := loopFrame(7, `{}`)

	var toolsOut bytes.Buffer
	runToolsServer(bytes.NewReader(frame), &toolsOut)
	if !json.Valid(toolsOut.Bytes()) {
		t.Fatalf("tools reply invalid: %q", toolsOut.String())
	}
	trace = append(trace, "tools-run")

	d := newDecisionBridge()
	r1, _ := d.decideFrameDetailed(frame)
	r2, _ := d.decideFrameDetailed(frame)
	if r1.Decision == "" || r2.Decision == "" || r1.Decision != r2.Decision {
		t.Fatalf("decision unstable: %+v %+v", r1, r2)
	}
	trace = append(trace, "bridge-run", "cache-run")

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var f map[string]any
		if err := json.NewDecoder(r.Body).Decode(&f); err != nil {
			t.Fatal(err)
		}
		f["id"] = 999
		f["upstream_seen"] = true
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(f)
	}))
	defer up.Close()
	srv := httptest.NewServer(mcpHTTPHandlerUpstream(up.URL))
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/mcp", "application/json", bytes.NewReader(frame))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got["id"] != float64(999) || got["upstream_seen"] != true {
		t.Fatalf("upstream frame not relayed: %+v", got)
	}
	trace = append(trace, "http-run")

	want := "stdio,unix,http,dashboard,tools,bridge,route,gate,cache,skeleton,tools-run,bridge-run,cache-run,http-run"
	if got := strings.Join(trace, ","); got != want {
		t.Fatalf("trace = %s, want %s", got, want)
	}
}
