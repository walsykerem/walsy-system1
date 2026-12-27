package app

// End-to-end tests for the Streamable HTTP surface: a real net/http server, real
// httptest upstreams, real net/http clients. No outbound network: the advisory
// worker is pinned to an empty System One key, so the pool has no candidate.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// htp_env isolates HOME/config and disables every outbound System One call.
func htp_env(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EVREN_API_KEY", "")
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	routerReset()
	t.Cleanup(routerReset)
	// A reply no longer waits for advisory work, so an in-flight writer can
	// still re-read HOME while this test's TempDir is being removed. Drain it
	// first; cleanup runs LIFO, so this runs before the TempDir cleanup.
	t.Cleanup(advisoryWG.Wait)
}

func htp_client() *http.Client {
	return &http.Client{Timeout: 15 * time.Second}
}

func htp_callFrame(id int) []byte {
	return []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"read_file","arguments":{"path":"/tmp/x"}}}`, id))
}

// htp_padBody builds a valid tools/call frame of exactly size bytes.
func htp_padBody(size int) []byte {
	head := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_file","arguments":{"path":"`
	tail := `"}}}`
	n := size - len(head) - len(tail)
	if n < 1 {
		panic("htp_padBody: size too small")
	}
	return []byte(head + strings.Repeat("a", n) + tail)
}

func htp_do(t *testing.T, client *http.Client, url, method string, body []byte, hdr map[string]string) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := authHTTPNewRequest(method, url, rdr)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	out, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, out
}

func htp_wantJSONError(t *testing.T, resp *http.Response, out []byte, status int, msg string) {
	t.Helper()
	if resp.StatusCode != status {
		t.Fatalf("status = %d, want %d (body %q)", resp.StatusCode, status, out)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("%d Content-Type = %q, want application/json", status, ct)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("%d X-Content-Type-Options = %q", status, got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("%d Cache-Control = %q, want no-store", status, got)
	}
	var e struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(out, &e); err != nil {
		t.Fatalf("%d body is not JSON: %q (%v)", status, out, err)
	}
	if e.Error != msg {
		t.Fatalf("%d error = %q, want %q", status, e.Error, msg)
	}
}

// TestHtpEchoRoundTripHeadersAndFrameID is the happy path over the wire: the
// frame id is echoed verbatim, the reply carries no-store and the SEP-2243 /
// protocol headers, and the server never invents a request-id header.
func TestHtpEchoRoundTripHeadersAndFrameID(t *testing.T) {
	htp_env(t)
	srv := httptest.NewServer(mcpHTTPHandler())
	defer srv.Close()

	body := htp_callFrame(42)
	resp, out := htp_do(t, htp_client(), srv.URL+"/mcp", http.MethodPost, body, map[string]string{
		mcpProtocolVersionHeader: "2025-06-18",
		mcpMethodHeader:          "tools/call",
		mcpNameHeader:            "read_file",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", resp.StatusCode, out)
	}
	if !bytes.Equal(out, body) {
		t.Fatalf("echo mismatch:\n got %q\nwant %q", out, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q", ct)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := resp.Header.Get(mcpProtocolVersionHeader); got != "2025-06-18" {
		t.Fatalf("%s = %q, want the client version", mcpProtocolVersionHeader, got)
	}
	if got := resp.Header.Get(mcpMethodHeader); got != "tools/call" {
		t.Fatalf("%s = %q", mcpMethodHeader, got)
	}
	if got := resp.Header.Get(mcpNameHeader); got != "read_file" {
		t.Fatalf("%s = %q", mcpNameHeader, got)
	}
	if got := resp.Header.Get("X-Decision-Backend"); got != soModeAdvisory {
		t.Fatalf("X-Decision-Backend = %q, want %q", got, soModeAdvisory)
	}
	if ms, err := strconv.Atoi(resp.Header.Get("X-Decision-Elapsed-MS")); err != nil || ms < 0 {
		t.Fatalf("X-Decision-Elapsed-MS = %q", resp.Header.Get("X-Decision-Elapsed-MS"))
	}
	if got := resp.Header.Get("X-Request-Id"); got != "" {
		t.Fatalf("server invented X-Request-Id = %q; the frame id is the only request identity", got)
	}
}

// TestHtpMethodGuard405IsJSON proves every non-POST verb gets a 405 that is a
// JSON error (same shape as every other rejection), not an empty body.
func TestHtpMethodGuard405IsJSON(t *testing.T) {
	htp_env(t)
	srv := httptest.NewServer(mcpHTTPHandler())
	defer srv.Close()

	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete, http.MethodPatch, "OPTIONS"} {
		resp, out := htp_do(t, htp_client(), srv.URL+"/", method, nil, nil)
		htp_wantJSONError(t, resp, out, http.StatusMethodNotAllowed, "method not allowed")
		if allow := resp.Header.Get("Allow"); !strings.Contains(allow, http.MethodPost) {
			t.Fatalf("%s 405 Allow = %q, want POST", method, allow)
		}
	}
}

// TestHtpOriginPolicy checks the DNS-rebinding guard: no Origin (native client)
// passes, a foreign or different-loopback-port origin is refused, and only the
// exact request Host is admitted.
func TestHtpOriginPolicy(t *testing.T) {
	htp_env(t)
	srv := httptest.NewServer(mcpHTTPHandler())
	defer srv.Close()
	body := htp_callFrame(1)

	resp, out := htp_do(t, htp_client(), srv.URL, http.MethodPost, body, map[string]string{"Origin": "http://evil.example"})
	htp_wantJSONError(t, resp, out, http.StatusForbidden, "origin forbidden")
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("unexpected CORS header %q on a refused origin", got)
	}

	resp, out = htp_do(t, htp_client(), srv.URL, http.MethodPost, body, map[string]string{"Origin": "null"})
	htp_wantJSONError(t, resp, out, http.StatusForbidden, "origin forbidden")

	resp, out = htp_do(t, htp_client(), srv.URL, http.MethodPost, body, map[string]string{"Origin": "http://127.0.0.1:5173"})
	htp_wantJSONError(t, resp, out, http.StatusForbidden, "origin forbidden")

	resp, out = htp_do(t, htp_client(), srv.URL, http.MethodPost, body, map[string]string{"Origin": srv.URL})
	if resp.StatusCode != http.StatusOK || !bytes.Equal(out, body) {
		t.Fatalf("exact Host origin: status = %d body = %q", resp.StatusCode, out)
	}
}

func TestHtpMalformedBody400(t *testing.T) {
	htp_env(t)
	srv := httptest.NewServer(mcpHTTPHandler())
	defer srv.Close()

	for _, body := range [][]byte{
		[]byte(`{not json`),
		[]byte(`[]`),
		[]byte(``),
		[]byte(`   `),
		[]byte(`{"jsonrpc":"2.0","id":1,`),
	} {
		resp, out := htp_do(t, htp_client(), srv.URL, http.MethodPost, body, nil)
		htp_wantJSONError(t, resp, out, http.StatusBadRequest, "invalid JSON-RPC")
	}
}

// TestHtpSEP2243Validation: declared Mcp-Method/Mcp-Name must match the frame,
// and a matching request is mirrored back.
func TestHtpSEP2243Validation(t *testing.T) {
	htp_env(t)
	srv := httptest.NewServer(mcpHTTPHandler())
	defer srv.Close()
	body := htp_callFrame(3)

	resp, out := htp_do(t, htp_client(), srv.URL, http.MethodPost, body, map[string]string{mcpMethodHeader: "tools/list"})
	htp_wantJSONError(t, resp, out, http.StatusBadRequest, "invalid MCP headers")

	resp, out = htp_do(t, htp_client(), srv.URL, http.MethodPost, body, map[string]string{mcpNameHeader: "write_file"})
	htp_wantJSONError(t, resp, out, http.StatusBadRequest, "invalid MCP headers")

	resp, out = htp_do(t, htp_client(), srv.URL, http.MethodPost, body, nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(out, body) {
		t.Fatalf("headerless frame: status = %d body = %q", resp.StatusCode, out)
	}
	if got := resp.Header.Get(mcpMethodHeader); got != "" {
		t.Fatalf("headerless request got %s = %q mirrored", mcpMethodHeader, got)
	}
}

// TestHtpProtocolVersionMirroredOnRejections proves the negotiated version is
// echoed on the 405/403/400/413 paths, not only on frames.
func TestHtpProtocolVersionMirroredOnRejections(t *testing.T) {
	htp_env(t)
	srv := httptest.NewServer(mcpHTTPHandler())
	defer srv.Close()
	const version = "2025-06-18"
	proto := map[string]string{mcpProtocolVersionHeader: version}

	cases := []struct {
		name, method, path string
		body               []byte
		hdr                map[string]string
		status             int
	}{
		{"405", http.MethodGet, "/", nil, proto, http.StatusMethodNotAllowed},
		{"403", http.MethodPost, "/", htp_callFrame(1), map[string]string{mcpProtocolVersionHeader: version, "Origin": "http://evil.example"}, http.StatusForbidden},
		{"400", http.MethodPost, "/", []byte(`{nope`), proto, http.StatusBadRequest},
		{"413", http.MethodPost, "/", bytes.Repeat([]byte(" "), maxHTTPFrame+1), proto, http.StatusRequestEntityTooLarge},
	}
	for _, tc := range cases {
		resp, out := htp_do(t, htp_client(), srv.URL+tc.path, tc.method, tc.body, tc.hdr)
		if resp.StatusCode != tc.status {
			t.Fatalf("%s: status = %d, want %d (body %q)", tc.name, resp.StatusCode, tc.status, out)
		}
		if got := resp.Header.Get(mcpProtocolVersionHeader); got != version {
			t.Fatalf("%s: %s = %q, want %q mirrored on the rejection", tc.name, mcpProtocolVersionHeader, got, version)
		}
		if got := resp.Header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("%s: Cache-Control = %q", tc.name, got)
		}
	}
}

// TestHtpUnknownPathIsServed documents that there is no router guard: the
// handler answers on any path (finding, not an intended 404).
func TestHtpUnknownPathIsServed(t *testing.T) {
	htp_env(t)
	srv := httptest.NewServer(mcpHTTPHandler())
	defer srv.Close()
	body := htp_callFrame(4)
	resp, out := htp_do(t, htp_client(), srv.URL+"/definitely/not/a/route", http.MethodPost, body, nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(out, body) {
		t.Fatalf("unknown path: status = %d body = %q (expected the current no-404 behaviour)", resp.StatusCode, out)
	}
}

// TestHtpUpstreamStatusAndHeaders: a JSON-RPC error status from the upstream is
// relayed with its body and no-store, and Mcp-* response headers are copied.
func TestHtpUpstreamStatusAndHeaders(t *testing.T) {
	htp_env(t)
	upBody := []byte(`{"jsonrpc":"2.0","id":7,"error":{"code":-32603,"message":"boom"}}`)
	var mu sync.Mutex
	var seen []byte
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = b
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(mcpMethodHeader, "tools/call")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write(upBody)
	}))
	defer up.Close()

	srv := httptest.NewServer(mcpHTTPHandlerUpstream(up.URL))
	defer srv.Close()

	req := htp_callFrame(7)
	resp, out := htp_do(t, htp_client(), srv.URL, http.MethodPost, req, map[string]string{mcpProtocolVersionHeader: "2025-06-18"})
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 relayed (body %q)", resp.StatusCode, out)
	}
	if !bytes.Equal(out, upBody) {
		t.Fatalf("upstream body not relayed: %q", out)
	}
	if got := resp.Header.Get(mcpMethodHeader); got != "tools/call" {
		t.Fatalf("%s = %q, want the upstream value copied", mcpMethodHeader, got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if !bytes.Equal(seen, req) {
		t.Fatalf("upstream saw %q, want %q", seen, req)
	}
}

// TestHtpUpstreamUnavailableFrame: an unreachable upstream becomes a JSON-RPC
// error frame answering the caller's own id (never an HTTP 503).
func TestHtpUpstreamUnavailableFrame(t *testing.T) {
	htp_env(t)
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	srv := httptest.NewServer(mcpHTTPHandlerUpstream(deadURL))
	defer srv.Close()

	resp, out := htp_do(t, htp_client(), srv.URL, http.MethodPost, htp_callFrame(7), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 with an error frame (body %q)", resp.StatusCode, out)
	}
	var payload struct {
		ID    json.RawMessage `json:"id"`
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatalf("frame is not JSON: %q", out)
	}
	if string(payload.ID) != "7" {
		t.Fatalf("error frame id = %s, want the caller's 7", payload.ID)
	}
	if payload.Error.Code != -32000 || payload.Error.Message != "upstream unavailable" {
		t.Fatalf("error = %+v, want -32000 upstream unavailable", payload.Error)
	}
}

// TestHtpUpstreamTimeoutTranslation: a hung upstream hits the client timeout and
// is translated immediately, without holding the request for the full sleep.
func TestHtpUpstreamTimeoutTranslation(t *testing.T) {
	htp_env(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":9,"result":{}}`))
	}))
	defer up.Close()

	// A hung upstream must be cut off by upstreamHTTPTimeout, leaving the write
	// deadline still open to deliver the -32000 frame. Shrink the real pair.
	oldClient, oldUpstream, oldWrite := upstreamHTTPClient, upstreamHTTPTimeout, httpWriteTimeout
	upstreamHTTPTimeout = 40 * time.Millisecond
	httpWriteTimeout = 200 * time.Millisecond
	upstreamHTTPClient = newUpstreamHTTPClient()
	t.Cleanup(func() {
		upstreamHTTPClient, upstreamHTTPTimeout, httpWriteTimeout = oldClient, oldUpstream, oldWrite
	})

	srv := httptest.NewServer(mcpHTTPHandlerUpstream(up.URL))
	defer srv.Close()

	start := time.Now()
	resp, out := htp_do(t, htp_client(), srv.URL, http.MethodPost, htp_callFrame(9), nil)
	elapsed := time.Since(start)
	if elapsed > 300*time.Millisecond {
		t.Fatalf("request held %v for a 40ms upstream timeout", elapsed)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d (body %q)", resp.StatusCode, out)
	}
	var payload struct {
		ID    json.RawMessage `json:"id"`
		Error struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatalf("frame is not JSON: %q", out)
	}
	if payload.Error.Code != -32000 || string(payload.ID) != "9" {
		t.Fatalf("timeout frame = %s: %q", payload.ID, out)
	}
}

// TestHtpFrameIDMapping: numeric and string ids map through, and two id-less
// frames get different 16-hex content hashes (generated, never a constant).
func TestHtpFrameIDMapping(t *testing.T) {
	num, err := decodeFrame([]byte(`{"jsonrpc":"2.0","id":42,"method":"tools/call"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := receiptFrameID(num); got != "42" {
		t.Fatalf("numeric id -> %q, want \"42\"", got)
	}
	str, err := decodeFrame([]byte(`{"jsonrpc":"2.0","id":"req-abc","method":"tools/call"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := receiptFrameID(str); got != "req-abc" {
		t.Fatalf("string id -> %q", got)
	}

	a, _ := decodeFrame([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	b, _ := decodeFrame([]byte(`{"jsonrpc":"2.0","method":"notifications/cancelled"}`))
	idA, idB := receiptFrameID(a), receiptFrameID(b)
	hex16 := regexp.MustCompile(`^[0-9a-f]{16}$`)
	for _, got := range []string{idA, idB} {
		if !hex16.MatchString(got) {
			t.Fatalf("id-less frame id = %q, want a 16-hex content hash", got)
		}
	}
	if idA == idB {
		t.Fatalf("id-less frames share the constant %q; the hash must follow the content", idA)
	}
}

// TestHtpLatency1KiBProxyRoundTrip calibrates one full proxy round trip of a
// 1 KiB frame (advisory wait and audit I/O included).
func TestHtpLatency1KiBProxyRoundTrip(t *testing.T) {
	if testing.Short() {
		t.Skip("calibration")
	}
	htp_env(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}))
	defer up.Close()
	srv := httptest.NewServer(mcpHTTPHandlerUpstream(up.URL))
	defer srv.Close()

	body := htp_padBody(1024)
	client := htp_client()
	for i := 0; i < 20; i++ { // warm-up: TLS-free but first hit loads registry/receipt chain
		if resp, out := htp_do(t, client, srv.URL, http.MethodPost, body, nil); resp.StatusCode != http.StatusOK || len(out) != len(body) {
			t.Fatalf("warm-up: status = %d len = %d", resp.StatusCode, len(out))
		}
	}

	const iters = 240
	durs := make([]time.Duration, 0, iters)
	ttfbs := make([]time.Duration, 0, iters)
	for i := 0; i < iters; i++ {
		start := time.Now()
		req, err := authHTTPNewRequest(http.MethodPost, srv.URL, bytes.NewReader(body))
		if err != nil {
			t.Fatalf("build request: %v", err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("iteration %d: %v", i, err)
		}
		first := make([]byte, 1)
		if _, err := io.ReadFull(resp.Body, first); err != nil {
			t.Fatalf("iteration %d: first byte: %v", i, err)
		}
		ttfbs = append(ttfbs, time.Since(start))
		rest, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("iteration %d: body: %v", i, err)
		}
		durs = append(durs, time.Since(start))
		if resp.StatusCode != http.StatusOK || !bytes.Equal(append(first, rest...), body) {
			t.Fatalf("iteration %d: status = %d len = %d", i, resp.StatusCode, 1+len(rest))
		}
	}
	sort.Slice(durs, func(i, j int) bool { return durs[i] < durs[j] })
	sort.Slice(ttfbs, func(i, j int) bool { return ttfbs[i] < ttfbs[j] })
	at := func(q float64) time.Duration {
		return durs[int(float64(len(durs)-1)*q)]
	}
	over50 := 0
	for _, d := range durs {
		if d >= 50*time.Millisecond {
			over50++
		}
	}
	t.Logf("1 KiB proxy round trip, %d iterations: median=%v p90=%v p95=%v p99=%v max=%v over50ms=%d",
		iters, at(0.5), at(0.9), at(0.95), at(0.99), durs[len(durs)-1], over50)
	t.Logf("same frames, time to first byte: median=%v p90=%v p95=%v p99=%v",
		ttfbs[len(ttfbs)/2], ttfbs[int(float64(len(ttfbs)-1)*0.9)], ttfbs[int(float64(len(ttfbs)-1)*0.95)], ttfbs[int(float64(len(ttfbs)-1)*0.99)])

	// Same frames, fresh connection each time: includes the handler's bounded
	// advisory wait, which the keep-alive numbers above also pay (plus the
	// receipt append that follows every reply).
	fresh := &http.Client{Timeout: 15 * time.Second, Transport: authRoundTripper{base: &http.Transport{DisableKeepAlives: true}}}
	defer fresh.CloseIdleConnections()
	freshDurs := make([]time.Duration, 0, iters)
	for i := 0; i < iters; i++ {
		start := time.Now()
		resp, out := htp_do(t, fresh, srv.URL, http.MethodPost, body, nil)
		freshDurs = append(freshDurs, time.Since(start))
		if resp.StatusCode != http.StatusOK || !bytes.Equal(out, body) {
			t.Fatalf("fresh iteration %d: status = %d len = %d", i, resp.StatusCode, len(out))
		}
	}
	sort.Slice(freshDurs, func(i, j int) bool { return freshDurs[i] < freshDurs[j] })
	fat := func(q float64) time.Duration { return freshDurs[int(float64(len(freshDurs)-1)*q)] }
	t.Logf("1 KiB proxy round trip, fresh connection, %d iterations: median=%v p90=%v p95=%v p99=%v max=%v",
		iters, fat(0.5), fat(0.9), fat(0.95), fat(0.99), freshDurs[len(freshDurs)-1])

	// Pass-path cost only: this 1 KiB frame carries no need_label, so the
	// router answers locally and this times the decision pass, not an SO call.
	d := newDecisionBridge()
	f, err := decodeFrame(body)
	if err != nil {
		t.Fatal(err)
	}
	adv := make([]time.Duration, 0, 100)
	over := 0
	for i := 0; i < 100; i++ {
		start := time.Now()
		done := make(chan struct{})
		go func() {
			d.advisoryHTTP(context.Background(), body, f)
			close(done)
		}()
		select {
		case <-done:
			adv = append(adv, time.Since(start))
		case <-time.After(150 * time.Millisecond):
			over++
			adv = append(adv, 150*time.Millisecond)
		}
	}
	sort.Slice(adv, func(i, j int) bool { return adv[i] < adv[j] })
	t.Logf("decision pass path (out of scope, no SO), 100 iterations: median=%v p95=%v max=%v over150ms=%d",
		adv[len(adv)/2], adv[int(float64(len(adv)-1)*0.95)], adv[len(adv)-1], over)

	// Cause check: the baked registry has two keyless loopback slots
	// (localhost:11434, 127.0.0.1:8788) that the advisory pool dials. A costed
	// loopback line replaces them with a live local stub; if the proxy latency
	// drops, the cost was refused connects, not the frame work.
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"clef","answers":{},"usage":{}}`)
	}))
	defer stub.Close()
	t.Setenv("HTP_SO_KEY", "htp")
	dir := filepath.Join(os.Getenv("HOME"), ".walsy-system1")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	line := "Flide Local, " + stub.URL + "/v1/systemone, HTP_SO_KEY, 1\n"
	if err := os.WriteFile(filepath.Join(dir, "providers.txt"), []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	fast := httptest.NewServer(mcpHTTPHandlerUpstream(up.URL))
	defer fast.Close()
	fastDurs := make([]time.Duration, 0, 100)
	for i := 0; i < 100; i++ {
		start := time.Now()
		if resp, out := htp_do(t, client, fast.URL, http.MethodPost, body, nil); resp.StatusCode != http.StatusOK || len(out) != len(body) {
			t.Fatalf("live-loopback iteration %d: status = %d len = %d", i, resp.StatusCode, len(out))
		}
		fastDurs = append(fastDurs, time.Since(start))
	}
	sort.Slice(fastDurs, func(i, j int) bool { return fastDurs[i] < fastDurs[j] })
	t.Logf("1 KiB proxy round trip with a live loopback SO slot, 100 iterations: median=%v p95=%v max=%v",
		fastDurs[len(fastDurs)/2], fastDurs[int(float64(len(fastDurs)-1)*0.95)], fastDurs[len(fastDurs)-1])
}

// TestHtpConcurrencyProbe reports where the HTTP surface starts erroring under
// concurrent proxy traffic (a table, no invented ceiling).
func TestHtpConcurrencyProbe(t *testing.T) {
	if testing.Short() {
		t.Skip("calibration")
	}
	htp_env(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	}))
	defer up.Close()
	srv := httptest.NewServer(mcpHTTPHandlerUpstream(up.URL))
	defer srv.Close()

	// Every reply also appends a receipt: appendChainReceipt (decision_bridge.go)
	// reloads and re-verifies the whole JSONL chain under one process-wide mutex,
	// so an append is O(chain) and the chain is O(n). The ceiling measured here
	// is that ledger, not net/http; the levels stop where stalls start so the
	// probe stays bounded.
	body := htp_padBody(1024)
	for _, conc := range []int{1, 8, 32, 64, 128} {
		n := conc * 4
		client := &http.Client{
			Timeout:   10 * time.Second,
			Transport: authRoundTripper{base: &http.Transport{MaxIdleConns: 128, MaxIdleConnsPerHost: 128}},
		}
		var (
			wg     sync.WaitGroup
			mu     sync.Mutex
			errs   int
			stalls int
			sem    = make(chan struct{}, conc)
		)
		start := time.Now()
		for i := 0; i < n; i++ {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				req, err := authHTTPNewRequest(http.MethodPost, srv.URL, bytes.NewReader(body))
				if err != nil {
					panic(err)
				}
				req.Header.Set("Content-Type", "application/json")
				resp, err := client.Do(req)
				if err != nil {
					mu.Lock()
					if ne, ok := err.(net.Error); ok && ne.Timeout() {
						stalls++
					} else {
						errs++
					}
					mu.Unlock()
					return
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					mu.Lock()
					errs++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		elapsed := time.Since(start)
		t.Logf("concurrency=%3d requests=%4d elapsed=%8v throughput=%7.1f req/s errors=%d stalls=%d",
			conc, n, elapsed.Round(time.Millisecond), float64(n)/elapsed.Seconds(), errs, stalls)
		// Timeouts are load, not breakage: with 15 agents on this box a 10s stall
		// says nothing about the handler. Hard errors are the signal.
		if errs != 0 && conc <= 32 {
			t.Errorf("concurrency %d: %d hard errors out of %d", conc, errs, n)
		}
		client.CloseIdleConnections()
	}
	// shortcut: the receipt ledger is written inside the handler but its append
	// is not bound to the request context, so a late write can land after the
	// last reply; wait it out instead of racing t.TempDir cleanup.
	time.Sleep(300 * time.Millisecond)
}

// A stalled advisory SO must not pin the client for its whole duration: the
// reply waits at most advisoryHTTPGrace (100ms) and then the work is cancelled.
func TestHtpAdvisoryWaitIsBounded(t *testing.T) {
	htp_env(t)
	release := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	calls, inFlight := 0, 0
	so := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		calls++
		inFlight++
		mu.Unlock()
		<-release
		mu.Lock()
		inFlight--
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"clef","answers":{},"usage":{}}`)
	}))
	t.Cleanup(so.Close)
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	t.Setenv("EVREN_API_KEY", "htp-advisory-dummy")
	t.Setenv("WALSY_SO_MODE", "")
	oldEndpoint, oldTimeout := soEndpoint, soTimeout
	soEndpoint, soTimeout = so.URL, 1500*time.Millisecond
	t.Cleanup(func() { soEndpoint, soTimeout = oldEndpoint, oldTimeout })
	routerReset()

	srv := httptest.NewServer(mcpHTTPHandlerUpstream(""))
	t.Cleanup(srv.Close)
	body := []byte(`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"state":"classify the http frame","need_label":true,"no_scratch":true,"safe":true,"reversible":true,"authority":true,"calibrated":true,"opt_in":true,"phase":"before-model"}}`)
	start := time.Now()
	resp, out := htp_do(t, htp_client(), srv.URL, http.MethodPost, body, map[string]string{mcpProtocolVersionHeader: "2025-06-18"})
	elapsed := time.Since(start)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(out, body) {
		t.Fatalf("reply = %d %q, want 200 echo", resp.StatusCode, out)
	}
	// Contract pinned by e2e_router_calib_test.go and archive_legacy_test.go:
	// the reply waits for the advisory pass but only
	// for advisoryHTTPGrace (100ms). A wait for the held SO (1500ms here) would
	// blow this bound.
	if elapsed >= 300*time.Millisecond {
		t.Fatalf("reply waited %v on advisory work, want < 300ms (100ms grace)", elapsed)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		started, held := calls >= 1, inFlight >= 1
		mu.Unlock()
		if started && held {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("advisory never reached the stub: calls>=1=%v inFlight>=1=%v", started, held)
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Logf("reply in %v while the advisory SO was still held", elapsed)
}

func TestHtpAdvisoryWorkerKeepsSpawnHome(t *testing.T) {
	homeA, homeB := t.TempDir(), t.TempDir()
	t.Setenv("HOME", homeA)
	t.Setenv("EVREN_API_KEY", "htp-advisory-dummy")
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("WALSY_SO_APPROVER", "")
	release := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	calls, inFlight := 0, 0
	so := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		calls++
		inFlight++
		mu.Unlock()
		<-release
		mu.Lock()
		inFlight--
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"clef","answers":{},"usage":{}}`)
	}))
	t.Cleanup(so.Close)
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	oldEndpoint, oldTimeout := soEndpoint, soTimeout
	soEndpoint, soTimeout = so.URL, 1500*time.Millisecond
	t.Cleanup(func() { soEndpoint, soTimeout = oldEndpoint, oldTimeout })
	routerReset()
	t.Cleanup(routerReset)

	srv := httptest.NewServer(mcpHTTPHandlerUpstream(""))
	t.Cleanup(srv.Close)
	body := []byte(`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"state":"classify the http frame","need_label":true,"no_scratch":true,"safe":true,"reversible":true,"authority":true,"calibrated":true,"opt_in":true,"phase":"before-model"}}`)
	resp, out := htp_do(t, htp_client(), srv.URL, http.MethodPost, body, map[string]string{mcpProtocolVersionHeader: "2025-06-18"})
	if resp.StatusCode != http.StatusOK || !bytes.Equal(out, body) {
		t.Fatalf("reply = %d %q, want 200 echo", resp.StatusCode, out)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		started, held := calls >= 1, inFlight >= 1
		mu.Unlock()
		if started && held {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("advisory never reached the stub: calls>=1=%v inFlight>=1=%v", started, held)
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Setenv("HOME", homeB)
	// Remove anything pre-SO hooks wrote under the spawn HOME. Only a worker
	// bound to homeA recreates it after release; resolving HOME at write time
	// would land under homeB instead.
	if err := os.RemoveAll(filepath.Join(homeA, routerDir)); err != nil {
		t.Fatalf("clear spawn HOME state: %v", err)
	}
	once.Do(func() { close(release) })
	advisoryWG.Wait()
	if _, err := os.Stat(filepath.Join(homeA, routerDir, routerAuditName)); err != nil {
		t.Fatalf("async worker did not write audit under its spawn HOME: %v", err)
	}
}

// Only a revision this endpoint speaks is echoed; anything else is refused
// instead of being mirrored as if it had been negotiated.
func TestHtpProtocolVersionValidation(t *testing.T) {
	htp_env(t)
	h := mcpHTTPHandlerUpstream("")
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	body := htp_callFrame(3)

	resp, out := htp_do(t, htp_client(), srv.URL, http.MethodPost, body, map[string]string{mcpProtocolVersionHeader: "2025-06-18"})
	if resp.StatusCode != http.StatusOK || resp.Header.Get(mcpProtocolVersionHeader) != "2025-06-18" {
		t.Fatalf("supported version: %d echo=%q body=%s", resp.StatusCode, resp.Header.Get(mcpProtocolVersionHeader), out)
	}

	resp, out = htp_do(t, htp_client(), srv.URL, http.MethodPost, body, map[string]string{mcpProtocolVersionHeader: "1999-01-01"})
	htp_wantJSONError(t, resp, out, http.StatusBadRequest, "unsupported MCP protocol version")
	if got := resp.Header.Get(mcpProtocolVersionHeader); got != "" {
		t.Fatalf("unsupported version echoed as %q, want no echo", got)
	}

	resp, out = htp_do(t, htp_client(), srv.URL, http.MethodPost, body, nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get(mcpProtocolVersionHeader) != "" {
		t.Fatalf("absent version: %d echo=%q body=%s", resp.StatusCode, resp.Header.Get(mcpProtocolVersionHeader), out)
	}
}

// An upstream HTML error page must not be relabelled application/json.
func TestHtpUpstreamContentTypePassthrough(t *testing.T) {
	htp_env(t)
	const page = "<html><body>bad gateway</body></html>"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, page)
	}))
	t.Cleanup(up.Close)

	srv := httptest.NewServer(mcpHTTPHandlerUpstream(up.URL))
	t.Cleanup(srv.Close)
	resp, out := htp_do(t, htp_client(), srv.URL, http.MethodPost, htp_callFrame(4), nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want the upstream text/html", got)
	}
	if string(out) != page {
		t.Fatalf("body = %q, want upstream page", out)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
}

// A notification has no id, so it gets 202 and no body - echoing it (or a
// fabricated {"id":null,...} error) would be a reply to nobody.
func TestHtpNotificationAcceptedWithoutBody(t *testing.T) {
	htp_env(t)
	note := []byte(`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`)
	for name, h := range map[string]http.Handler{
		"echo":  mcpHTTPHandlerUpstream(""),
		"proxy": mcpHTTPHandlerUpstream(htp_okUpstream(t).URL),
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(h)
			t.Cleanup(srv.Close)
			resp, out := htp_do(t, htp_client(), srv.URL, http.MethodPost, note, nil)
			if resp.StatusCode != http.StatusAccepted {
				t.Fatalf("status = %d, want 202; body = %s", resp.StatusCode, out)
			}
			if len(out) != 0 {
				t.Fatalf("body = %q, want empty", out)
			}
			if got := resp.Header.Get("Cache-Control"); got != "no-store" {
				t.Fatalf("Cache-Control = %q, want no-store", got)
			}
		})
	}
}

func htp_okUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	t.Cleanup(up.Close)
	return up
}

// The upstream deadline must leave the write deadline enough room to send the
// -32000 frame, and the client must actually use that deadline.
func TestHtpUpstreamTimeoutsAreOrdered(t *testing.T) {
	if upstreamHTTPTimeout >= httpWriteTimeout {
		t.Fatalf("upstream timeout %v >= write timeout %v: a hung upstream kills the error reply", upstreamHTTPTimeout, httpWriteTimeout)
	}
	if got := upstreamHTTPClient.Timeout; got != upstreamHTTPTimeout {
		t.Fatalf("client timeout = %v, want %v", got, upstreamHTTPTimeout)
	}
	tr, ok := upstreamHTTPClient.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport is %T, want *http.Transport with raised idle budget", upstreamHTTPClient.Transport)
	}
	if tr.MaxIdleConnsPerHost < 32 {
		t.Fatalf("MaxIdleConnsPerHost = %d, want >= 32", tr.MaxIdleConnsPerHost)
	}
}

// A refused request must not consume a session-pin slot: otherwise a caller
// that can reach the handler fills maxSessionPins with rejected session ids and
// later legitimate named sessions get 503 in enforcing mode until the handler
// is recreated.
func TestHtpRejectedRequestsConsumeNoSessionPin(t *testing.T) {
	htp_env(t)
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	srv := httptest.NewServer(mcpHTTPHandlerUpstream(""))
	t.Cleanup(srv.Close)
	client := htp_client()

	for i := 0; i < maxSessionPins+8; i++ {
		req, err := authHTTPNewRequest(http.MethodGet, srv.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(mcpSessionHeader, "rejected-"+strconv.Itoa(i))
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("rejected request %d = %d, want 405", i, resp.StatusCode)
		}
	}

	resp, out := htp_do(t, client, srv.URL, http.MethodPost, htp_callFrame(7),
		map[string]string{mcpProtocolVersionHeader: "2025-06-18", mcpSessionHeader: "legit-1"})
	if resp.StatusCode == http.StatusServiceUnavailable || strings.Contains(string(out), "session pin") {
		t.Fatalf("legitimate session refused after rejected requests: %d %s", resp.StatusCode, out)
	}
}

const (
	w03_SOOK        = `{"model":"clef","answers":{"gate":{"type":"choice","choice":"yes","confidence":0.99,"probabilities":{"yes":0.99,"no":0.01}}},"usage":{"credits":2}}`
	w03_promptBody  = "SECRETPROMPTBODY-DO-NOT-SEND"
	w03_testKey     = "sim-test-key"
	w03_maxSOState  = 4096
	w03_deadlineCap = 250 * time.Millisecond
)

type w03_SOPost struct {
	body   []byte
	key    string
	remote string
}

type w03_SOStub struct {
	srv         *httptest.Server
	mu          sync.Mutex
	posts       []w03_SOPost
	delay       time.Duration
	inFlight    int
	maxInFlight int
}

func w03_newSOStub() *w03_SOStub {
	s := &w03_SOStub{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		s.mu.Lock()
		s.inFlight++
		if s.inFlight > s.maxInFlight {
			s.maxInFlight = s.inFlight
		}
		s.posts = append(s.posts, w03_SOPost{body: body, key: r.Header.Get("x-api-key"), remote: r.RemoteAddr})
		d := s.delay
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			s.inFlight--
			s.mu.Unlock()
		}()
		if d > 0 {
			select {
			case <-time.After(d):
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, w03_SOOK)
	}))
	return s
}

func (s *w03_SOStub) setDelay(d time.Duration) {
	s.mu.Lock()
	s.delay = d
	s.mu.Unlock()
}

func (s *w03_SOStub) reset() {
	s.mu.Lock()
	s.posts = nil
	s.maxInFlight = 0
	s.mu.Unlock()
}

func (s *w03_SOStub) snapshot() ([]w03_SOPost, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]w03_SOPost(nil), s.posts...), s.maxInFlight
}

type w03_syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *w03_syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *w03_syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func w03_home(t *testing.T, config string) string {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".walsy-system1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir state dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.txt"), []byte(config), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	prompts := `[{"name":"sim","text":"` + w03_promptBody + `"}]`
	if err := os.WriteFile(filepath.Join(dir, "prompts.json"), []byte(prompts), 0o600); err != nil {
		t.Fatalf("write prompts: %v", err)
	}
	return home
}

func w03_env(home, endpoint string) []string {
	drop := map[string]bool{
		"HOME": true, "TMPDIR": true, "WALSY_SO_MODE": true, "WALSY_SO_ENDPOINT": true,
		"EVREN_API_KEY": true, "NO_PROXY": true, "no_proxy": true,
		"HTTP_PROXY": true, "http_proxy": true, "HTTPS_PROXY": true, "https_proxy": true,
		"ALL_PROXY": true, "all_proxy": true,
	}
	env := make([]string, 0, len(os.Environ())+10)
	for _, kv := range os.Environ() {
		key := strings.SplitN(kv, "=", 2)[0]
		if drop[key] {
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"HOME="+home,
		"TMPDIR="+home,
		"WALSY_SO_MODE=",
		"WALSY_SO_ENDPOINT="+endpoint,
		"EVREN_API_KEY="+w03_testKey,
		"NO_PROXY=*",
		"no_proxy=*",
		"CGO_ENABLED=0",
	)
}

func w03_build(t *testing.T, home, endpoint string) string {
	t.Helper()
	bin := filepath.Join(home, "walsy-system1")
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/walsy-system1")
	cmd.Env = w03_env(home, endpoint)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

func w03_frame(id int, state string) []byte {
	return []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"system1_status","arguments":{},"state":%q,"phase":"before-model","need_label":true,"no_scratch":true,"safe":true,"reversible":true,"authority":true,"calibrated":true,"opt_in":true,"method":"tools/call"}}`, id, state))
}

func w03_postMCP(client *http.Client, url string, frame []byte) (int, time.Duration, []byte, error) {
	send := func() (*http.Response, error) {
		req, err := authHTTPNewRequest(http.MethodPost, url, bytes.NewReader(frame))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("MCP-Protocol-Version", "2025-06-18")
		return client.Do(req)
	}
	start := time.Now()
	resp, err := w03_dialRetry(send)
	if err != nil {
		return 0, time.Since(start), nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, time.Since(start), body, err
}

// A long -race run exhausts the ephemeral port range, and macOS then refuses a
// fresh loopback dial with "can't assign requested address" before any byte is
// sent. The dial carries no state, so retry it instead of failing the run.
func w03_dialRetry(send func() (*http.Response, error)) (*http.Response, error) {
	resp, err := send()
	for i := 0; i < 40 && err != nil && strings.Contains(err.Error(), "can't assign requested address"); i++ {
		time.Sleep(50 * time.Millisecond)
		resp, err = send()
	}
	return resp, err
}

func w03_get(client *http.Client, url string) (int, []byte, error) {
	resp, err := client.Get(url)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, body, err
}

func w03_spawnHTTP(t *testing.T, bin, home, endpoint, upstream string) string {
	t.Helper()
	cmd := exec.Command(bin, "-transport", "http", "-upstream", upstream)
	stderr := &w03_syncBuffer{}
	cmd.Stderr = stderr
	cmd.Env = w03_env(home, endpoint)
	if err := cmd.Start(); err != nil {
		t.Fatalf("spawn http binary: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	re := regexp.MustCompile(`"listen_addr":"([^"]+)"`)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if m := re.FindStringSubmatch(stderr.String()); len(m) == 2 {
			return "http://" + m[1]
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no listen_addr in stderr: %s", stderr.String())
	return ""
}

type w03_tools struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
}

func w03_spawnTools(t *testing.T, bin, home, endpoint string) *w03_tools {
	t.Helper()
	cmd := exec.Command(bin, "-transport", "tools")
	cmd.Env = w03_env(home, endpoint)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("spawn tools binary: %v", err)
	}
	c := &w03_tools{cmd: cmd, in: in, out: bufio.NewReader(out)}
	t.Cleanup(func() { c.stop() })
	return c
}

func (c *w03_tools) stop() {
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	_ = c.in.Close()
	_ = c.cmd.Wait()
}

func (c *w03_tools) roundTrip(frame []byte) ([]byte, error) {
	if _, err := c.in.Write(append(append([]byte(nil), frame...), '\n')); err != nil {
		return nil, err
	}
	type result struct {
		line []byte
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		line, err := c.out.ReadBytes('\n')
		ch <- result{line: line, err: err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		return bytes.TrimSpace(r.line), nil
	case <-time.After(5 * time.Second):
		return nil, fmt.Errorf("tools reply timeout")
	}
}

func w03_spawnDashboard(t *testing.T, bin, home, endpoint string) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve dashboard port: %v", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	cmd := exec.Command(bin, "-transport", "dashboard", "-listen", ":"+strconv.Itoa(port))
	cmd.Env = w03_env(home, endpoint)
	if err := cmd.Start(); err != nil {
		t.Fatalf("spawn dashboard binary: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	client := &http.Client{Timeout: 500 * time.Millisecond}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, _, err := w03_get(client, base+"/api/health"); err == nil {
			return base
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("dashboard did not start at %s", base)
	return ""
}

func w03_audit(home string) string {
	data, err := os.ReadFile(filepath.Join(home, ".walsy-system1", "audit.jsonl"))
	if err != nil {
		return ""
	}
	return string(data)
}

// Advisory SO work runs after the HTTP reply is flushed, so a test reading the
// stub immediately can see an incomplete POST count under a loaded race run.
func w03_waitSOPosts(t *testing.T, s *w03_SOStub, want int) ([]w03_SOPost, int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		posts, inFlight := s.snapshot()
		if len(posts) >= want {
			return posts, inFlight
		}
		if time.Now().After(deadline) {
			t.Fatalf("SO POST count = %d, want %d", len(posts), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func w03_receiptLines(t *testing.T, home string) []string {
	t.Helper()
	path := filepath.Join(home, ".walsy-system1", "receipt.chain")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("read receipt chain: %v", err)
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func w03_echoUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
}

func TestSimF5(t *testing.T) {
	stub := w03_newSOStub()
	defer stub.srv.Close()
	upstream := w03_echoUpstream(t)
	defer upstream.Close()

	home := w03_home(t, "so_mode=advisory\n")
	bin := w03_build(t, home, stub.srv.URL)
	mcp := w03_spawnHTTP(t, bin, home, stub.srv.URL, upstream.URL)
	client := &http.Client{Timeout: 5 * time.Second}

	frame1 := w03_frame(1, "classify sim state one")
	status, _, _, err := w03_postMCP(client, mcp, frame1)
	if err != nil || status != http.StatusOK {
		t.Fatalf("first frame: status=%d err=%v", status, err)
	}
	posts, _ := w03_waitSOPosts(t, stub, 1)
	if len(posts) != 1 {
		t.Fatalf("SO POST count = %d, want 1", len(posts))
	}
	var wire struct {
		Model     string                     `json:"model"`
		State     string                     `json:"state"`
		Questions map[string]json.RawMessage `json:"questions"`
	}
	if err := json.Unmarshal(posts[0].body, &wire); err != nil {
		t.Fatalf("SO body is not JSON: %v", err)
	}
	if wire.Model != "clef" {
		t.Errorf("SO model = %q, want clef", wire.Model)
	}
	if _, ok := wire.Questions["gate"]; !ok || len(wire.Questions) != 1 {
		t.Errorf("SO questions = %d entries, want one gate object", len(wire.Questions))
	}
	if len(wire.State) > w03_maxSOState {
		t.Errorf("SO state = %d bytes, want <= %d", len(wire.State), w03_maxSOState)
	}
	if !strings.Contains(wire.State, `"sha256"`) {
		t.Errorf("SO state has no prompt digest: %s", wire.State)
	}
	if bytes.Contains(posts[0].body, []byte(w03_promptBody)) {
		t.Error("SO POST leaked a prompt body")
	}
	if posts[0].key != "" {
		t.Errorf("loopback SO x-api-key = %q, want none", posts[0].key)
	}
	audit := w03_audit(home)
	for _, want := range []string{`"event":"call"`, `"latency_ms"`, `"credits":"2"`} {
		if !strings.Contains(audit, want) {
			t.Errorf("audit.jsonl missing %s (bytes=%d)", want, len(audit))
		}
	}
	for _, leak := range []string{w03_testKey, w03_promptBody, `"choice"`, `"confidence"`, `"probabilities"`} {
		if strings.Contains(audit, leak) {
			t.Errorf("audit.jsonl leaked %q (bytes=%d)", leak, len(audit))
		}
	}

	frame2 := w03_frame(2, "classify sim state two")
	status, _, _, err = w03_postMCP(client, mcp, frame2)
	if err != nil || status != http.StatusOK {
		t.Fatalf("second frame: status=%d err=%v", status, err)
	}
	posts, _ = w03_waitSOPosts(t, stub, 2)
	if len(posts) != 2 {
		t.Fatalf("SO POST count = %d, want 2", len(posts))
	}
	if posts[1].remote != posts[0].remote {
		t.Errorf("SO connections differ: %q then %q (keep-alive not reused)", posts[0].remote, posts[1].remote)
	}

	status, _, _, err = w03_postMCP(client, mcp, frame1)
	if err != nil || status != http.StatusOK {
		t.Fatalf("cache replay frame: status=%d err=%v", status, err)
	}
	posts, _ = stub.snapshot()
	if len(posts) != 2 {
		t.Errorf("SO POST count after replay = %d, want 2 (cache hit)", len(posts))
	}

	stub.setDelay(400 * time.Millisecond)
	deadlineFrame := w03_frame(3, "classify sim state deadline")
	_, elapsed, _, err := w03_postMCP(client, mcp, deadlineFrame)
	if err != nil {
		t.Fatalf("deadline frame: %v", err)
	}
	if elapsed >= w03_deadlineCap {
		t.Errorf("400ms SO response took %v, want < %v (150ms deadline)", elapsed, w03_deadlineCap)
	}
	stub.setDelay(0)

	stub.reset()
	stub.setDelay(150 * time.Millisecond)
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			frame := w03_frame(100+n, fmt.Sprintf("classify sim parallel %d", n))
			st, _, _, e := w03_postMCP(client, mcp, frame)
			if e != nil || st != http.StatusOK {
				errs <- fmt.Errorf("parallel frame %d: status=%d err=%v", n, st, e)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
	posts, maxInFlight := stub.snapshot()
	// Bounded concurrency: N28/T1 allow 2 simultaneous SO POSTs; never more.
	// Redaction checks above still reject any secret/sensitive data in those posts.
	if maxInFlight > 2 {
		t.Errorf("parallel SO POST max in-flight = %d, want <=2 (bounded concurrency cap)", maxInFlight)
	}
	for i, p := range posts {
		if len(p.body) == 0 || p.body[0] != '{' {
			t.Errorf("SO POST %d is not a single object: %q", i, p.body)
		}
	}
}

func TestSimF6(t *testing.T) {
	stub := w03_newSOStub()
	defer stub.srv.Close()
	upstream := w03_echoUpstream(t)
	defer upstream.Close()

	home := w03_home(t, "so_mode=advisory\nadmit_baseline=0.2\ndrift_tolerance=0.1\n")
	bin := w03_build(t, home, stub.srv.URL)
	client := &http.Client{Timeout: 5 * time.Second}

	base := w03_spawnDashboard(t, bin, home, stub.srv.URL)
	status, healthBody, err := w03_get(client, base+"/api/health")
	if err != nil || status != http.StatusOK {
		t.Fatalf("health: status=%d err=%v", status, err)
	}
	var health map[string]any
	if err := json.Unmarshal(healthBody, &health); err != nil {
		t.Fatalf("health is not JSON: %v", err)
	}
	for _, key := range []string{"ok", "build_sha", "vcs_modified", "items_sha256", "receipt_sha256", "so_mode", "so_endpoint_host"} {
		if _, ok := health[key]; !ok {
			t.Errorf("health fingerprint missing %s", key)
		}
	}
	if got := health["so_mode"]; got != "advisory" {
		t.Errorf("health so_mode = %v, want advisory from config", got)
	}
	if got := health["so_endpoint_host"]; got != strings.TrimPrefix(stub.srv.URL, "http://") {
		t.Errorf("health so_endpoint_host = %v, want %s", got, strings.TrimPrefix(stub.srv.URL, "http://"))
	}
	for _, key := range []string{"items_sha256", "receipt_sha256"} {
		if got, _ := health[key].(string); len(got) != 64 {
			t.Errorf("health %s = %q, want 64 hex chars", key, got)
		}
	}
	_, again, err := w03_get(client, base+"/api/health")
	if err != nil || !bytes.Equal(again, healthBody) {
		t.Errorf("health fingerprint changed: %q then %q (%v)", healthBody, again, err)
	}

	status, page, err := w03_get(client, base+"/")
	if err != nil || status != http.StatusOK {
		t.Fatalf("dashboard home: status=%d err=%v", status, err)
	}
	lowerPage := strings.ToLower(string(page))
	for _, marker := range []string{`id="feedback"`, "feedback (read-only)", "feedback-text"} {
		if strings.Contains(lowerPage, marker) {
			t.Errorf("dashboard home still serves feedback UI marker %q", marker)
		}
	}
	for _, marker := range []string{
		`<a class="brand" href="/"`,
		`class="topbar-nav"`,
		`href="https://www.linkedin.com/in/kerem-urhan-225870436/"`,
		`href="https://github.com/walsykerem/walsy-system1"`,
		`>github star me</a>`,
	} {
		if !strings.Contains(lowerPage, marker) {
			t.Errorf("dashboard home missing header marker %q", marker)
		}
	}
	headerStart := strings.Index(lowerPage, `<header class="topbar">`)
	headerEnd := strings.Index(lowerPage, `</header>`)
	if headerStart < 0 || headerEnd < 0 || headerEnd < headerStart {
		t.Fatalf("dashboard home missing topbar header")
	}
	header := lowerPage[headerStart:headerEnd]
	last := -1
	for _, marker := range []string{`>github star me</a>`, `>linkedin</a>`, `>system prompts</a>`, `>logs</a>`} {
		at := strings.Index(header, marker)
		if at <= last {
			t.Errorf("topbar link %q out of right-to-left order: positions %v", marker, at)
		}
		last = at
	}
	fbReq, err := authHTTPNewRequest(http.MethodPost, base+"/api/feedback", strings.NewReader(`{"text":"sim"}`))
	if err != nil {
		t.Fatalf("feedback request: %v", err)
	}
	fbReq.Header.Set("Content-Type", "application/json")
	fbReq.Header.Set("Origin", base)
	fbResp, err := client.Do(fbReq)
	if err != nil {
		t.Fatalf("feedback POST: %v", err)
	}
	_ = fbResp.Body.Close()
	if fbResp.StatusCode >= 200 && fbResp.StatusCode < 300 {
		t.Errorf("feedback POST accepted with status %d (feedback mutations must stay rejected)", fbResp.StatusCode)
	}

	nbMCP := w03_spawnHTTP(t, bin, home, stub.srv.URL, upstream.URL)
	// The reply must not wait for the slow upstream. Compare the extra latency
	// a blocked reply adds over a warm baseline instead of a fixed wall clock,
	// so the check still bites when the reply waits for SO work but does not
	// depend on how fast the machine answers.
	if _, _, _, err := w03_postMCP(client, nbMCP, w03_frame(8998, "classify sim nonblocking warmup")); err != nil {
		t.Fatalf("warmup frame: %v", err)
	}
	_, baseElapsed, _, err := w03_postMCP(client, nbMCP, w03_frame(8999, "classify sim nonblocking baseline"))
	if err != nil {
		t.Fatalf("baseline frame: %v", err)
	}
	stub.setDelay(300 * time.Millisecond)
	_, nbElapsed, _, err := w03_postMCP(client, nbMCP, w03_frame(9000, "classify sim nonblocking"))
	if err != nil {
		t.Fatalf("non-blocking frame: %v", err)
	}
	t.Logf("nonblocking reply: baseline %v, delayed %v", baseElapsed, nbElapsed)
	if wait := nbElapsed - baseElapsed; wait >= 150*time.Millisecond {
		t.Errorf("reply waited %v extra on SO/receipt work (baseline %v, delayed %v), want < 150ms", wait, baseElapsed, nbElapsed)
	}
	stub.setDelay(0)
	routerReset() // drain delayed advisory receipts before the layer0 ledger check

	tools := w03_spawnTools(t, bin, home, stub.srv.URL)
	reply, err := tools.roundTrip(w03_frame(1, "classify sim receipt one"))
	if err != nil || !json.Valid(reply) {
		t.Fatalf("tools frame: reply=%q err=%v", reply, err)
	}
	if lines := w03_receiptLines(t, home); len(lines) == 0 {
		t.Errorf("audit chain disabled: tools frame wrote no receipt line")
	}
	if _, err := tools.roundTrip([]byte(`{"jsonrpc":"2.0","id":2,"method":"ping"}`)); err != nil {
		t.Fatalf("ping frame: %v", err)
	}
	// The tools reply waits for its own receipt, but the HTTP child from the
	// nonblocking check above chains its frames from another process, so a
	// count delta between two reads can catch that line instead. Check the
	// ping's own frame id: a layer0 frame must never be chained at all.
	for _, line := range w03_receiptLines(t, home) {
		if strings.Contains(line, `"frame_id":"2"`) {
			t.Errorf("layer0 frame was receipted: %s", line)
		}
	}

	for i := 0; i < 100; i++ {
		frame := w03_frame(1000+i, fmt.Sprintf("classify sim drift %d", i))
		if _, err := tools.roundTrip(frame); err != nil {
			t.Fatalf("drift frame %d: %v", i, err)
		}
	}
	tools.stop()
	audit := w03_audit(home)
	for _, want := range []string{`"event":"admit_rate"`, `"event":"drift_alarm"`} {
		if !strings.Contains(audit, want) {
			t.Errorf("audit.jsonl missing %s after 100 admits (bytes=%d)", want, len(audit))
		}
	}

	// A config key must never be able to disable the audit chain.
	scratch := t.TempDir()
	dir := filepath.Join(scratch, ".walsy-system1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.txt"),
		[]byte("so_mode=advisory\nskip_receipts=true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", scratch)
	if err := soConfigSecurityError(); err == nil {
		t.Fatal("skip_receipts was accepted by the security filter")
	}
}

// w25_stub is an in-process System One endpoint. No real SO call is made.
type w25_stub struct {
	srv    *httptest.Server
	mu     sync.Mutex
	bodies []string
	reply  string
}

const w25_yesReply = `{"model":"clef","answers":{"gate":{"type":"choice","choice":"yes","confidence":0.9,"probabilities":{"yes":0.9,"no":0.1}}}}`
const w25_buildReply = `{"model":"clef","answers":{"gate":{"type":"choice","choice":"build","confidence":0.9,"probabilities":{"build":0.9,"chat":0.1}}}}`

func w25_newStub() *w25_stub {
	s := &w25_stub{reply: w25_yesReply}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.bodies = append(s.bodies, string(b))
		reply := s.reply
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, reply)
	}))
	return s
}

func (s *w25_stub) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.bodies)
}

func (s *w25_stub) body(i int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i < 0 || i >= len(s.bodies) {
		return ""
	}
	return s.bodies[i]
}

func (s *w25_stub) setReply(v string) {
	s.mu.Lock()
	s.reply = v
	s.mu.Unlock()
}

func w25_env(t *testing.T, mode string) *w25_stub {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", mode)
	t.Setenv("EVREN_API_KEY", "sim-w25-only-key")
	t.Setenv("WALSY_ROUTER_DENY", "")
	t.Setenv("WALSY_ROUTER_RETRY_BUDGET", "16")
	// A prior test may pin the prompt digest to a different HOME; clear it so this test's gate key uses its own prompts.
	promptHashMu.Lock()
	promptHashStamp = nil
	promptHashValue = ""
	promptHashMu.Unlock()
	invalidatePromptSnapshot()
	routerReset()
	t.Cleanup(routerReset)
	stub := w25_newStub()
	orig := soEndpoint
	soEndpoint = stub.srv.URL
	t.Cleanup(func() {
		soEndpoint = orig
		stub.srv.Close()
	})
	return stub
}

func w25_waitCount(t *testing.T, s *w25_stub, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if s.count() >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("SO POST count = %d, want >= %d", s.count(), want)
}

const w25_capsNoPhase = `"need_label":true,"no_scratch":true,"safe":true,"reversible":true,` +
	`"authority":true,"calibrated":true,"opt_in":true`

const w25_caps = w25_capsNoPhase + `,"phase":"before-model"`

func w25_frame(method string, id int, params string) []byte {
	return []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q,"params":{%s}}`, id, method, params))
}

func w25_do(t *testing.T, method, url, body, origin string) string {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := authHTTPNewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s %s: status %d body %s", method, url, resp.StatusCode, b)
	}
	return string(b)
}

type w25_soRequest struct {
	Model     string `json:"model"`
	State     string `json:"state"`
	Questions map[string]struct {
		Type     string            `json:"type"`
		Criteria map[string]string `json:"criteria"`
	} `json:"questions"`
}

func w25_checkGenericQuestion(t *testing.T, body string) {
	t.Helper()
	var req w25_soRequest
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatalf("SO body not JSON: %v: %s", err, body)
	}
	if req.Model != "clef" {
		t.Fatalf("SO model = %q, want clef", req.Model)
	}
	if len(req.Questions) != 1 {
		t.Fatalf("SO questions = %d, want 1: %s", len(req.Questions), body)
	}
	q, ok := req.Questions["gate"]
	if !ok {
		t.Fatalf("SO question key missing gate: %s", body)
	}
	if q.Type != "choice" {
		t.Fatalf("SO question type = %q, want choice", q.Type)
	}
	for _, label := range []string{"yes", "no", "other"} {
		if _, ok := q.Criteria[label]; !ok {
			t.Fatalf("SO criteria missing %q: %s", label, body)
		}
	}
	if strings.Contains(body, `"id"`) {
		t.Fatalf("SO body carries a client frame id: %s", body)
	}
}

// FA1: one decide hook per in-scope frame, and no SO POST outside it.
func TestSimFA1SingleHookAndScope(t *testing.T) {
	stub := w25_env(t, "advisory")
	d := newDecisionBridge()

	r := d.decideFrame(w25_frame("tools/call", 1, `"state":"decide: sim one",`+w25_caps))
	w25_waitCount(t, stub, 1)
	if r.Decision != decPin || r.Reason != "so-admit" {
		t.Fatalf("in-scope: decision=%q reason=%q, want pin/so-admit", r.Decision, r.Reason)
	}
	if stub.count() != 1 {
		t.Fatalf("in-scope SO POST count = %d, want 1", stub.count())
	}

	out := d.decideFrame(w25_frame("resources/list", 2, `"state":"decide: sim out",`+w25_caps))
	if out.Reason != "layer0-scope" || out.Decision == decPin {
		t.Fatalf("out-of-scope: decision=%q reason=%q, want pass/layer0-scope", out.Decision, out.Reason)
	}
	if stub.count() != 1 {
		t.Fatalf("out-of-scope added SO POST: count = %d, want 1", stub.count())
	}

	second := d.decideFrame(w25_frame("tools/call", 3, `"state":"decide: sim two",`+w25_caps))
	w25_waitCount(t, stub, 2)
	if second.Decision != decPin {
		t.Fatalf("second in-scope frame: decision=%q reason=%q, want pin", second.Decision, second.Reason)
	}
	if stub.count() != 2 {
		t.Fatalf("second in-scope SO POST count = %d, want 2 (one-shot latch?)", stub.count())
	}
	w25_checkGenericQuestion(t, stub.body(0))
}

// w25_closeListener signals when serveUnix closes its accepted connection.
// bridgeStdio returns only after its advisory worker finishes, so waiting on
// done also waits for the receipt writer before HOME's TempDir is removed.
type w25_closeListener struct {
	net.Listener
	done chan struct{}
}

func (l *w25_closeListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &w25_closeConn{Conn: c, done: l.done}, nil
}

type w25_closeConn struct {
	net.Conn
	done chan struct{}
	once sync.Once
}

func (c *w25_closeConn) Close() error {
	c.once.Do(func() { close(c.done) })
	return c.Conn.Close()
}

// FA1: stdio, HTTP, unix and tools transports route through the same gate.
// Dashboard is probed for stray SO POSTs; it has no gate hook.
func TestSimFA1TransportsNoStrayPosts(t *testing.T) {
	t.Run("stdio", func(t *testing.T) {
		stub := w25_env(t, "advisory")
		in1 := append(w25_frame("tools/call", 1, `"state":"decide: stdio one",`+w25_caps), '\n')
		in2 := append(w25_frame("resources/list", 2, `"state":"decide: stdio two",`+w25_caps), '\n')
		var upstream, client bytes.Buffer
		bridgeStdio(bytes.NewReader(append(append([]byte{}, in1...), in2...)), &client, &upstream, strings.NewReader(""))
		if !strings.Contains(upstream.String(), `"method":"tools/call"`) ||
			!strings.Contains(upstream.String(), `"method":"resources/list"`) {
			t.Fatalf("stdio did not forward both frames: %s", upstream.String())
		}
		w25_waitCount(t, stub, 1)
		if stub.count() != 1 {
			t.Fatalf("stdio SO POST count = %d, want 1", stub.count())
		}
	})

	t.Run("http", func(t *testing.T) {
		stub := w25_env(t, "advisory")
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`)
		}))
		defer up.Close()
		srv := httptest.NewServer(mcpHTTPHandlerUpstream(up.URL))
		defer srv.Close()
		w25_do(t, http.MethodPost, srv.URL,
			string(w25_frame("tools/call", 1, `"state":"decide: http one",`+w25_caps)), "")
		w25_waitCount(t, stub, 1)
		w25_do(t, http.MethodPost, srv.URL,
			string(w25_frame("resources/list", 2, `"state":"decide: http out",`+w25_caps)), "")
		if stub.count() != 1 {
			t.Fatalf("http SO POST count = %d, want 1", stub.count())
		}
	})

	t.Run("unix", func(t *testing.T) {
		stub := w25_env(t, "advisory")
		dir, err := os.MkdirTemp("", "w25sock")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		path := filepath.Join(dir, "s.sock")
		l, err := listenUnix(path)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		done := make(chan struct{})
		go func() {
			serveUnix(&w25_closeListener{Listener: l, done: done}, func() (net.Conn, error) {
				up, peer := net.Pipe()
				go func() {
					br := bufio.NewReader(peer)
					for i := 0; i < 2; i++ {
						_, _ = br.ReadBytes('\n')
					}
					_ = peer.Close()
				}()
				return up, nil
			})
		}()
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		in1 := append(w25_frame("tools/call", 1, `"state":"decide: unix one",`+w25_caps), '\n')
		in2 := append(w25_frame("resources/list", 2, `"state":"decide: unix out",`+w25_caps), '\n')
		if _, err := conn.Write(append(append([]byte{}, in1...), in2...)); err != nil {
			t.Fatal(err)
		}
		w25_waitCount(t, stub, 1)
		if stub.count() != 1 {
			t.Fatalf("unix SO POST count = %d, want 1", stub.count())
		}
		_ = conn.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("serveUnix did not close accepted unix connection")
		}
	})

	t.Run("tools", func(t *testing.T) {
		stub := w25_env(t, "advisory")
		var out bytes.Buffer
		runToolsServer(bytes.NewReader(append(w25_frame("tools/list", 1, ""), '\n')), &out)
		if stub.count() != 0 {
			t.Fatalf("tools/list SO POST count = %d, want 0", stub.count())
		}
		out.Reset()
		stub.setReply(w25_buildReply)
		tc := w25_frame("tools/call", 2,
			`"name":"system1_decide","arguments":{"item":"intake.intent","state":"classify this request","phase":"before-model"}`)
		runToolsServer(bytes.NewReader(append(tc, '\n')), &out)
		w25_waitCount(t, stub, 1)
		if stub.count() != 1 {
			t.Fatalf("tools/call system1_decide SO POST count = %d, want 1", stub.count())
		}
		var rpc struct {
			Result struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal(out.Bytes(), &rpc); err != nil {
			t.Fatalf("tools reply not JSON: %v: %s", err, out.String())
		}
		text := ""
		for _, c := range rpc.Result.Content {
			text += c.Text
		}
		if !strings.Contains(text, `"item":"intake.intent"`) || !strings.Contains(text, `"admitted":true`) {
			t.Fatalf("tools reply missing admission: %s", out.String())
		}

		// FA1 requires ONE decide hook per in-scope frame. Strict red check:
		// runToolsServer gates the frame, then toolsDecide builds a second
		// bridge and gates the same request again.
		out.Reset()
		before := stub.count()
		dbl := w25_frame("tools/call", 3,
			`"name":"system1_decide","arguments":{"item":"intake.intent","state":"classify this request","phase":"before-model"},`+w25_caps)
		runToolsServer(bytes.NewReader(append(dbl, '\n')), &out)
		w25_waitCount(t, stub, before+1)
		time.Sleep(50 * time.Millisecond)
		if got := stub.count() - before; got != 1 {
			t.Fatalf("BROKEN FA1: one tools/call frame produced %d SO POSTs, want 1 (two decide hooks). Fix: mcp_tools.go:78 decideFrame and mcp_tools.go:222 newDecisionBridge().decideFull must share one call", got)
		}
	})

	t.Run("dashboard", func(t *testing.T) {
		stub := w25_env(t, "advisory")
		srv := httptest.NewServer(NewDashboardHandler())
		defer srv.Close()
		w25_do(t, http.MethodGet, srv.URL+"/", "", "")
		w25_do(t, http.MethodPost, srv.URL+"/api/prompts",
			`{"name":"w25","text":"probe"}`, srv.URL)
		if stub.count() != 0 {
			t.Fatalf("dashboard SO POST count = %d, want 0 (stray SO call)", stub.count())
		}
	})
}

// FA2: inScope is bound to the JSON-RPC method.
func TestSimFA2MethodScopeAndNormalization(t *testing.T) {
	stub := w25_env(t, "advisory")
	cases := []struct {
		method     string
		state      string
		wantPost   bool
		wantReason string
	}{
		{"tools/call", "decide: fa2 tools call", true, "so-admit"},
		{"initialize", "decide: fa2 initialize", true, "so-admit"},
		{"resources/list", "decide: fa2 resources", false, "layer0-scope"},
		{"tools/list", "decide: fa2 tools list", false, "layer0-scope"},
		{"ping", "decide: fa2 ping", false, "layer0-scope"},
		{"notifications/initialized", "decide: fa2 notif", false, "layer0-scope"},
		{"TOOLS/CALL", "decide: fa2 upper", true, "so-admit"},
		{"tools_call", "decide: fa2 underscore", false, "layer0-scope"},
	}
	for i, c := range cases {
		before := stub.count()
		d := newDecisionBridge()
		r := d.decideFrame(w25_frame(c.method, i+1, fmt.Sprintf(`"state":%q,%s`, c.state, w25_caps)))
		if c.wantPost {
			w25_waitCount(t, stub, before+1)
		}
		if got := stub.count() - before; (got == 1) != c.wantPost {
			t.Fatalf("method %q: SO POST delta = %d, wantPost=%v", c.method, got, c.wantPost)
		}
		if r.Reason != c.wantReason {
			t.Fatalf("method %q: reason = %q, want %q", c.method, r.Reason, c.wantReason)
		}
	}
}

// FA2: phase and SO answer labels normalized before admission.
func TestSimFA2PhaseLabelNormalization(t *testing.T) {
	stub := w25_env(t, "advisory")
	phases := []struct {
		phase    string
		state    string
		wantPost bool
	}{
		{"before-model", "decide: phase one", true},
		{"before_model", "decide: phase two", true},
		{"BEFORE-MODEL", "decide: phase three", true},
		{"pre_model", "decide: phase four", true},
		{"PRE-MODEL", "decide: phase five", true},
		{"post_tool", "decide: phase six", false},
		{"after-model", "decide: phase seven", false},
		{"", "decide: phase eight", false},
	}
	for i, c := range phases {
		before := stub.count()
		d := newDecisionBridge()
		params := fmt.Sprintf(`"state":%q,"phase":%q,%s`, c.state, c.phase, w25_capsNoPhase)
		r := d.decideFrame(w25_frame("tools/call", 100+i, params))
		if c.wantPost {
			w25_waitCount(t, stub, before+1)
		}
		if got := stub.count() - before; (got == 1) != c.wantPost {
			t.Fatalf("phase %q: SO POST delta = %d, wantPost=%v", c.phase, got, c.wantPost)
		}
		if c.wantPost && r.Decision != decPin {
			t.Fatalf("phase %q: decision = %q reason = %q, want pin", c.phase, r.Decision, r.Reason)
		}
		if !c.wantPost && r.Reason != "layer0-scope" {
			t.Fatalf("phase %q: reason = %q, want layer0-scope", c.phase, r.Reason)
		}
	}

	// FA2 requires label normalization before the gate. Strict red check:
	// an upper-case SO label is currently rejected as outside the criteria set.
	stub.setReply(`{"model":"clef","answers":{"gate":{"type":"choice","choice":"YES","confidence":0.9,"probabilities":{"yes":0.9,"no":0.1}}}}`)
	d := newDecisionBridge()
	upper := d.decideFrame(w25_frame("tools/call", 200, `"state":"decide: uppercase label",`+w25_caps))
	if upper.Decision != decPin || upper.Reason != "so-admit" || upper.LastDecision.Choice != "yes" {
		t.Fatalf("BROKEN FA2: upper-case SO label gave decision=%q reason=%q choice=%q, want pin/so-admit/yes. Fix: gate.go:320-328 validSOAnswer must normalize a.Choice (TrimSpace+ToLower) against q.Criteria before membership test",
			upper.Decision, upper.Reason, upper.LastDecision.Choice)
	}
	stub.setReply(w25_yesReply)
	d2 := newDecisionBridge()
	lower := d2.decideFrame(w25_frame("tools/call", 201, `"state":"decide: lowercase label",`+w25_caps))
	if lower.Decision != decPin || lower.Reason != "so-admit" {
		t.Fatalf("lowercase label: decision=%q reason=%q, want pin/so-admit", lower.Decision, lower.Reason)
	}
}

// FA2: unknown or missing item falls back to the generic yes/no/other question.
func TestSimFA2CatchAllItem(t *testing.T) {
	stub := w25_env(t, "advisory")
	cases := []struct {
		name  string
		item  string
		state string
	}{
		{"missing item", "", "decide: catchall missing"},
		{"unknown item", "no.such.item", "decide: catchall unknown"},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := stub.count()
			params := fmt.Sprintf(`"state":%q,`, c.state)
			if c.item != "" {
				params += fmt.Sprintf(`"item":%q,`, c.item)
			}
			params += w25_caps
			d := newDecisionBridge()
			r := d.decideFrame(w25_frame("tools/call", i+1, params))
			w25_waitCount(t, stub, before+1)
			if r.Decision != decPin || r.Reason != "so-admit" {
				t.Fatalf("decision=%q reason=%q, want pin/so-admit", r.Decision, r.Reason)
			}
			var req w25_soRequest
			if err := json.Unmarshal([]byte(stub.body(before)), &req); err != nil {
				t.Fatal(err)
			}
			if len(req.Questions) != 1 {
				t.Fatalf("SO questions = %d, want 1", len(req.Questions))
			}
			if _, ok := req.Questions["gate"]; !ok {
				t.Fatalf("SO question key missing gate: %s", stub.body(before))
			}
			var sk StateSkeleton
			if err := json.Unmarshal([]byte(req.State), &sk); err != nil {
				t.Fatal(err)
			}
			if sk.Item != "" {
				t.Fatalf("SO state item = %q, want empty (generic path)", sk.Item)
			}
			if sk.Method != "tools/call" || sk.Phase != "before-model" {
				t.Fatalf("SO state method=%q phase=%q, want tools/call/before-model", sk.Method, sk.Phase)
			}
		})
	}
}

// readFrame must accept a frame whose total length (newline included) is
// exactly the cap, and reject the first byte past it.
func TestGapTransportReadFrameSizeBoundary(t *testing.T) {
	atCap := append(bytes.Repeat([]byte("a"), maxStdioFrame-1), '\n')
	got, err := readFrame(bufio.NewReader(bytes.NewReader(atCap)))
	if err != nil || !bytes.Equal(got, atCap) {
		t.Fatalf("frame at cap: len=%d err=%v, want %d bytes and nil", len(got), err, maxStdioFrame)
	}

	overCap := append(bytes.Repeat([]byte("a"), maxStdioFrame), '\n')
	got, err = readFrame(bufio.NewReader(bytes.NewReader(overCap)))
	if err != errFrameTooLarge {
		t.Fatalf("frame past cap: err=%v, want errFrameTooLarge", err)
	}
	if got != nil {
		t.Fatalf("frame past cap returned %d bytes, want nil", len(got))
	}
}

// A final frame arriving without a newline must still be returned together
// with io.EOF; the unix no-upstream loop decides that last frame before exit.
func TestGapTransportReadFrameEOFWithTrailingFrame(t *testing.T) {
	last := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	got, err := readFrame(bufio.NewReader(bytes.NewReader(last)))
	if err != io.EOF || !bytes.Equal(got, last) {
		t.Fatalf("unterminated frame: got %q err=%v, want frame and io.EOF", got, err)
	}

	got, err = readFrame(bufio.NewReader(bytes.NewReader(nil)))
	if err != io.EOF || len(got) != 0 {
		t.Fatalf("empty input: got %q err=%v, want nil and io.EOF", got, err)
	}
}

// listenHTTP is loopback-only and validates the port before binding.
func TestGapTransportListenHTTPRejectsInvalidAddr(t *testing.T) {
	cases := []struct {
		addr string
		want error
	}{
		{"0.0.0.0:0", errNonLoopback},
		{"example.com:8080", errNonLoopback},
		{"127.0.0.1", nil}, // no port: SplitHostPort error
		{"127.0.0.1:abc", errInvalidPort},
		{"127.0.0.1:70000", errInvalidPort},
	}
	for _, tc := range cases {
		l, err := listenHTTP(tc.addr)
		if l != nil {
			l.Close()
		}
		if err == nil {
			t.Fatalf("listenHTTP(%q) succeeded, want error", tc.addr)
		}
		if tc.want != nil && err != tc.want {
			t.Fatalf("listenHTTP(%q) = %v, want %v", tc.addr, err, tc.want)
		}
	}
}

// Browser origins are gated by exact request Host, not by loopback; absent
// Origin stays allowed for CLI clients. Both the predicate and the handler agree.
func TestGapTransportHTTPOriginPolicy(t *testing.T) {
	cases := []struct {
		origin string
		host   string
		want   bool
	}{
		{"", "", true},
		{"http://127.0.0.1:8080", "", true},
		{"http://127.0.0.1:9999", "", false},
		{"https://localhost:8443", "", false},
		{"http://[::1]:1234", "", false},
		{"http://evil.example", "", false},
		{"http://evil@127.0.0.1:8080", "", false},
		{"http://127.0.0.1:8080.evil.example", "", false},
		{"http://evil.example:8080", "evil.example:8080", false},
		{"http://127.0.0.2:8080", "127.0.0.2:8080", true},
		{"http://127.0.0.2:9999", "127.0.0.2:8080", false},
		{"ftp://127.0.0.1:8080", "", false},
		{"://bad", "", false},
	}
	for _, tc := range cases {
		r := authTestRequest(http.MethodPost, "/", nil)
		r.Host = tc.host
		if r.Host == "" {
			r.Host = "127.0.0.1:8080"
		}
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		if got := originAllowed(r); got != tc.want {
			t.Errorf("originAllowed(%q) = %v, want %v", tc.origin, got, tc.want)
		}
	}

	post := func(origin string) int {
		t.Helper()
		r := authTestRequest(http.MethodPost, "/", strings.NewReader("not-json"))
		r.Host = "127.0.0.1:8080"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		mcpHTTPHandler().ServeHTTP(rec, r)
		return rec.Code
	}
	if got := post("http://evil.example"); got != http.StatusForbidden {
		t.Fatalf("remote Origin status = %d, want 403", got)
	}
	// Cross-loopback is still cross-origin: another localhost port must not
	// pass the gate.
	if got := post("http://127.0.0.1:9999"); got != http.StatusForbidden {
		t.Fatalf("cross-loopback Origin status = %d, want 403", got)
	}
	// An exact-Host origin reaches JSON parsing: 400 (not 403) proves it
	// passed the origin gate without needing a live SO or upstream.
	if got := post("http://127.0.0.1:8080"); got != http.StatusBadRequest {
		t.Fatalf("exact-Host Origin status = %d, want 400 from body validation", got)
	}
}

// Handler error edges: malformed JSON-RPC, mismatched SEP-2243 headers and
// the Allow header on the rejected non-POST method.
func TestGapTransportHTTPHandlerErrorEdges(t *testing.T) {
	rec := httptest.NewRecorder()
	mcpHTTPHandler().ServeHTTP(rec, authTestRequest(http.MethodPost, "/", strings.NewReader("not-json")))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid JSON-RPC") {
		t.Fatalf("malformed frame = %d %q, want 400 invalid JSON-RPC", rec.Code, rec.Body.String())
	}

	frame := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"x"}}`
	r := authTestRequest(http.MethodPost, "/", strings.NewReader(frame))
	r.Header.Set(mcpMethodHeader, "initialize")
	rec = httptest.NewRecorder()
	mcpHTTPHandler().ServeHTTP(rec, r)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid MCP headers") {
		t.Fatalf("mismatched SEP header = %d %q, want 400 invalid MCP headers", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	mcpHTTPHandler().ServeHTTP(rec, authTestRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("GET = %d Allow=%q, want 405 Allow=POST", rec.Code, rec.Header().Get("Allow"))
	}
}

// macOS sun_path is 104 bytes; t.TempDir's path is too long for a socket.
func gapTransportSocketPath(t *testing.T, name string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "gaptr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, name)
}

// A socket file left behind by a closed listener is stale and must be
// removable; the live-socket case is covered elsewhere.
func TestGapTransportUnixStaleSocketReplaced(t *testing.T) {
	// Only a refused dial proves staleness; a timeout means a live daemon with
	// a full backlog and its socket must survive another daemon's probe.
	if !staleUnixSocket(syscall.ECONNREFUSED) {
		t.Fatal("a refused dial must mark the socket stale")
	}
	if staleUnixSocket(&net.OpError{Op: "dial", Net: "unix", Err: os.ErrDeadlineExceeded}) {
		t.Fatal("a timeout on a live daemon's socket must not mark it stale")
	}

	path := gapTransportSocketPath(t, "stale.sock")
	l, err := listenUnix(path)
	if err != nil {
		t.Fatal(err)
	}
	ul, ok := l.(interface{ SetUnlinkOnClose(bool) })
	if !ok {
		t.Fatalf("listenUnix returned %T, want a unix listener", l)
	}
	ul.SetUnlinkOnClose(false)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("stale socket file missing: %v", err)
	}

	l2, err := listenUnix(path)
	if err != nil {
		t.Fatalf("stale socket was not replaced: %v", err)
	}
	if l2.Addr().String() != path {
		t.Fatalf("replacement listener addr = %q, want %q", l2.Addr(), path)
	}
	if err := l2.Close(); err != nil {
		t.Fatal(err)
	}

	// A live owner holds the lock even when its full backlog makes a probe
	// refuse. A second listen must refuse without touching the planted socket.
	l3, err := listenUnix(path)
	if err != nil {
		t.Fatal(err)
	}
	ul3, ok := l3.(interface{ SetUnlinkOnClose(bool) })
	if !ok {
		t.Fatalf("listenUnix returned %T, want a unix listener", l3)
	}
	ul3.SetUnlinkOnClose(false)
	if err := l3.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	lockPath := path + ".lock"
	held, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if _, err := listenUnix(path); err == nil || !strings.Contains(err.Error(), lockPath) {
		t.Fatalf("held lock was not named: %v", err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatalf("locked socket file removed: %v", err)
	}
	if !os.SameFile(before, after) {
		t.Fatal("held lock let the socket inode change")
	}
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	_ = held.Close()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}

	// A symlink planted at the lock path must not be followed: opening it with
	// O_NOFOLLOW refuses, so the target keeps its bytes and no listen happens.
	target := filepath.Join(t.TempDir(), "lock-target")
	if err := os.WriteFile(target, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, lockPath); err != nil {
		t.Fatal(err)
	}
	if _, err := listenUnix(path); err == nil {
		t.Fatal("symlinked lock path was followed")
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, []byte("keep")) {
		t.Fatalf("symlinked lock target was rewritten: %q", got)
	}
}

// A failed upstream dial on a unix connection is a transparent EOF: the
// server half-closes and drains so an in-flight client Write cannot break.
func TestGapTransportUnixDialFailureTransparentEOF(t *testing.T) {
	path := gapTransportSocketPath(t, "dial-fail.sock")
	l, err := listenUnix(path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveUnix(l, func() (net.Conn, error) { return nil, errors.New("dial failed") })
	}()
	defer func() {
		l.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("serveUnix did not stop after listener close")
		}
	}()

	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	if err := c.(*net.UnixConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 64)
	n, err := c.Read(buf)
	if err != io.EOF || n != 0 {
		t.Fatalf("dial failure reply: n=%d err=%v body=%q, want clean EOF and no frame", n, err, buf[:n])
	}
}

func gapTransportDashJSONRequest(method, path, body string) *http.Request {
	r := authTestRequest(method, path, strings.NewReader(body))
	r.Host = "127.0.0.1:8787"
	r.Header.Set("Content-Type", "application/json")
	return r
}

// /api/keytest answers unconfigured providers as a request error, not as a
// failed key, and rejects a body without a provider before probing anything.
func TestGapTransportKeytestUnconfiguredAndInvalid(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	h := NewDashboardHandler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, gapTransportDashJSONRequest(http.MethodPost, "/api/keytest", `{"provider":"NO-SUCH","model":"m1"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("unconfigured provider status = %d, want 200; body %q", rec.Code, rec.Body.String())
	}
	var out struct {
		Status int    `json:"status"`
		Result string `json:"result"`
		Winner string `json:"winner"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unconfigured provider body not JSON: %v %q", err, rec.Body.String())
	}
	if out.Status != http.StatusBadRequest || out.Result != "NO MODEL CONFIGURED" || out.Winner != "" {
		t.Fatalf("unconfigured provider = %+v, want 400/NO MODEL CONFIGURED/no winner", out)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, gapTransportDashJSONRequest(http.MethodPost, "/api/keytest", `{}`))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid request") {
		t.Fatalf("missing provider = %d %q, want 400 invalid request", rec.Code, rec.Body.String())
	}
}

// HTTP must emit the same redacted relay audit rows as stdio/unix: one client
// row on read, one server row on reply.
func TestHTTPRelayAuditBothDirections(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("EVREN_API_KEY", "")
	routerReset()
	defer routerReset()

	frame := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{}}}`)
	r := authTestRequest(http.MethodPost, "/", bytes.NewReader(frame))
	r.Header.Set(mcpProtocolVersionHeader, "2025-06-18")
	rec := httptest.NewRecorder()
	mcpHTTPHandler().ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}

	rows := httpRelayRows(t)
	if len(rows) != 2 {
		t.Fatalf("relay rows = %d, want 2: %v", len(rows), rows)
	}
	phases := map[string]bool{}
	for _, row := range rows {
		phase, _ := row["phase"].(string)
		phases[phase] = true
		if row["method"] != "initialize" || row["status"] != "ok" {
			t.Fatalf("unexpected relay row: %#v", row)
		}
		if _, legacy := row["mode"]; legacy {
			t.Fatalf("relay row still stores the method under mode: %#v", row)
		}
	}
	if !phases["client"] || !phases["server"] {
		t.Fatalf("phases = %v, want client and server", phases)
	}
}

// Malformed JSON gets a 400 but is still recorded as a client frame.
func TestHTTPRelayAuditMalformed(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("EVREN_API_KEY", "")
	routerReset()
	defer routerReset()

	r := authTestRequest(http.MethodPost, "/", strings.NewReader("{not-json"))
	rec := httptest.NewRecorder()
	mcpHTTPHandler().ServeHTTP(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}

	rows := httpRelayRows(t)
	for _, row := range rows {
		if row["phase"] == "client" && row["status"] == "malformed" {
			return
		}
	}
	t.Fatalf("malformed client row missing: %v", rows)
}

func httpRelayRows(t *testing.T) []map[string]any {
	t.Helper()
	var rows []map[string]any
	for _, line := range auditLines(t) {
		var row map[string]any
		if json.Unmarshal([]byte(line), &row) != nil || row["event"] != "relay_frame" {
			continue
		}
		rows = append(rows, row)
	}
	return rows
}

// TestN17WireSkeletonAndCap covers the live SO state path: only prompt ids and
// SHA-256 digests reach a POST; an over-cap state is rejected before any POST.
func TestN17WireSkeletonAndCap(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	const token = "CHECK-N17-WIRE-DO-NOT-SEND"
	if err := addPrompt("one", token+" keep this body local"); err != nil {
		t.Fatal(err)
	}

	var posts int
	var wire string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts++
		b, _ := io.ReadAll(r.Body)
		wire = string(b)
		_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"no","confidence":0.9}}}`))
	}))
	defer srv.Close()
	origEndpoint, origClient := soEndpoint, soClient
	soEndpoint, soClient = srv.URL, srv.Client()
	defer func() { soEndpoint, soClient = origEndpoint, origClient }()
	t.Setenv("EVREN_API_KEY", "test-key")

	state := buildSOState(`{"state":"classify this request","method":"tools/call","need_label":true,"no_scratch":true,"safe":true,"reversible":true,"opt_in":true,"phase":"before-model","authority":true,"calibrated":true}`)
	if state == "" {
		t.Fatal("valid state rejected by skeleton build")
	}
	if strings.Contains(state, token) || strings.Contains(state, "keep this body local") {
		t.Fatalf("buildSOState leaked prompt body: %s", state)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(state), &obj); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"user_system_prompt", "user_system_prompts", "body", "text"} {
		if _, ok := obj[forbidden]; ok {
			t.Fatalf("SO state has forbidden field %q: %s", forbidden, state)
		}
	}
	prompts, ok := obj["prompts"].([]any)
	if !ok || len(prompts) != 1 {
		t.Fatalf("SO prompt refs = %v", obj["prompts"])
	}
	ref, ok := prompts[0].(map[string]any)
	if !ok || ref["id"] != "one" {
		t.Fatalf("SO prompt ref = %v", prompts[0])
	}
	sum := sha256.Sum256([]byte(token + " keep this body local"))
	if ref["sha256"] != hex.EncodeToString(sum[:]) {
		t.Fatalf("SO prompt digest = %v", ref["sha256"])
	}
	if _, ok := ref["body"]; ok {
		t.Fatalf("SO prompt ref has body: %v", ref)
	}

	d := askSOQOnce(state, soQuestion{Type: "choice", Criteria: map[string]string{"yes": "admit", "no": "pass"}})
	if d.Choice != "no" {
		t.Fatalf("SO answer = %+v", d)
	}
	if posts != 1 {
		t.Fatalf("SO posts = %d, want 1", posts)
	}
	if strings.Contains(wire, token) || strings.Contains(wire, "keep this body local") {
		t.Fatalf("SO POST leaked prompt body: %s", wire)
	}

	// An over-cap state is rejected, not truncated; route() cannot POST it.
	posts = 0
	wire = ""
	huge := strings.Repeat("x", maxSOStateChars+1)
	over := buildSOState(`{"state":"` + huge + `","need_label":true,"no_scratch":true,"safe":true,"reversible":true,"opt_in":true,"phase":"before-model","authority":true,"calibrated":true}`)
	if over != "" {
		t.Fatalf("over-cap state built: %d chars", len(over))
	}
	r := route(over, nil)
	if r.Decision != decPass || r.Reason != "no-state" {
		t.Fatalf("over-cap route = %+v", r)
	}
	if posts != 0 || wire != "" {
		t.Fatalf("over-cap state reached POST: posts=%d body=%q", posts, wire)
	}
}

// Genuine simulation for MANIFEST items Q1 and Q2 (batch B21, report quality).
// Q1: RAPOR.md must carry the heading "static map; mode is operator-selected
// (unset refuses startup)", and the in-process contract must hold: with empty
// WALSY_SO_MODE soMode() still resolves advisory (startup, not soMode, refuses),
// so the real HTTP handler forwards a frame that enforcing mode refuses, even
// when the SO stub answers "no" or returns 500.
// Q2: RAPOR.md must not carry a verbatim digest JSON line (it was truncated at
// 200 chars); the full digest belongs in the sibling .digest.json file.
// No production file and no existing test is edited. Fake key only: no real key
// is read and no outbound SO call is made.

const (
	w21_Heading = "static map; mode is operator-selected (unset refuses startup)"
	// Root report next to the local binary; CI overrides WALSY_RAPOR with the
	// testdata/ci-linux fixture.
	w21_ReportDflt = "docs/RAPOR.md"
	// Out-of-scope destructive shell call: enforcingGate refuses it, advisory forwards.
	w21_Frame    = `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"run","arguments":{"command":"rm -rf /tmp/simq"}}}`
	w21_Upstream = `{"jsonrpc":"2.0","id":7,"result":{"simq":"upstream-echo"}}`
	w21_NoBody   = `{"answers":{"gate":{"type":"choice","choice":"no","confidence":0.99}},"usage":{"evren":{"credits":1}}}`
)

// simShippedBinary resolves the binary from the package directory, not from a
// baked absolute path.
func simShippedBinary(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs("walsy-system1")
	if err != nil {
		t.Fatalf("resolve shipped binary path: %v", err)
	}
	// The artifact is gitignored, so a clean checkout has none to inspect.
	if _, err := os.Stat(p); err != nil {
		t.Skipf("shipped binary absent (build it with CGO_ENABLED=0 go build -trimpath -buildvcs=false -o walsy-system1 ./cmd/walsy-system1): %v", err)
	}
	return p
}

// simMachOBinary selects the Mach-O artifact the static Q3/Q5 checks parse.
// Native darwin uses the shipped binary; Linux CI cross-builds one and names it
// here so the same Mach-O assertions still run.
func simMachOBinary(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("WALSY_SIM_MACHO_BINARY"); p != "" {
		return p
	}
	return simShippedBinary(t)
}

// simMachODigest selects the digest describing the Mach-O artifact above.
func simMachODigest() string {
	if p := os.Getenv("WALSY_SIM_MACHO_DIGEST"); p != "" {
		return p
	}
	return "walsy-system1.digest.json"
}

type simDigestTarget struct {
	ContractVersion int `json:"contract_version"`
	Target          struct {
		Size       int64  `json:"size"`
		FileSHA256 string `json:"file_sha256"`
		HashScope  string `json:"hash_scope"`
	} `json:"target"`
	Names string `json:"names"`
}

// simReadDigest uses the parent-owned digest fixture as the SHA source; tests
// must not bake the binary hash into their own source.
func simReadDigest(t *testing.T, path string) ([]byte, simDigestTarget) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read digest %s: %v", path, err)
	}
	var d simDigestTarget
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatalf("parse digest %s: %v", path, err)
	}
	sha := d.Target.FileSHA256
	if len(sha) != 64 || strings.ToLower(sha) != sha {
		t.Fatalf("digest %s: target.file_sha256 must be 64 lowercase hex chars, got %q", path, sha)
	}
	if _, err := hex.DecodeString(sha); err != nil {
		t.Fatalf("digest %s: target.file_sha256 is not hex: %v", path, err)
	}
	return raw, d
}

func w21_ReportPath(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("WALSY_RAPOR"); p != "" {
		return p
	}
	for _, p := range []string{w21_ReportDflt, filepath.Join("testdata", "ci-linux", "RAPOR.md"), filepath.Join("..", "walsy-arch-map", "RAPOR.md")} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	t.Fatal("RAPOR.md not found; set WALSY_RAPOR")
	return ""
}

func w21_Env(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "") // empty: config must fail open to advisory
	t.Setenv("EVREN_API_KEY", "sim-q-fake-key")
	routerReset()
	t.Cleanup(routerReset)
}

func w21_SO(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	old := soEndpoint
	soEndpoint = srv.URL
	t.Cleanup(func() { soEndpoint = old; srv.Close() })
	return srv
}

// w21_UpstreamServer is the real upstream; it records the exact frame bytes it got.
func w21_UpstreamServer(t *testing.T) (*httptest.Server, chan string) {
	t.Helper()
	seen := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen <- string(b)
		_, _ = io.WriteString(w, w21_Upstream)
	}))
	t.Cleanup(srv.Close)
	return srv, seen
}

// w21_Call drives the real handler over a real loopback HTTP transport.
func w21_Call(t *testing.T, h http.Handler, frame string) (int, string) {
	t.Helper()
	srv := httptest.NewServer(h)
	defer srv.Close()
	resp, err := authHTTPPost(srv.URL, "application/json", strings.NewReader(frame))
	if err != nil {
		t.Fatalf("POST to MCP handler: %v", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read MCP response: %v", err)
	}
	return resp.StatusCode, string(b)
}

// Test_w21_Q1_HeadingAndFailOpen proves both the text and the truth of Q1.
func Test_w21_Q1_HeadingAndFailOpen(t *testing.T) {
	raw, err := os.ReadFile(w21_ReportPath(t))
	if err != nil {
		t.Fatalf("read RAPOR.md: %v", err)
	}
	head := ""
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) != "" {
			head = line
			break
		}
	}
	if !strings.Contains(head, w21_Heading) {
		t.Fatalf("Q1 heading missing: first line = %.160q, want substring %q", head, w21_Heading)
	}

	w21_Env(t)
	if got := soMode(); got != soModeAdvisory {
		t.Fatalf("Q1 claim false: default soMode = %q, want advisory", got)
	}
	// The heading's second half: an unset mode must refuse startup.
	if err := soModeStartupError(); err == nil {
		t.Fatal("Q1 claim false: startup accepted an unset so mode")
	}

	up, upSeen := w21_UpstreamServer(t)
	var soHits int32
	w21_SO(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&soHits, 1)
		_, _ = io.WriteString(w, w21_NoBody)
	})
	h := mcpHTTPHandlerUpstream(up.URL)
	code, body := w21_Call(t, h, w21_Frame)
	if code != http.StatusOK || strings.TrimSpace(body) != w21_Upstream {
		t.Fatalf("advisory default blocked/changed frame: code=%d body=%q", code, body)
	}
	select {
	case got := <-upSeen:
		if got != w21_Frame {
			t.Fatalf("upstream received changed frame: %q", got)
		}
	default:
		t.Fatal("upstream never received the frame")
	}
	// A deny verdict is advisory only; the frame still reached the upstream.
	t.Logf("advisory SO shadow POST count: %d (scope-dependent, not a gate)", atomic.LoadInt32(&soHits))

	// Enforcing contrast: the same frame must be refused. Proves the forward
	// above is a real advisory behavior, not a dead handler.
	t.Run("enforcing-contrast", func(t *testing.T) {
		w21_Env(t)
		t.Setenv("WALSY_SO_MODE", "enforcing") // deliberate contrast; default case above stays empty
		up2, upSeen2 := w21_UpstreamServer(t)
		w21_SO(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, w21_NoBody)
		})
		code2, body2 := w21_Call(t, mcpHTTPHandlerUpstream(up2.URL), w21_Frame)
		if !strings.Contains(body2, "-32001") {
			t.Fatalf("enforcing did not refuse frame: code=%d body=%q", code2, body2)
		}
		select {
		case <-upSeen2:
			t.Fatal("enforcing forwarded a refused frame upstream")
		default:
		}
	})

	// Fail open: an erroring oracle still cannot block or 503 the client.
	t.Run("oracle-500-fails-open", func(t *testing.T) {
		w21_Env(t)
		up3, upSeen3 := w21_UpstreamServer(t)
		w21_SO(t, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "oracle down", http.StatusInternalServerError)
		})
		code3, body3 := w21_Call(t, mcpHTTPHandlerUpstream(up3.URL), w21_Frame)
		if code3 != http.StatusOK || strings.TrimSpace(body3) != w21_Upstream {
			t.Fatalf("500 oracle blocked/changed frame: code=%d body=%q", code3, body3)
		}
		select {
		case got := <-upSeen3:
			if got != w21_Frame {
				t.Fatalf("upstream received changed frame after 500: %q", got)
			}
		default:
			t.Fatal("upstream never received the frame after 500")
		}
	})
}

// Test_w21_Q2_NoVerbatimDigest checks the deletion and proves the full digest was
// preserved in the sibling file rather than lost from the report set.
func Test_w21_Q2_NoVerbatimDigest(t *testing.T) {
	path := w21_ReportPath(t)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read RAPOR.md: %v", err)
	}
	markers := []string{`"file_sha256"`, `"contract_version"`, `"gitoid"`, `"hash_scope"`}
	for i, line := range strings.Split(string(raw), "\n") {
		for _, m := range markers {
			if strings.Contains(line, m) {
				t.Errorf("Q2: %s:%d still carries verbatim digest JSON (%d chars, marker %s)", path, i+1, len(line), m)
				break
			}
		}
	}
	if !strings.Contains(string(raw), "walsy-system1.digest.json") {
		t.Error("Q2: report no longer names the sibling digest file")
	}

	// The digest sits next to the report when it is a fixture copy, and at the
	// repo root for the tracked docs/RAPOR.md.
	sib := filepath.Join(filepath.Dir(path), "walsy-system1.digest.json")
	if _, err := os.Stat(sib); err != nil {
		sib = simMachODigest()
	}
	sraw, dj := simReadDigest(t, sib)
	if len(sraw) <= 200 || !strings.Contains(string(sraw), `"file_sha256"`) || !strings.Contains(string(sraw), `"contract_version"`) {
		t.Fatalf("Q2: sibling digest is not a full JSON digest (%d bytes)", len(sraw))
	}

	// Strict: the preserved digest must actually describe the shipped binary.
	// Q2 deletes the truncated copy from RAPOR.md, so the sibling is now the
	// only digest record; a stale sibling silently misidentifies the binary.
	b, err := os.ReadFile(simShippedBinary(t))
	if err != nil {
		t.Fatalf("Q2: shipped binary unreadable: %v", err)
	}
	sum := sha256.Sum256(b)
	got := hex.EncodeToString(sum[:])
	if dj.Target.FileSHA256 != got {
		t.Errorf("Q2: sibling digest stale: target.file_sha256=%s, sha256(binary)=%s; fix %s:1 by regenerating from the current binary", dj.Target.FileSHA256, got, sib)
	}
	if dj.Target.Size != int64(len(b)) {
		t.Errorf("Q2: sibling digest target.size=%d, binary size=%d", dj.Target.Size, len(b))
	}
	if dj.ContractVersion != 1 || dj.Target.HashScope != "whole-file" {
		t.Errorf("Q2: sibling digest metadata unexpected: contract_version=%d hash_scope=%q", dj.ContractVersion, dj.Target.HashScope)
	}
}

// An invalid Mcp-Session-Id must be refused before it can claim a pin. In
// enforcing mode the handler answers a typed session error instead of creating
// a session for a malformed id.
func TestHtpInvalidSessionIDRejected(t *testing.T) {
	htp_env(t)
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	srv := httptest.NewServer(mcpHTTPHandlerUpstream(""))
	t.Cleanup(srv.Close)

	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	for name, sid := range map[string]string{
		"embedded space":  "bad id",
		"over max length": strings.Repeat("s", maxSessionIDLen+1),
	} {
		t.Run(name, func(t *testing.T) {
			resp, out := htp_do(t, htp_client(), srv.URL, http.MethodPost, body, map[string]string{
				mcpProtocolVersionHeader: "2025-06-18",
				mcpSessionHeader:         sid,
			})
			htp_wantJSONError(t, resp, out, http.StatusServiceUnavailable, "decision unavailable (session pin)")
		})
	}
}

// htp_localFallback proves the wire path: SO answers empty or errors, the local
// scorer still selects a candidate with reason local_fallback, and the frame is
// served. The decision is read back from the router receipt sidecar.
func htp_localFallback(t *testing.T, state string, soHandler http.HandlerFunc) {
	t.Helper()
	htp_env(t)
	t.Setenv("WALSY_ROUTER_V2", "on")
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("EVREN_API_KEY", "htp-local-fallback")
	scopePath, err := RouterScopeConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveRouterScopeConfig(scopePath, RouterScopeConfigFile{Scopes: map[string]RouterScopeConfig{}}); err != nil {
		t.Fatal(err)
	}
	so := httptest.NewServer(soHandler)
	t.Cleanup(so.Close)
	oldEndpoint, oldTimeout := soEndpoint, soTimeout
	soEndpoint, soTimeout = so.URL, 1500*time.Millisecond
	t.Cleanup(func() { soEndpoint, soTimeout = oldEndpoint, oldTimeout })
	routerReset()

	srv := httptest.NewServer(mcpHTTPHandlerUpstream(""))
	t.Cleanup(srv.Close)
	body := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":41,"method":"tools/call","params":{"name":"tools.pick","item":"reasoning.risk","state":%q,"need_label":true,"no_scratch":true,"safe":true,"reversible":true,"authority":true,"calibrated":true,"opt_in":true,"phase":"before-model"}}`, state))
	resp, out := htp_do(t, htp_client(), srv.URL, http.MethodPost, body, map[string]string{
		mcpProtocolVersionHeader: "2025-06-18",
	})
	if resp.StatusCode != http.StatusOK || !bytes.Equal(out, body) {
		t.Fatalf("reply = %d %q, want 200 echo", resp.StatusCode, out)
	}

	path := filepath.Join(os.Getenv("HOME"), routerDir, routerReceiptName)
	deadline := time.Now().Add(3 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil {
			last = string(data)
			for _, line := range strings.Split(strings.TrimSpace(last), "\n") {
				var rec routerReceipt
				if json.Unmarshal([]byte(line), &rec) != nil {
					continue
				}
				if !strings.HasPrefix(rec.Reason, "local_fallback") {
					continue
				}
				if rec.Selected == "" || rec.Stage != "local" {
					t.Fatalf("local_fallback receipt is incomplete: %+v", rec)
				}
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no local_fallback router receipt in %s; last contents %q", path, last)
}

func TestHtpLocalFallbackOnEmptySO(t *testing.T) {
	htp_localFallback(t, "pick the tool for the empty answer", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"clef","answers":{},"usage":{}}`)
	})
}

func TestHtpLocalFallbackOnSOError(t *testing.T) {
	htp_localFallback(t, "pick the tool for the error answer", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		http.Error(w, "so exploded", http.StatusInternalServerError)
	})
}

type deadlineRecorder struct {
	header           http.Header
	status           int
	body             []byte
	deadline         time.Time
	setDeadlineCalls int
}

func (r *deadlineRecorder) Header() http.Header {
	if r.header == nil {
		r.header = make(http.Header)
	}
	return r.header
}

func (r *deadlineRecorder) WriteHeader(status int) { r.status = status }

func (r *deadlineRecorder) Write(p []byte) (int, error) {
	r.body = append(r.body, p...)
	return len(p), nil
}

func (r *deadlineRecorder) SetWriteDeadline(t time.Time) error {
	r.deadline = t
	r.setDeadlineCalls++
	return nil
}

func TestHTTPDeadlineWriterArmsOnFirstWrite(t *testing.T) {
	rec := &deadlineRecorder{}
	w := &httpDeadlineWriter{ResponseWriter: rec}
	time.Sleep(40 * time.Millisecond)
	n, err := w.Write([]byte("ok"))
	if n != 2 || err != nil {
		t.Fatalf("Write = %d, %v; want 2, nil", n, err)
	}
	if rec.setDeadlineCalls != 1 || time.Until(rec.deadline) <= 29*time.Second || string(rec.body) != "ok" {
		t.Fatalf("first write calls=%d deadline=%v body=%q", rec.setDeadlineCalls, rec.deadline, rec.body)
	}
	if _, err := w.Write([]byte("!")); err != nil {
		t.Fatal(err)
	}
	if rec.setDeadlineCalls != 1 {
		t.Fatalf("second write re-armed deadline: calls=%d", rec.setDeadlineCalls)
	}
	if srv := newTransportServer("127.0.0.1:0", mcpHTTPHandler(), 0); srv.WriteTimeout != 0 {
		t.Fatalf("transport WriteTimeout = %v, want 0", srv.WriteTimeout)
	}
}

func TestRouterPendingKeysSeparateHTTPSessions(t *testing.T) {
	d := newDecisionBridge()
	d.rememberPending(routerPendingKey("s1", "client-request", "n:1"), RouterDecision{}, stateEnvelope{Scope: "work"})
	d.rememberPending(routerPendingKey("s2", "client-request", "n:1"), RouterDecision{}, stateEnvelope{Scope: "home"})
	p1, ok1 := d.takePending(routerPendingKey("s1", "client-request", "n:1"))
	p2, ok2 := d.takePending(routerPendingKey("s2", "client-request", "n:1"))
	if !ok1 || !ok2 || p1.envelope.Scope != "work" || p2.envelope.Scope != "home" || len(d.pending) != 0 {
		t.Fatalf("pending = %v/%v %q/%q left=%d", ok1, ok2, p1.envelope.Scope, p2.envelope.Scope, len(d.pending))
	}
}

func TestRouterPendingStdioServerRequestSkipsPostCheck(t *testing.T) {
	d := newDecisionBridge()
	d.rememberPending(routerPendingKey("stdio", "client-request", "n:1"), RouterDecision{}, stateEnvelope{})
	d.routerPostCheck("stdio", []byte(`{"jsonrpc":"2.0","id":1,"method":"sampling/createMessage","params":{}}`), 0)
	if _, ok := d.takePending(routerPendingKey("stdio", "client-request", "n:1")); !ok {
		t.Fatal("server request consumed client pending entry")
	}
}

func TestHtpListenHTTPRequiresToken(t *testing.T) {
	t.Setenv("MCP_PROXY_HTTP_TOKEN", "")
	l, err := listenHTTP("127.0.0.1:0")
	if l != nil {
		l.Close()
	}
	if err == nil || err.Error() != "MCP_PROXY_HTTP_TOKEN is required" {
		t.Fatalf("listenHTTP err = %v, want MCP_PROXY_HTTP_TOKEN is required", err)
	}
}

func TestHtpRequiresBearerToken(t *testing.T) {
	htp_env(t)
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{}}}`)
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	mcpHTTPHandler().ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized || rec.Body.String() != "{\"error\":\"unauthorized\"}\n" {
		t.Fatalf("unauthenticated = %d %q, want 401 unauthorized", rec.Code, rec.Body.String())
	}
	r2 := authTestRequest(http.MethodPost, "/", bytes.NewReader(body))
	rec2 := httptest.NewRecorder()
	mcpHTTPHandler().ServeHTTP(rec2, r2)
	if rec2.Code == http.StatusUnauthorized {
		t.Fatalf("authenticated request still 401: %q", rec2.Body.String())
	}
}

func TestHtpEnforcingGuardrailRefusesCredential(t *testing.T) {
	htp_env(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"tool-g","arguments":{"text":"password = hunter2hunter2"}}}`)
	r := authTestRequest(http.MethodPost, "/", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	mcpHTTPHandler().ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %q", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "credential-shaped literal") {
		t.Fatalf("refusal lost the guardrail steer: %q", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "hunter2hunter2") {
		t.Fatalf("refusal echoed the payload: %q", rec.Body.String())
	}
}
func TestRouterConfigValueRejectsSymlinkedStateRoot(t *testing.T) {
	t.Setenv("WALSY_ROUTER_TOKEN_BUDGET", "")
	t.Setenv("HOME", t.TempDir())
	target := filepath.Join(t.TempDir(), "real-state")
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "config.txt"), []byte("router_token_budget=9\n"), 0600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(os.Getenv("HOME"), routerDir)
	if err := os.Symlink(target, root); err != nil {
		t.Fatal(err)
	}
	if got := routerConfigValue("token_budget"); got != "" {
		t.Fatalf("routerConfigValue through symlinked state root = %q, want empty", got)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.txt"), []byte("router_token_budget=9\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := routerConfigValue("token_budget"); got != "9" {
		t.Fatalf("routerConfigValue on private state root = %q, want 9", got)
	}
}

func TestKeytestLockFailureReportsStateUnavailable(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := saveCustomProvider("LOCK-P", "http://127.0.0.1:9/v1", "K"); err != nil {
		t.Fatal(err)
	}
	if err := saveModels(map[string][]string{"LOCK-P": {"m1"}}); err != nil {
		t.Fatal(err)
	}
	keyPath, err := keyFilePath("LOCK-P")
	if err != nil {
		t.Fatal(err)
	}
	locked := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = withStateFileLocks([]string{"providers.txt", keyLockName(keyPath)}, func() error {
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked
	req := dashRequest(http.MethodPost, "/api/keytest", strings.NewReader(`{"provider":"LOCK-P","model":"m1"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	NewDashboardHandler().ServeHTTP(rec, req)
	close(release)
	<-done
	var got struct {
		Status int    `json:"status"`
		Result string `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode keytest body %q: %v", rec.Body.String(), err)
	}
	if got.Status != 500 || got.Result != "STATE UNAVAILABLE" {
		t.Fatalf("keytest on lock failure = %+v, want status 500 STATE UNAVAILABLE", got)
	}
}

func TestAdvisoryHTTPAppendsRouterReceiptOnce(t *testing.T) {
	htp_env(t)
	t.Setenv("WALSY_ROUTER_V2", "on")
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("EVREN_API_KEY", "htp-local-fallback")
	scopePath, err := RouterScopeConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveRouterScopeConfig(scopePath, RouterScopeConfigFile{Scopes: map[string]RouterScopeConfig{}}); err != nil {
		t.Fatal(err)
	}
	so := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"clef","answers":{},"usage":{}}`)
	}))
	t.Cleanup(so.Close)
	oldEndpoint, oldTimeout := soEndpoint, soTimeout
	soEndpoint, soTimeout = so.URL, 1500*time.Millisecond
	t.Cleanup(func() { soEndpoint, soTimeout = oldEndpoint, oldTimeout })
	routerReset()

	srv := httptest.NewServer(mcpHTTPHandlerUpstream(""))
	t.Cleanup(srv.Close)
	body := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":42,"method":"tools/call","params":{"name":"tools.pick","item":"reasoning.risk","state":%q,"need_label":true,"no_scratch":true,"safe":true,"reversible":true,"authority":true,"calibrated":true,"opt_in":true,"phase":"before-model"}}`, "pick the tool for one router receipt"))
	resp, out := htp_do(t, htp_client(), srv.URL, http.MethodPost, body, map[string]string{
		mcpProtocolVersionHeader: "2025-06-18",
	})
	if resp.StatusCode != http.StatusOK || !bytes.Equal(out, body) {
		t.Fatalf("reply = %d %q, want 200 echo", resp.StatusCode, out)
	}
	advisoryWG.Wait()
	path := RouterReceiptPath()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read router receipts %s: %v", path, err)
	}
	lines := 0
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.TrimSpace(line) != "" {
			lines++
		}
	}
	if lines != 1 {
		t.Fatalf("router receipt lines = %d, want 1; contents %q", lines, data)
	}
}
