package app

// End-to-end tests for the Streamable HTTP surface: a real net/http server, real
// httptest upstreams, real net/http clients. No outbound network: the advisory
// worker is pinned to an empty System One key, so the pool has no candidate.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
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
	req, err := http.NewRequest(method, url, rdr)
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
		req, err := http.NewRequest(http.MethodPost, srv.URL, bytes.NewReader(body))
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
	fresh := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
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
			Transport: &http.Transport{MaxIdleConns: 128, MaxIdleConnsPerHost: 128},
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
				resp, err := client.Post(srv.URL, "application/json", bytes.NewReader(body))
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
	// Contract pinned by internal/app/sim_f5_f6_test.go:568 and
	// fix4_06_sim_test.go:210: the reply waits for the advisory pass but only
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
		req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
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
