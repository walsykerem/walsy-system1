package app

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestR3ToolsGateFrameReturnsWholeFrameOnInvalidArgs(t *testing.T) {
	raw := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"system1_decide","arguments":{"item":{"x":1},"state":"s"}}}`)
	req := struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}{ID: json.RawMessage("1"), Method: "tools/call", Params: json.RawMessage(`{"name":"system1_decide","arguments":{"item":{"x":1},"state":"s"}}`)}
	if got := toolsGateFrame(raw, req); !bytes.Equal(got, raw) {
		t.Fatalf("toolsGateFrame returned fragment %q, want whole frame", got)
	}
}

func TestR3ToolsServerRejectsInvalidUTF8AndCaseDuplicateKeys(t *testing.T) {
	for _, line := range []string{
		"{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\",\"x\":\"\xff\"}\n",
		"{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"system1_decide\",\"arguments\":{\"item\":\"a\",\"Item\":\"b\",\"state\":\"s\"}}}\n",
	} {
		var out bytes.Buffer
		runToolsServer(strings.NewReader(line), &out)
		if out.Len() != 0 {
			t.Fatalf("malformed frame %q produced reply %q", line, out.String())
		}
	}
}

func TestR3SavePromptsDoesNotClobberUnreadableState(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	path, err := promptsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`[{"name":"keep","text":"do not lose"}]`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := savePrompts([]Prompt{{Name: "new", Text: "replacement"}}); err == nil {
		t.Fatal("savePrompts overwrote a state file with rejected permissions")
	}
	if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), "do not lose") {
		t.Fatalf("prompts content changed after rejected save: %q, %v", string(b), err)
	}
}

func TestR3UnquotedBraceExpansionFailsClosed(t *testing.T) {
	for _, body := range []string{`tee /tmp/{a,b}`, `rm /tmp/x{1..3}`, `cp {a,b} /tmp/`} {
		if !shellExpansion(body) {
			t.Errorf("shellExpansion(%q) = false, want true", body)
		}
	}
	for _, body := range []string{`{ tee /tmp/x; }`, `echo 'x{1,2}'`, `echo "ok"`} {
		if shellExpansion(body) {
			t.Errorf("shellExpansion(%q) = true, want false", body)
		}
	}
}

func TestR3DashboardRequestRejectsCaseDuplicateKeys(t *testing.T) {
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"a","Name":"b","text":"x"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	var v struct {
		Name string `json:"name"`
		Text string `json:"text"`
	}
	if decodeRequest(w, r, &v) {
		t.Fatal("case-variant duplicate JSON keys were accepted")
	}
}

func TestR3ClaimReleaseKeepsForeignClaim(t *testing.T) {
	path := filepath.Join(t.TempDir(), "claim.json")
	claim := dashboardClaim{PID: 123, Addr: "127.0.0.1:9999", ClaimedAt: 1}
	b, _ := json.Marshal(claim)
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	releaseMCPInstance(path, dashboardClaim{PID: 456})
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("foreign claim was removed: %v", err)
	}
	releaseMCPInstance(path, claim)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("own claim was not removed: %v", err)
	}
}
