package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func checkMCPInstanceSingleOwnerAndLogClear(t *testing.T) {
	home := t.TempDir()
	cache := filepath.Join(home, ".cache")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("WALSY_SO_MODE", "advisory")
	t.Setenv(dashboardOpenOptOut, "1")

	stateDir := filepath.Join(home, ".walsy-system1")
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		t.Fatal(err)
	}
	auditPath := filepath.Join(stateDir, "audit.jsonl")
	seedAudit := func(s string) {
		t.Helper()
		if err := os.WriteFile(auditPath, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	readAudit := func() string {
		t.Helper()
		b, err := os.ReadFile(auditPath)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	claimDir, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	claimPath := filepath.Join(claimDir, "walsy-system1", "instance.json")
	readClaim := func() dashboardClaim {
		t.Helper()
		b, err := os.ReadFile(claimPath)
		if err != nil {
			t.Fatal(err)
		}
		var c dashboardClaim
		if err := json.Unmarshal(b, &c); err != nil {
			t.Fatal(err)
		}
		return c
	}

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

	env := append(os.Environ(),
		"HOME="+home,
		"XDG_CACHE_HOME="+cache,
		"WALSY_SO_MODE=advisory",
		dashboardOpenOptOut+"=1",
	)

	type owner struct {
		cmd    *exec.Cmd
		stdin  io.WriteCloser
		reader *bufio.Reader
		stderr *bytes.Buffer
	}
	startOwner := func() *owner {
		t.Helper()
		cmd := exec.Command(bin, "-transport", "tools", "-dashboard-listen", "0")
		cmd.Env = env
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		o := &owner{cmd: cmd, stdin: stdin, reader: bufio.NewReader(stdout), stderr: &bytes.Buffer{}}
		cmd.Stderr = o.stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_, _ = cmd.Process.Wait()
			}
		})
		return o
	}
	waitReply := func(o *owner) {
		t.Helper()
		frame := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"system1_status","arguments":{}}}` + "\n"
		if _, err := o.stdin.Write([]byte(frame)); err != nil {
			t.Fatal(err)
		}
		line, err := o.reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read MCP reply: %v; stderr=%s", err, o.stderr.String())
		}
		var reply map[string]any
		if err := json.Unmarshal([]byte(line), &reply); err != nil {
			t.Fatalf("stdout polluted, first line = %q: %v", line, err)
		}
		if reply["id"] != float64(1) {
			t.Fatalf("MCP reply id = %v, want 1; stderr=%s", reply["id"], o.stderr.String())
		}
	}
	waitExit := func(cmd *exec.Cmd, wantClean bool) error {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if wantClean && err != nil {
				t.Fatalf("clean shutdown exit: %v", err)
			}
			return err
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-done
			t.Fatal("process did not exit within 3s")
			return nil
		}
	}

	seedAudit("old-first\n")
	first := startOwner()
	waitReply(first)
	if got := readAudit(); got != "" {
		t.Fatalf("audit after first start = %q, want empty", got)
	}

	seedAudit("old-second\n")
	second := startOwner()
	waitReply(second)
	if got := readAudit(); got != "old-second\n" {
		t.Fatalf("audit after second start = %q, want untouched", got)
	}
	claim := readClaim()
	if claim.PID != first.cmd.Process.Pid {
		t.Fatalf("claim pid after second start = %d, want first %d", claim.PID, first.cmd.Process.Pid)
	}
	if err := second.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := waitExit(second.cmd, true); err != nil {
		t.Fatalf("second process exit: %v; stderr=%s", err, second.stderr.String())
	}
	if strings.Contains(second.stderr.String(), "listen_addr") {
		t.Fatalf("second process started another dashboard: %s", second.stderr.String())
	}
	if got := readAudit(); got != "old-second\n" {
		t.Fatalf("audit after second exit = %q, want untouched", got)
	}

	if err := first.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := waitExit(first.cmd, true); err != nil {
		t.Fatalf("first process exit: %v; stderr=%s", err, first.stderr.String())
	}
	if _, err := os.Stat(claimPath); !os.IsNotExist(err) {
		t.Fatalf("instance claim after shutdown = %v, want removed", err)
	}

	seedAudit("old-third\n")
	third := startOwner()
	waitReply(third)
	if got := readAudit(); got != "" {
		t.Fatalf("audit after restart = %q, want empty", got)
	}
}
