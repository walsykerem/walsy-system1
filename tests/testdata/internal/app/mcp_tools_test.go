package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A single frame that never terminates before the byte cap must stop the tools
// server without producing a reply or allocating without bound.
func TestToolsServerRejectsOversizedFrame(t *testing.T) {
	frame := `{"id":1,"method":"tools/call","params":"` + strings.Repeat("a", maxStdioFrame+1)
	out := &strings.Builder{}
	runToolsServer(strings.NewReader(frame), out)
	if out.Len() != 0 {
		t.Fatalf("oversized frame produced output: %q", out.String())
	}
}

// A broken frame must not take the session down: the frames after it are
// still served. The old stream decoder stopped at the first syntax error, so
// one malformed line silently killed every later frame.
func TestToolsServerKeepsServingAfterBrokenFrame(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	out := &strings.Builder{}
	runToolsServer(strings.NewReader("not json at all\n"+pingFrame), out)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("replies = %d, want only the ping after the broken frame: %q", len(lines), out.String())
	}
	var reply struct {
		ID     int            `json:"id"`
		Result map[string]any `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &reply); err != nil {
		t.Fatalf("ping reply not JSON: %v: %s", err, lines[0])
	}
	if reply.ID != 1 || reply.Result == nil {
		t.Fatalf("ping after a broken frame = %s", lines[0])
	}
}

func toolsSession(t *testing.T, frames ...string) []map[string]any {
	t.Helper()
	out := &strings.Builder{}
	runToolsServer(strings.NewReader(strings.Join(frames, "\n")+"\n"), out)
	var replies []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("bad reply %q: %v", line, err)
		}
		replies = append(replies, m)
	}
	return replies
}

func TestReplayCacheBoundsEntriesAndBytes(t *testing.T) {
	c := newReplayCache()
	key := func(i int) [32]byte {
		var k [32]byte
		k[0] = byte(i)
		return k
	}
	c.put(key(1), map[string]any{"id": 1}, 10)
	c.put(key(2), map[string]any{"id": 2}, replayMaxBytes-5)
	if _, ok := c.get(key(1)); ok {
		t.Fatal("byte overflow did not reset cache")
	}
	if c.bytes != replayMaxBytes-5 || len(c.entries) != 1 {
		t.Fatalf("cache bytes=%d entries=%d after reset", c.bytes, len(c.entries))
	}
	c.put(key(3), map[string]any{"id": 3}, replayMaxBytes+1)
	if _, ok := c.get(key(3)); ok {
		t.Fatal("oversized reply was cached")
	}
	for i := 0; i < replayMax; i++ {
		c.put(key(i%255+4), map[string]any{"id": i}, 1)
	}
	if len(c.entries) > replayMax || c.bytes > replayMaxBytes {
		t.Fatalf("cache grew past bounds: entries=%d bytes=%d", len(c.entries), c.bytes)
	}
}

func TestToolsServerInitializeListAndCall(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	replies := toolsSession(t,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"system1_status","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"nope","arguments":{}}}`,
	)
	if len(replies) != 4 {
		t.Fatalf("replies = %d, want 4 (notification must be ignored)", len(replies))
	}
	info := replies[0]["result"].(map[string]any)["serverInfo"].(map[string]any)
	if info["name"] != "walsy-system1" {
		t.Fatalf("serverInfo = %v", info)
	}
	tools := replies[1]["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 3 {
		t.Fatalf("tools = %v", tools)
	}
	var decide map[string]any
	for _, raw := range tools {
		def := raw.(map[string]any)
		if def["name"] == "system1_decide" {
			decide = def
		}
	}
	if decide == nil {
		t.Fatalf("system1_decide missing from tools/list: %v", tools)
	}
	schema := decide["inputSchema"].(map[string]any)
	props := schema["properties"].(map[string]any)
	for _, k := range []string{"item", "state", "phase", "strict"} {
		if _, ok := props[k]; !ok {
			t.Fatalf("inputSchema missing %q: %v", k, props)
		}
	}
	req := schema["required"].([]any)
	if len(req) != 2 || req[0] != "item" || req[1] != "state" {
		t.Fatalf("required = %v", req)
	}
	text := replies[2]["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var status map[string]any
	if err := json.Unmarshal([]byte(text), &status); err != nil {
		t.Fatalf("status text not JSON: %v", err)
	}
	if _, ok := status["providers"]; !ok {
		t.Fatalf("status missing providers: %s", text)
	}
	if replies[3]["error"].(map[string]any)["code"] != float64(-32602) {
		t.Fatalf("unknown tool error = %v", replies[3]["error"])
	}
}

func TestToolsDecideTable(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EVREN_API_KEY", "test-key")
	const defaultBody = `{"answers":{"gate":{"type":"choice","choice":"chat","confidence":0.95}}}`
	hits := 0
	status, body := http.StatusOK, defaultBody
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	origEndpoint, origClient := soEndpoint, soClient
	soEndpoint, soClient = srv.URL, srv.Client()
	defer func() { soEndpoint, soClient = origEndpoint, origClient }()

	cases := []struct {
		name     string
		item     string
		state    string
		status   int
		body     string
		wantHits int
		want     map[string]any
	}{
		{
			name: "local item makes no model call", item: "reasoning.priority", state: "decide which item next",
			want: map[string]any{"item": "reasoning.priority", "admitted": false, "local": true, "steer": "decide locally, no model call"},
		},
		{
			name: "non-proceed label is not admitted", item: "intake.intent", state: "decide intake intent",
			wantHits: 1,
			want: map[string]any{"item": "intake.intent", "label": "chat", "admitted": false, "confidence": 0.95,
				"steer": "hand to main LLM"},
		},
		{
			name: "transport error is an error object", item: "intake.intent", state: "decide intake intent",
			status: http.StatusInternalServerError, body: `{}`, wantHits: 1,
			want: map[string]any{"error": "model unavailable or answer outside the item's label set"},
		},
		{
			name: "low confidence is an error object", item: "intake.intent", state: "decide intake intent",
			body: `{"answers":{"gate":{"type":"choice","choice":"other","confidence":0.5}}}`, wantHits: 1,
			want: map[string]any{"error": "model unavailable or answer outside the item's label set"},
		},
		{
			name: "unknown item is an error object", item: "no.such.item", state: "anything",
			wantHits: -1,
			want:     map[string]any{"error": "unknown item"},
		},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			hits, status, body = 0, http.StatusOK, defaultBody
			if c.status != 0 {
				status = c.status
			}
			if c.body != "" {
				body = c.body
			}
			frame := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"system1_decide","arguments":{"item":%q,"state":%q}}}`, i+1, c.item, c.state)
			replies := toolsSession(t, frame)
			if len(replies) != 1 {
				t.Fatalf("replies = %d, want 1: %v", len(replies), replies)
			}
			text := replies[0]["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
			var got map[string]any
			if err := json.Unmarshal([]byte(text), &got); err != nil {
				t.Fatalf("reply not JSON: %q: %v", text, err)
			}
			for k, want := range c.want {
				if got[k] != want {
					t.Fatalf("%s = %v, want %v (reply %s)", k, got[k], want, text)
				}
			}
			if _, leaked := got["state"]; leaked {
				t.Fatalf("raw state leaked: %s", text)
			}
			if strings.Contains(text, "test-key") {
				t.Fatalf("key material leaked: %s", text)
			}
			if c.wantHits >= 0 && hits != c.wantHits {
				t.Fatalf("model calls = %d, want %d", hits, c.wantHits)
			}
		})
	}
}

// A tools/call naming an MCP tool outside the policy fails closed with a
// JSON-RPC error before the tool runs.
func TestToolsServerMCPPolicyRefusesCall(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	writeMCPPolicy(t, RouterPolicy{MCPServers: map[string]MCPPolicy{
		"github": {AllowedTools: []string{"read_file"}, AllowedHosts: []string{"api.github.com"}},
	}})
	replies := toolsSession(t, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"github/delete_repo"}}`)
	if len(replies) != 1 {
		t.Fatalf("replies = %d", len(replies))
	}
	e, ok := replies[0]["error"].(map[string]any)
	if !ok || !strings.Contains(fmt.Sprint(e["message"]), "mcp_policy") {
		t.Fatalf("reply = %+v, want mcp_policy error", replies[0])
	}
}
