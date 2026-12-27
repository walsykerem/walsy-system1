package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestDashboardAutoOpenE2E(t *testing.T) {
	logPath := fakeDashboardOpener(t)
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
			break
		}
		parent := filepath.Dir(root)
		if parent == root {
			t.Fatal("go.mod not found from test working directory")
		}
		root = parent
	}
	bin := filepath.Join(t.TempDir(), "walsy-system1")
	build := exec.Command("go", "build", "-trimpath", "-o", bin, "./cmd/walsy-system1")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build dir %q: %v\n%s", build.Dir, err, out)
	}
	tiSharedBin = bin
	t.Cleanup(func() { tiSharedBin = "" })

	cmd := exec.Command(bin, "-transport", "tools", "-dashboard-listen", "0")
	cmd.Env = append(os.Environ(), "WALSY_SO_MODE=advisory")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	})

	frame := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"system1_status","arguments":{}}}` + "\n"
	if _, err := stdin.Write([]byte(frame)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(stdout)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read MCP reply: %v; stderr=%s", err, stderr.String())
	}
	var reply map[string]any
	if err := json.Unmarshal([]byte(line), &reply); err != nil {
		t.Fatalf("stdout polluted, first line = %q: %v", line, err)
	}
	if reply["id"] != float64(1) {
		t.Fatalf("MCP reply id = %v, want 1", reply["id"])
	}
	text := reply["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	var status map[string]any
	if err := json.Unmarshal([]byte(text), &status); err != nil {
		t.Fatalf("status text not JSON: %v", err)
	}
	addr, ok := status["dashboardAddr"].(string)
	if !ok || addr == "" {
		t.Fatalf("dashboardAddr missing in %s", text)
	}

	urls := waitForOpenedURLs(t, logPath, 1)
	wantURL, err := dashboardURL(addr)
	if err != nil {
		t.Fatal(err)
	}
	if urls[0] != wantURL {
		t.Fatalf("opened URL = %q, want %q", urls[0], wantURL)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		resp, err := authHTTPGet(wantURL)
		if err == nil {
			code := resp.StatusCode
			resp.Body.Close()
			if code == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("dashboard %q did not answer 200: %v", wantURL, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Run("mcp single instance and log clear", checkMCPInstanceSingleOwnerAndLogClear)
	t.Run("entrypoint config and startup errors", checkTIEntrypoint)
	t.Run("stdio transport passthrough", checkTIStdioTransport)
	t.Run("unix transport passthrough", checkTIUnixTransport)
	t.Run("http transport echo", checkTIHTTPTransport)
	t.Run("dashboard claim one owner", checkTIDashboardClaimSingleOwner)
	t.Run("mcp owner log clear api", checkTIMCPOwnerAndLogClearAPI)
}
