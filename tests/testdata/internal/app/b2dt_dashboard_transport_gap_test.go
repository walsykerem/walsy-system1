package app

// Gap tests for the dashboard server entry points, the unix transport entry,
// and the shared redirect guard. Each drives a real loopback listener and a
// real HTTP/unix client, so a regression in RunDashboard, serveDashboard,
// runUnix or transportRefuseRedirect fails here instead of only in theory.

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// b2dtHome isolates dashboard state to a temp HOME and resets the router.
func b2dtHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "")
	routerReset()
	t.Cleanup(routerReset)
}

// b2dtFreeAddr reserves an OS-chosen loopback port, then releases it for the
// server under test to bind. RunDashboard takes the ":port" form main passes.
func b2dtFreeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

// b2dtWaitUp polls GET /api/health until the server answers.
func b2dtWaitUp(t *testing.T, c *http.Client, base string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last error
	for time.Now().Before(deadline) {
		resp, err := c.Get(base + "/api/health")
		if err == nil {
			_ = resp.Body.Close()
			return
		}
		last = err
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("server never came up at %s: %v", base, last)
}

func b2dtGet(t *testing.T, c *http.Client, url string) *http.Response {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	return resp
}

func b2dtPostJSON(t *testing.T, c *http.Client, url, payload string) *http.Response {
	t.Helper()
	resp, err := c.Post(url, "application/json", strings.NewReader(payload))
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	return resp
}

func b2dtRead(t *testing.T, resp *http.Response) (int, string, http.Header) {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, string(b), resp.Header
}

func b2dtDialUnix(t *testing.T, path string) net.Conn {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var last error
	for time.Now().Before(deadline) {
		c, err := net.Dial("unix", path)
		if err == nil {
			return c
		}
		last = err
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("unix socket %s never accepted: %v", path, last)
	return nil
}

// RunDashboard must bind the loopback port and serve real GET and POST routes.
func TestB2DTRunDashboardEphemeralServesRoutes(t *testing.T) {
	b2dtHome(t)
	base := b2dtFreeAddr(t)
	port := base[strings.LastIndex(base, ":")+1:]

	early := make(chan error, 1)
	go func() { early <- RunDashboard(":" + port) }()

	client := &http.Client{Timeout: 2 * time.Second}
	b2dtWaitUp(t, client, "http://"+base)

	code, body, _ := b2dtRead(t, b2dtGet(t, client, "http://"+base+"/api/providers"))
	if code != http.StatusOK {
		t.Fatalf("GET /api/providers = %d, want 200", code)
	}
	if !strings.Contains(body, `"providers"`) {
		t.Fatalf("GET /api/providers body = %q, want a providers key", body)
	}

	code, body, _ = b2dtRead(t, b2dtPostJSON(t, client, "http://"+base+"/api/logs/clear", "{}"))
	if code != http.StatusOK {
		t.Fatalf("POST /api/logs/clear = %d, want 200", code)
	}
	if !strings.Contains(body, `"ok":true`) {
		t.Fatalf("POST /api/logs/clear body = %q, want ok:true", body)
	}

	select {
	case err := <-early:
		t.Fatalf("RunDashboard returned while serving: %v", err)
	default:
	}
}

// A busy port must surface a bind error instead of serving on the wrong one.
func TestB2DTRunDashboardListenError(t *testing.T) {
	b2dtHome(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if err := RunDashboard(":" + port); err == nil {
		t.Fatal("RunDashboard on an occupied port returned nil, want a listen error")
	}
}

// serveDashboard serves the full route matrix on an owned listener and returns
// once that listener closes.
func TestB2DTServeDashboardRoutesAndStops(t *testing.T) {
	b2dtHome(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + ln.Addr().String()

	done := make(chan error, 1)
	go func() { done <- serveDashboard(ln) }()

	client := &http.Client{Timeout: 2 * time.Second}
	b2dtWaitUp(t, client, base)

	code, body, hdr := b2dtRead(t, b2dtGet(t, client, base+"/"))
	if code != http.StatusOK || !strings.HasPrefix(strings.ToLower(hdr.Get("Content-Type")), "text/html") {
		t.Fatalf("GET / = %d %q, want 200 text/html", code, hdr.Get("Content-Type"))
	}
	if !strings.Contains(body, "topbar") {
		t.Fatalf("GET / body missing the topbar, got %q", body)
	}

	code, body, _ = b2dtRead(t, b2dtGet(t, client, base+"/no-such-route"))
	if code != http.StatusNotFound {
		t.Fatalf("GET /no-such-route = %d, want 404", code)
	}
	if !strings.Contains(body, "not found") {
		t.Fatalf("404 body = %q, want the not-found error", body)
	}

	code, body, _ = b2dtRead(t, b2dtPostJSON(t, client, base+"/api/release", `{"criteria":{}}`))
	if code != http.StatusOK || !strings.Contains(body, `"stable_release":false`) {
		t.Fatalf("POST /api/release = %d %q, want 200 stable_release:false", code, body)
	}

	req, err := http.NewRequest(http.MethodPost, base+"/api/logs/clear", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://evil.example")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("cross-origin POST: %v", err)
	}
	code, body, _ = b2dtRead(t, resp)
	if code != http.StatusBadRequest || !strings.Contains(body, "method or origin not allowed") {
		t.Fatalf("cross-origin POST = %d %q, want 400 method-or-origin refusal", code, body)
	}

	if err := ln.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("serveDashboard did not return after the listener closed")
	}
}

// transportRefuseRedirect returns the literal guard error and, wired as an
// http.Client CheckRedirect, refuses a 30x while permitting a plain response.
func TestB2DTTransportRefuseRedirect(t *testing.T) {
	if err := transportRefuseRedirect(nil, nil); err != http.ErrUseLastResponse {
		t.Fatalf("transportRefuseRedirect() = %v, want %v", err, http.ErrUseLastResponse)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hop" {
			http.Redirect(w, r, "/landing", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, "landing")
	}))
	defer srv.Close()

	c := &http.Client{CheckRedirect: transportRefuseRedirect}
	resp, err := c.Get(srv.URL + "/hop")
	if err != nil {
		t.Fatalf("GET /hop: %v", err)
	}
	code, _, hdr := b2dtRead(t, resp)
	if code != http.StatusFound {
		t.Fatalf("redirect status = %d, want 302 (the guard must not follow)", code)
	}
	if loc := hdr.Get("Location"); loc != "/landing" {
		t.Fatalf("redirect Location = %q, want /landing", loc)
	}

	resp, err = c.Get(srv.URL + "/landing")
	if err != nil {
		t.Fatalf("GET /landing: %v", err)
	}
	code, body, _ := b2dtRead(t, resp)
	if code != http.StatusOK || body != "landing" {
		t.Fatalf("non-redirect = %d %q, want 200 %q", code, body, "landing")
	}
}

// runUnix with no upstream is the legacy transparent no-op: frames are drained
// and the connection ends with EOF, never a synthetic error frame.
func TestB2DTRunUnixTransparentNoOp(t *testing.T) {
	b2dtHome(t)
	path := gapMainSocketPath(t, "b2dt-run.sock")

	go runUnix(path, "")

	c := b2dtDialUnix(t, path)
	frame := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n"
	if _, err := c.Write([]byte(frame)); err != nil {
		t.Fatalf("write frame: %v", err)
	}
	if uc, ok := c.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 64)
	n, err := c.Read(buf)
	if err != io.EOF {
		t.Fatalf("no-upstream socket = n=%d err=%v body=%q, want io.EOF", n, err, buf[:n])
	}
	_ = c.Close()

	c2 := b2dtDialUnix(t, path)
	if err := c2.Close(); err != nil {
		t.Fatalf("close second client: %v", err)
	}
}

// runUnix with an upstream dials one unix connection per client and relays the
// frame verbatim through it.
func TestB2DTRunUnixDialsUpstream(t *testing.T) {
	b2dtHome(t)
	upPath := gapMainSocketPath(t, "b2dt-up.sock")
	upLn, err := net.Listen("unix", upPath)
	if err != nil {
		t.Fatalf("listen upstream: %v", err)
	}
	upDone := make(chan struct{})
	go func() {
		defer close(upDone)
		for {
			uc, err := upLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(uc)
		}
	}()
	t.Cleanup(func() {
		_ = upLn.Close()
		<-upDone
	})

	downPath := gapMainSocketPath(t, "b2dt-down.sock")
	go runUnix(downPath, upPath)

	c := b2dtDialUnix(t, downPath)
	defer c.Close()
	frame := `{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n"
	if _, err := c.Write([]byte(frame)); err != nil {
		t.Fatalf("write frame: %v", err)
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	got := make([]byte, 0, len(frame))
	tmp := make([]byte, 256)
	for !strings.Contains(string(got), "\n") {
		n, err := c.Read(tmp)
		got = append(got, tmp[:n]...)
		if err != nil {
			t.Fatalf("read relayed frame: %v (got %q)", err, got)
		}
	}
	if string(got) != frame {
		t.Fatalf("relayed frame = %q, want %q", got, frame)
	}
}
