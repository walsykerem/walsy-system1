package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type tiBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *tiBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *tiBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

type tiProc struct {
	cmd      *exec.Cmd
	stderr   *tiBuffer
	waitOnce sync.Once
	waitErr  error
}

func (p *tiProc) wait() error {
	p.waitOnce.Do(func() { p.waitErr = p.cmd.Wait() })
	return p.waitErr
}

func (p *tiProc) stop() {
	if p.cmd.ProcessState == nil {
		_ = p.cmd.Process.Kill()
	}
	_ = p.wait()
}

var tiSharedBin string

func tiBinary(t *testing.T) string {
	t.Helper()
	if tiSharedBin != "" {
		return tiSharedBin
	}
	bin := filepath.Join(t.TempDir(), "walsy-system1")
	cmd := exec.Command("go", "build", "-trimpath", "-o", bin, "./cmd/walsy-system1")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

func tiEnv(overrides ...string) []string {
	drop := make(map[string]bool, len(overrides))
	for _, kv := range overrides {
		drop[strings.SplitN(kv, "=", 2)[0]] = true
	}
	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, kv := range os.Environ() {
		if !drop[strings.SplitN(kv, "=", 2)[0]] {
			env = append(env, kv)
		}
	}
	return append(env, overrides...)
}

// tiSetup isolates home, cache and SO mode so no parent-test state leaks into
// the child process. Opt-out is set by callers that want the fake opener.
func tiSetup(t *testing.T, optOut string) (string, []string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("WALSY_SO_MODE", "advisory")
	t.Setenv(dashboardOpenOptOut, optOut)
	env := tiEnv(
		"HOME="+home,
		"XDG_CACHE_HOME="+filepath.Join(home, ".cache"),
		"WALSY_SO_MODE=advisory",
		dashboardOpenOptOut+"="+optOut,
	)
	return tiBinary(t), env, filepath.Join(home, ".walsy-system1", "audit.jsonl")
}

func tiCheck(t *testing.T, cond bool, msg string) {
	t.Helper()
	if !cond {
		t.Fatal(msg)
	}
}

func tiStartCmd(t *testing.T, cmd *exec.Cmd) *tiProc {
	t.Helper()
	p := &tiProc{cmd: cmd, stderr: &tiBuffer{}}
	cmd.Stderr = p.stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %v: %v", cmd.Args, err)
	}
	t.Cleanup(p.stop)
	return p
}

func tiStart(t *testing.T, bin string, env []string, args ...string) *tiProc {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	return tiStartCmd(t, cmd)
}

// tiStartTools holds stdin open: runTools exits on EOF, which would stop the
// dashboard before the test can query it.
func tiStartTools(t *testing.T, bin string, env []string, args ...string) (*tiProc, io.WriteCloser, *bufio.Reader) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	return tiStartCmd(t, cmd), stdin, bufio.NewReader(stdout)
}

func tiToolsPing(t *testing.T, stdin io.WriteCloser, out *bufio.Reader, id int) {
	t.Helper()
	if _, err := fmt.Fprintf(stdin, "{\"jsonrpc\":\"2.0\",\"id\":%d,\"method\":\"ping\"}\n", id); err != nil {
		t.Fatal(err)
	}
	reply := make(chan string, 1)
	go func() {
		line, _ := out.ReadString('\n')
		reply <- line
	}()
	select {
	case line := <-reply:
		tiCheck(t, strings.Contains(line, fmt.Sprintf(`"id":%d`, id)), fmt.Sprintf("ping reply = %q, want id %d", line, id))
	case <-time.After(3 * time.Second):
		t.Fatalf("no ping reply for id %d", id)
	}
}

var tiListenAddrRE = regexp.MustCompile(`"listen_addr":"([^"]+)"`)

func tiListenAddr(t *testing.T, p *tiProc) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if m := tiListenAddrRE.FindStringSubmatch(p.stderr.String()); m != nil {
			return m[1]
		}
		if p.cmd.ProcessState != nil {
			t.Fatalf("process exited before listen: %s", p.stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no listen_addr in stderr: %s", p.stderr.String())
	return ""
}

func tiClaimDir(t *testing.T) string {
	t.Helper()
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(cache, "walsy-system1")
}

func tiReadClaim(t *testing.T, path string) dashboardClaim {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read claim: %v", err)
	}
	var c dashboardClaim
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatalf("decode claim %q: %v", b, err)
	}
	return c
}

func checkTIEntrypoint(t *testing.T) {
	bin, env, _ := tiSetup(t, "1")
	wantConfig := fmt.Sprintf(`{"mcp":{"servers":{"walsy-system1":{"command":["%s","-transport","tools","-dashboard-listen","0"],"type":"local"}}}}`, bin)

	cases := []struct {
		name    string
		args    []string
		env     []string
		stdout  string
		stderr  string
		exitErr bool
	}{
		{"print client config", []string{"-print-client-config"}, env, wantConfig + "\n", "", false},
		{"unknown transport", []string{"-transport", "bogus"}, env, "", "transport must be stdio, unix, http, dashboard or tools\n", true},
		{"missing so mode", []string{"-transport", "tools"}, tiEnv("HOME="+os.Getenv("HOME"), "WALSY_SO_MODE=", dashboardOpenOptOut+"=1"), "", "WALSY_SO_MODE unset or invalid (no so_mode in config.txt): set WALSY_SO_MODE=advisory|enforcing\n", true},
		{"stdio without upstream", []string{"-transport", "stdio"}, env, "", "usage: walsy-system1 [-transport stdio] <upstream MCP command> [args...]\n", true},
		{"unix without listen", []string{"-transport", "unix"}, env, "", "-listen unix socket path required\n", true},
		{"http without loopback upstream", []string{"-transport", "http", "-upstream", "ftp://example.invalid"}, env, "", "-upstream must be an http(s) URL\n", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(bin, tc.args...)
			cmd.Env = tc.env
			out, err := cmd.Output()
			tiCheck(t, string(out) == tc.stdout, fmt.Sprintf("stdout = %q, want %q", out, tc.stdout))
			if !tc.exitErr {
				tiCheck(t, err == nil, fmt.Sprintf("exit error = %v", err))
				return
			}
			var ee *exec.ExitError
			tiCheck(t, errors.As(err, &ee), fmt.Sprintf("exit error = %v, want exit status 2", err))
			tiCheck(t, ee.ExitCode() == 2, fmt.Sprintf("exit code = %d, want 2", ee.ExitCode()))
			tiCheck(t, string(ee.Stderr) == tc.stderr, fmt.Sprintf("stderr = %q, want %q", ee.Stderr, tc.stderr))
		})
	}
}

func checkTIStdioTransport(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stdio probe uses /bin/cat")
	}
	bin, env, _ := tiSetup(t, "1")
	cmd := exec.Command(bin, "-transport", "stdio", "/bin/cat")
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	p := tiStartCmd(t, cmd)
	frame := "{\"jsonrpc\":\"2.0\",\"id\":77,\"method\":\"ping\"}\n"
	if _, err := io.WriteString(stdin, frame); err != nil {
		t.Fatal(err)
	}
	got, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("read reply: %v", err)
	}
	tiCheck(t, got == frame, fmt.Sprintf("reply = %q, want %q", got, frame))
	_ = stdin.Close()
	tiCheck(t, p.wait() == nil, fmt.Sprintf("exit = %v", p.waitErr))
	tiCheck(t, strings.Contains(p.stderr.String(), `"decision":"passthrough"`), "advisory decision missing from stderr")
}

func checkTIUnixTransport(t *testing.T) {
	bin, env, _ := tiSetup(t, "1")
	dir, err := os.MkdirTemp("", "ti-unix")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	upPath := filepath.Join(dir, "u.sock")
	ln, err := net.Listen("unix", upPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	sock := filepath.Join(dir, "m.sock")
	p := tiStart(t, bin, env, "-transport", "unix", "-listen", sock, "-upstream", upPath)
	tiCheck(t, tiListenAddr(t, p) == sock, "unix listen_addr must be the requested socket path")
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	frame := "{\"jsonrpc\":\"2.0\",\"id\":78,\"method\":\"ping\"}\n"
	if _, err := io.WriteString(c, frame); err != nil {
		t.Fatal(err)
	}
	got, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		t.Fatalf("read reply: %v", err)
	}
	tiCheck(t, got == frame, fmt.Sprintf("reply = %q, want %q", got, frame))
}

func checkTIHTTPTransport(t *testing.T) {
	bin, env, _ := tiSetup(t, "1")
	p := tiStart(t, bin, env, "-transport", "http", "-listen", "127.0.0.1:0")
	addr := tiListenAddr(t, p)
	frame := "{\"jsonrpc\":\"2.0\",\"id\":88,\"method\":\"ping\"}"
	req, err := authHTTPNewRequest(http.MethodPost, "http://"+addr+"/", strings.NewReader(frame))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+os.Getenv("MCP_PROXY_HTTP_TOKEN"))
	req.Header.Set("MCP-Protocol-Version", "2025-06-18")
	req.Header.Set("Mcp-Method", "ping")
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	tiCheck(t, resp.StatusCode == http.StatusOK, fmt.Sprintf("status = %d, want 200", resp.StatusCode))
	tiCheck(t, string(body) == frame, fmt.Sprintf("body = %q, want %q", body, frame))
	tiCheck(t, resp.Header.Get("MCP-Protocol-Version") == "2025-06-18", "protocol version not mirrored")
	tiCheck(t, resp.Header.Get("Mcp-Method") == "ping", "method header not mirrored")
	tiCheck(t, resp.Header.Get("X-Decision-Backend") == "advisory", "decision backend header missing")
}

func checkTIDashboardClaimSingleOwner(t *testing.T) {
	bin, env, _ := tiSetup(t, "")
	logPath := filepath.Join(t.TempDir(), "opened.txt")
	t.Setenv("FAKE_OPENER_LOG", logPath)
	env = tiEnv("FAKE_OPENER_LOG=" + logPath)
	claimPath := filepath.Join(tiClaimDir(t), "dashboard-open.json")

	first := tiStart(t, bin, env, "-transport", "http", "-listen", "127.0.0.1:0", "-dashboard-listen", "0")
	urls := waitForOpenedURLs(t, logPath, 1)
	tiCheck(t, len(urls) == 1, fmt.Sprintf("first opener log = %q", urls))
	tiCheck(t, strings.HasSuffix(urls[0], "/"), fmt.Sprintf("opened URL = %q, want trailing slash", urls[0]))
	second := tiStart(t, bin, env, "-transport", "http", "-listen", "127.0.0.1:0", "-dashboard-listen", "0")
	_ = tiListenAddr(t, second)
	time.Sleep(300 * time.Millisecond)
	tiCheck(t, len(openedURLs(logPath)) == 1, fmt.Sprintf("second owner opened another tab: %q", openedURLs(logPath)))

	claim := tiReadClaim(t, claimPath)
	tiCheck(t, claim.PID == first.cmd.Process.Pid, fmt.Sprintf("claim pid = %d, want %d", claim.PID, first.cmd.Process.Pid))
	tiCheck(t, urls[0] == "http://"+claim.Addr+"/", fmt.Sprintf("opened URL = %q, claim addr = %q", urls[0], claim.Addr))
	resp, err := authHTTPGet(urls[0])
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	tiCheck(t, resp.StatusCode == http.StatusOK, fmt.Sprintf("dashboard status = %d, want 200", resp.StatusCode))

	first.stop()
	probe := &http.Client{Timeout: 100 * time.Millisecond}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if resp, err := probe.Get(urls[0]); err != nil {
			break
		} else {
			_ = resp.Body.Close()
		}
		time.Sleep(20 * time.Millisecond)
	}
	tiCheck(t, time.Now().Before(deadline), "first dashboard still reachable after exit")
	third := tiStart(t, bin, env, "-transport", "http", "-listen", "127.0.0.1:0", "-dashboard-listen", "0")
	_ = tiListenAddr(t, third)
	urls = waitForOpenedURLs(t, logPath, 2)
	tiCheck(t, len(urls) == 2, fmt.Sprintf("stale claim blocked reopen: %q", urls))
	claim = tiReadClaim(t, claimPath)
	tiCheck(t, claim.PID == third.cmd.Process.Pid, fmt.Sprintf("claim pid = %d, want %d", claim.PID, third.cmd.Process.Pid))
}

func checkTIMCPOwnerAndLogClearAPI(t *testing.T) {
	bin, env, auditPath := tiSetup(t, "1")
	claimPath := filepath.Join(tiClaimDir(t), "instance.json")
	if err := os.MkdirAll(filepath.Dir(claimPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(auditPath), 0700); err != nil {
		t.Fatal(err)
	}
	seedAuditRow := "{\"ts\":\"1\",\"event\":\"decision\",\"method\":\"seeded-marker\",\"status\":\"ok\"}\n"
	seedAudit := func() {
		t.Helper()
		if err := os.WriteFile(auditPath, []byte(seedAuditRow), 0600); err != nil {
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
	seedLogs := func(p *tiProc) string {
		t.Helper()
		addr := tiListenAddr(t, p)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			resp, err := authHTTPGet("http://" + addr + "/api/logs")
			if err == nil {
				body, readErr := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if readErr != nil {
					t.Fatal(readErr)
				}
				tiCheck(t, resp.StatusCode == http.StatusOK, fmt.Sprintf("logs status = %d, want 200", resp.StatusCode))
				return string(body)
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("dashboard never served /api/logs: %s", p.stderr.String())
		return ""
	}
	marker := "seeded-marker"

	if err := os.WriteFile(claimPath, []byte(`{"pid":999999,"claimedAt":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	seedAudit()
	first, firstStdin, firstOut := tiStartTools(t, bin, env, "-transport", "tools", "-dashboard-listen", "0")
	logs := seedLogs(first)
	tiCheck(t, !strings.Contains(logs, marker), fmt.Sprintf("stale owner kept old logs: %s", logs))
	tiCheck(t, logs == "[]\n", fmt.Sprintf("api logs = %q, want empty array", logs))
	claim := tiReadClaim(t, claimPath)
	tiCheck(t, claim.PID == first.cmd.Process.Pid, fmt.Sprintf("claim pid = %d, want %d", claim.PID, first.cmd.Process.Pid))
	tiToolsPing(t, firstStdin, firstOut, 10)

	seedAudit()
	follower, followerStdin, followerOut := tiStartTools(t, bin, env, "-transport", "tools", "-dashboard-listen", "0")
	tiToolsPing(t, followerStdin, followerOut, 11)
	if got := readAudit(); !strings.Contains(got, marker) {
		t.Fatalf("follower cleared owner audit: got %q, claim pid %d", got, tiReadClaim(t, claimPath).PID)
	}
	claim = tiReadClaim(t, claimPath)
	tiCheck(t, claim.PID == first.cmd.Process.Pid, fmt.Sprintf("follower replaced owner claim: pid %d, want %d", claim.PID, first.cmd.Process.Pid))
	_ = firstStdin.Close()
	first.stop()
	tiToolsPing(t, followerStdin, followerOut, 12)
	if got := readAudit(); !strings.Contains(got, marker) {
		t.Fatalf("follower lost owner audit marker: got %q", got)
	}
	_ = followerStdin.Close()
	follower.stop()
	tiCheck(t, !strings.Contains(follower.stderr.String(), "listen_addr"), fmt.Sprintf("follower started dashboard: %s", follower.stderr.String()))

	seedAudit()
	second, secondStdin, _ := tiStartTools(t, bin, env, "-transport", "tools", "-dashboard-listen", "0")
	defer secondStdin.Close()
	logs = seedLogs(second)
	tiCheck(t, !strings.Contains(logs, marker), fmt.Sprintf("restart kept old logs: %s", logs))
	tiCheck(t, logs == "[]\n", fmt.Sprintf("api logs = %q, want empty array", logs))
	claim = tiReadClaim(t, claimPath)
	tiCheck(t, claim.PID == second.cmd.Process.Pid, fmt.Sprintf("claim pid = %d, want %d", claim.PID, second.cmd.Process.Pid))
}
