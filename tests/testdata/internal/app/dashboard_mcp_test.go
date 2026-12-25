package app

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The dashboard must come up with the MCP server and go down with it, and a
// port that is already served must not take the MCP server down with it.
func TestMCPDashboardComesUpWithTheTransport(t *testing.T) {
	port := freeLoopbackPort(t)
	firstCtx, stopFirst := context.WithCancel(context.Background())
	defer stopFirst()
	startDashboardWithMCP(firstCtx, port)
	waitForDashboard(t, port)

	// A second start waits while the first keeps serving.
	secondCtx, stopSecond := context.WithCancel(context.Background())
	defer stopSecond()
	startDashboardWithMCP(secondCtx, port)
	waitForDashboard(t, port)
}

// A second live MCP instance takes over once the busy port is released.
func TestMCPDashboardTakesOverBusyPort(t *testing.T) {
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	_, port, err := net.SplitHostPort(held.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	startDashboardWithMCP(ctx, port)
	client := http.Client{Timeout: 100 * time.Millisecond}
	if resp, err := client.Get("http://127.0.0.1:" + port + "/"); err == nil {
		resp.Body.Close()
		t.Fatal("dashboard answered while another process still held the port")
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	waitForDashboard(t, port)
}

// Port 0 lets the OS pick a free loopback port; system1_status reports it so
// the client can find the dashboard even with no fixed port.
func TestMCPDashboardReportsChosenFreePort(t *testing.T) {
	startDashboardWithMCP(context.Background(), "0")
	addr, ok := mcpDashboardAddr.Load().(string)
	if !ok || addr == "" || strings.HasSuffix(addr, ":0") {
		t.Fatalf("chosen dashboard addr = %q", addr)
	}
	resp, err := authHTTPGet("http://" + addr + "/")
	if err != nil {
		t.Fatalf("GET chosen addr %q: %v", addr, err)
	}
	resp.Body.Close()

	raw, err := toolsStatus()
	if err != nil {
		t.Fatalf("toolsStatus: %v", err)
	}
	var status map[string]any
	if err := json.Unmarshal([]byte(raw), &status); err != nil {
		t.Fatalf("status JSON: %v", err)
	}
	if got := status["dashboardAddr"]; got != addr {
		t.Fatalf("dashboardAddr = %v, want %q", got, addr)
	}
}

// freeLoopbackPort returns a loopback port that is free right now.
func freeLoopbackPort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("split host port: %v", err)
	}
	return port
}

// waitForDashboard waits until the dashboard answers on the port.
func waitForDashboard(t *testing.T, port string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := authHTTPGet("http://127.0.0.1:" + port + "/")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("dashboard did not answer on 127.0.0.1:%s", port)
}

// A dashboard alongside a non-stdio transport must not own the process signal
// handlers: SIGTERM has to kill the whole process, not only the dashboard.
func TestDashboardDoesNotSwallowSignalForOtherTransports(t *testing.T) {
	if os.Getenv("WALSY_DASH_SIGNAL_CHILD") == "1" {
		ln, err := net.Listen("tcp", "127.0.0.1:"+os.Getenv("WALSY_DASH_SIGNAL_MCP_PORT"))
		if err != nil {
			os.Exit(2)
		}
		defer ln.Close()
		startDashboardWithMCP(context.Background(), os.Getenv("WALSY_DASH_SIGNAL_DASH_PORT"))
		waitForDashboard(t, os.Getenv("WALSY_DASH_SIGNAL_DASH_PORT"))
		if err := os.WriteFile(os.Getenv("WALSY_DASH_SIGNAL_READY"), []byte("ready"), 0600); err != nil {
			os.Exit(3)
		}
		select {}
	}

	for attempt := 1; attempt <= 5; attempt++ {
		if signalProbeAttempt(t, attempt) {
			return
		}
	}
	t.Fatal("signal child never bound a free loopback port in 5 attempts")
}

// signalProbeAttempt returns false only when the child lost a probe port before
// binding it; another process can take a port between the probe and the bind.
func signalProbeAttempt(t *testing.T, attempt int) bool {
	t.Helper()
	dashPort := freeLoopbackPort(t)
	mcpPort := freeLoopbackPort(t)
	ready := filepath.Join(t.TempDir(), "ready")
	cmd := exec.Command(os.Args[0], "-test.run=^TestDashboardDoesNotSwallowSignalForOtherTransports$")
	cmd.Env = append(os.Environ(),
		"WALSY_DASH_SIGNAL_CHILD=1",
		"WALSY_DASH_SIGNAL_DASH_PORT="+dashPort,
		"WALSY_DASH_SIGNAL_MCP_PORT="+mcpPort,
		"WALSY_DASH_SIGNAL_READY="+ready,
	)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	waited := false
	defer func() {
		if !waited {
			_ = cmd.Process.Kill()
			<-done
		}
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case err := <-done:
			waited = true
			if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 2 {
				t.Logf("attempt %d: child lost mcp port %s, retrying", attempt, mcpPort)
				return false
			}
			t.Fatalf("signal child exited before ready: %v", err)
		default:
		}
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("signal child did not become ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		waited = true
	case <-time.After(5 * time.Second):
		t.Fatal("SIGTERM left the transport listener alive")
	}
	conn, err := net.DialTimeout("tcp", "127.0.0.1:"+mcpPort, 200*time.Millisecond)
	if err == nil {
		conn.Close()
		t.Logf("attempt %d: probe port %s was reused after child exit, retrying", attempt, mcpPort)
		return false
	}
	return true
}
