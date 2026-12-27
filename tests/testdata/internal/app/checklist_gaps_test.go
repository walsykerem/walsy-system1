package app

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestChecklistVersionFlagMatchesReleaseTag(t *testing.T) {
	dir, _ := os.Getwd()
	var want string
	for i := 0; i < 4 && want == ""; i++ {
		want = releaseVersion(dir)
		dir = filepath.Dir(dir)
	}
	if want == "" {
		t.Fatal("release.tag missing or empty")
	}
	bin := tiBinary(t)
	cmd := exec.Command(bin, "-version")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("-version: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != want {
		t.Fatalf("-version output = %q, want %q", got, want)
	}

	srvOut := &strings.Builder{}
	runToolsServer(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`+"\n"), srvOut)
	var reply struct {
		Result struct {
			ServerInfo struct {
				Version string `json:"version"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(srvOut.String())), &reply); err != nil {
		t.Fatalf("initialize reply: %v: %s", err, srvOut.String())
	}
	if reply.Result.ServerInfo.Version != want {
		t.Fatalf("MCP serverInfo version = %q, want %q", reply.Result.ServerInfo.Version, want)
	}
}

func TestChecklistRPCMCPErrorsHaveStableCodesAndHidePaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, routerDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	auditPath := filepath.Join(dir, routerAuditName)
	target := filepath.Join(home, "private-audit-target.jsonl")
	if err := os.WriteFile(target, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, auditPath); err != nil {
		t.Fatal(err)
	}

	replies := toolsSession(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"system1_audit","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"nope","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"no/such"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":"bad"}`,
	)
	if len(replies) != 4 {
		t.Fatalf("replies = %d, want 4", len(replies))
	}
	cases := []struct {
		idx  int
		code float64
		data string
	}{
		{0, -32602, "audit_unavailable"},
		{1, -32602, "unknown_tool"},
		{2, -32601, "method_not_found"},
		{3, -32602, "invalid_params"},
	}
	for _, tc := range cases {
		e, ok := replies[tc.idx]["error"].(map[string]any)
		if !ok {
			t.Fatalf("reply %d missing error: %v", tc.idx, replies[tc.idx])
		}
		if e["code"] != tc.code {
			t.Fatalf("reply %d code = %v, want %v", tc.idx, e["code"], tc.code)
		}
		data, _ := e["data"].(map[string]any)
		if data["code"] != tc.data {
			t.Fatalf("reply %d data.code = %v, want %q", tc.idx, data["code"], tc.data)
		}
		msg, _ := e["message"].(string)
		for _, secret := range []string{home, routerDir, routerAuditName, "private-audit-target"} {
			if strings.Contains(msg, secret) {
				t.Fatalf("reply %d error message %q leaks internal path %q", tc.idx, msg, secret)
			}
		}
	}
}

func TestChecklistMCPConfigUsesAbsoluteBinary(t *testing.T) {
	cfg := opencodeMCPSnippet("walsy-system1", "tools", "", "", "0", nil)
	var parsed struct {
		MCP struct {
			Servers map[string]struct {
				Command []string `json:"command"`
			} `json:"servers"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal([]byte(cfg), &parsed); err != nil {
		t.Fatalf("config JSON: %v: %s", err, cfg)
	}
	cmd := parsed.MCP.Servers["walsy-system1"].Command
	if len(cmd) == 0 || !filepath.IsAbs(cmd[0]) {
		t.Fatalf("MCP server command binary = %v, want absolute path", cmd)
	}
}
