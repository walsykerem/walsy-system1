package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestR1MCPFramesMalformedLinesAndErrorPaths(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EVREN_API_KEY", "")
	t.Setenv("WALSY_SO_MODE", "advisory")
	replies := toolsSession(t,
		`SELECT * FROM frames WHERE broken;`,
		`{"jsonrpc":"2.0","id":90,"method":"tools/call"`,
		`[{"jsonrpc":"2.0","id":91,"method":"ping"}]`,
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"1.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":null}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"system1_decide","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"system1_decide","arguments":{"item":"intake.intent"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"system1_decide","arguments":"oops"}}`,
		`{"jsonrpc":"2.0","id":8,"method":"ping"}`,
	)
	if len(replies) != 8 {
		t.Fatalf("replies = %d, want 8: %v", len(replies), replies)
	}
	for i, id := range []float64{1, 2, 3, 4, 5, 6, 7, 8} {
		if replies[i]["id"] != id {
			t.Fatalf("reply %d id = %v, want %v: %v", i, replies[i]["id"], id, replies[i])
		}
		if replies[i]["jsonrpc"] != "2.0" {
			t.Fatalf("reply %d jsonrpc = %v, want 2.0", i, replies[i]["jsonrpc"])
		}
	}
	for _, i := range []int{0, 1, 7} {
		if r, ok := replies[i]["result"].(map[string]any); !ok || r == nil {
			t.Fatalf("ping reply %d = %v, want empty object result", i, replies[i])
		}
		if _, ok := replies[i]["error"]; ok {
			t.Fatalf("ping reply %d carried error: %v", i, replies[i])
		}
	}
	if len(replies[0]["result"].(map[string]any)) != 0 {
		t.Fatalf("ping result = %v, want empty object", replies[0]["result"])
	}
	wantErr := func(idx int, code float64, data string) {
		t.Helper()
		e, ok := replies[idx]["error"].(map[string]any)
		if !ok {
			t.Fatalf("reply %d missing error: %v", idx, replies[idx])
		}
		if e["code"] != code {
			t.Fatalf("reply %d code = %v, want %v: %v", idx, e["code"], code, e)
		}
		d, _ := e["data"].(map[string]any)
		if d["code"] != data {
			t.Fatalf("reply %d data.code = %v, want %q: %v", idx, d["code"], data, e)
		}
	}
	wantErr(2, -32602, "invalid_params")
	wantErr(3, -32602, "unknown_tool")
	wantErr(6, -32602, "invalid_params")
	textOf := func(idx int) string {
		t.Helper()
		res, ok := replies[idx]["result"].(map[string]any)
		if !ok {
			t.Fatalf("reply %d missing result: %v", idx, replies[idx])
		}
		return res["content"].([]any)[0].(map[string]any)["text"].(string)
	}
	for _, idx := range []int{4, 5} {
		var got map[string]string
		if err := json.Unmarshal([]byte(textOf(idx)), &got); err != nil {
			t.Fatalf("reply %d text not JSON: %v", idx, err)
		}
		if got["error"] != "item and state are required" {
			t.Fatalf("reply %d text = %v, want required-field error", idx, got)
		}
	}
}

func TestR1MCPFramesToolsListSchemaShape(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EVREN_API_KEY", "")
	replies := toolsSession(t, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if len(replies) != 1 {
		t.Fatalf("replies = %d, want 1", len(replies))
	}
	tools := replies[0]["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 3 {
		t.Fatalf("tools = %d, want 3", len(tools))
	}
	defs := map[string]map[string]any{}
	for _, raw := range tools {
		def := raw.(map[string]any)
		name, _ := def["name"].(string)
		desc, _ := def["description"].(string)
		if name == "" || desc == "" {
			t.Fatalf("tool definition missing name or description: %v", def)
		}
		schema, ok := def["inputSchema"].(map[string]any)
		if !ok || schema["type"] != "object" {
			t.Fatalf("tool %q inputSchema = %v, want object schema", name, def["inputSchema"])
		}
		if _, ok := schema["properties"].(map[string]any); !ok {
			t.Fatalf("tool %q inputSchema.properties = %v", name, schema["properties"])
		}
		defs[name] = def
	}
	statusProps := defs["system1_status"]["inputSchema"].(map[string]any)["properties"].(map[string]any)
	if len(statusProps) != 0 {
		t.Fatalf("system1_status properties = %v, want none", statusProps)
	}
	auditProps := defs["system1_audit"]["inputSchema"].(map[string]any)["properties"].(map[string]any)
	if len(auditProps) != 2 {
		t.Fatalf("system1_audit properties = %v, want limit and errorsOnly", auditProps)
	}
	limit := auditProps["limit"].(map[string]any)
	if limit["type"] != "integer" || limit["minimum"] != float64(1) || limit["maximum"] != float64(500) {
		t.Fatalf("audit limit schema = %v", limit)
	}
	if auditProps["errorsOnly"].(map[string]any)["type"] != "boolean" {
		t.Fatalf("audit errorsOnly schema = %v", auditProps["errorsOnly"])
	}
	decideSchema := defs["system1_decide"]["inputSchema"].(map[string]any)
	decideProps := decideSchema["properties"].(map[string]any)
	wantTypes := map[string]string{
		"item": "string", "state": "string", "phase": "string", "strict": "boolean",
		"untrusted_text": "string", "tool_output": "string",
	}
	if len(decideProps) != len(wantTypes) {
		t.Fatalf("system1_decide properties = %v, want keys %v", decideProps, wantTypes)
	}
	for k, typ := range wantTypes {
		p, ok := decideProps[k].(map[string]any)
		if !ok || p["type"] != typ {
			t.Fatalf("system1_decide %s schema = %v, want type %s", k, decideProps[k], typ)
		}
	}
	for _, k := range []string{"item", "state"} {
		if desc, _ := decideProps[k].(map[string]any)["description"].(string); desc == "" {
			t.Fatalf("system1_decide %s schema missing description", k)
		}
	}
	required := decideSchema["required"].([]any)
	if len(required) != 2 || required[0] != "item" || required[1] != "state" {
		t.Fatalf("system1_decide required = %v, want [item state]", required)
	}
}

func TestR1MCPFramesReplayCacheBypassOnDifferentParams(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EVREN_API_KEY", "test-key")
	t.Setenv("WALSY_SO_MODE", "advisory")
	routerReset()
	t.Cleanup(routerReset)

	var posts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&posts, 1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"chat","confidence":0.95}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"build","confidence":0.9}}}`))
	}))
	defer srv.Close()
	origEndpoint, origClient := soEndpoint, soClient
	soEndpoint, soClient = srv.URL, srv.Client()
	defer func() {
		soEndpoint, soClient = origEndpoint, origClient
	}()

	first := `{"jsonrpc":"2.0","id":77,"method":"tools/call","params":{"name":"system1_decide","arguments":{"item":"intake.intent","state":"classify retry cache"}}}`
	changed := `{"jsonrpc":"2.0","id":77,"method":"tools/call","params":{"name":"system1_decide","arguments":{"item":"intake.intent","state":"classify changed params"}}}`
	replies := toolsSession(t, first, first, changed)
	if len(replies) != 3 {
		t.Fatalf("replies = %d, want 3", len(replies))
	}
	text := func(r map[string]any) string {
		res, ok := r["result"].(map[string]any)
		if !ok {
			t.Fatalf("missing result: %v", r)
		}
		return res["content"].([]any)[0].(map[string]any)["text"].(string)
	}
	firstText := text(replies[0])
	if firstText != text(replies[1]) {
		t.Fatalf("identical replay reply differs: %q / %q", firstText, text(replies[1]))
	}
	changedText := text(replies[2])
	if changedText == firstText {
		t.Fatalf("changed params reused cached reply: %q", changedText)
	}
	if got := atomic.LoadInt32(&posts); got != 2 {
		t.Fatalf("SO POSTs for replay plus changed params = %d, want 2 (one cached, one fresh)", got)
	}
	var a, b map[string]any
	if err := json.Unmarshal([]byte(firstText), &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(changedText), &b); err != nil {
		t.Fatal(err)
	}
	if a["label"] != "chat" || a["admitted"] != false {
		t.Fatalf("first reply = %v, want chat not admitted", a)
	}
	if b["label"] != "build" || b["admitted"] != true {
		t.Fatalf("changed reply = %v, want build admitted", b)
	}
}
