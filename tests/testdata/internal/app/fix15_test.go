package app

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestFix15ToolsServerContinuesAfterOversizedFrame(t *testing.T) {
	audESOEnvOff(t)
	t.Setenv("HOME", t.TempDir())
	in := strings.Repeat("x", maxStdioFrame) + "\n" + pingFrame
	out := &strings.Builder{}
	runToolsServer(strings.NewReader(in), out)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("replies = %d, want ping after oversized frame: %q", len(lines), out.String())
	}
	var reply struct {
		ID     int            `json:"id"`
		Result map[string]any `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &reply); err != nil || reply.ID != 1 || reply.Result == nil {
		t.Fatalf("ping after oversized frame = %s (err %v)", lines[0], err)
	}
}

func TestFix15ToolsFramePanicReturnsRPCError(t *testing.T) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	frame := []byte(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"system1_decide","arguments":{"item":"intake.intent","state":"hello"}}}`)
	serveToolsFrame(nil, newReplayCache(), enc, frame)
	var reply struct {
		ID    int `json:"id"`
		Error struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
		t.Fatalf("panic reply not JSON: %q: %v", out.String(), err)
	}
	if reply.ID != 7 || reply.Error.Code != -32603 {
		t.Fatalf("panic reply = %s, want id 7 internal error", out.String())
	}
}
