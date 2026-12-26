package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// HTTP POST JSON-RPC: body echoed verbatim, MCP-Protocol-Version round-trips,
// no SSE, 127.0.0.1:0 yields a real ephemeral port > 0.
func TestHTTPPostJSONRPC(t *testing.T) {
	l, err := listenHTTP("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	addr := l.Addr().String()
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	if !isLoopbackHost(host) {
		t.Fatalf("listen host %q not loopback", host)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 {
		t.Fatalf("ephemeral port = %q", portStr)
	}

	srv := &http.Server{Handler: mcpHTTPHandler()}
	go srv.Serve(l)
	defer srv.Close()

	frame := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"x"}}`)
	req, err := authHTTPNewRequest(http.MethodPost, "http://"+addr, bytes.NewReader(frame))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(mcpProtocolVersionHeader, "2025-06-18")
	resp, err := (&http.Client{Timeout: time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get(mcpProtocolVersionHeader); got != "2025-06-18" {
		t.Fatalf("protocol header = %q", got)
	}
	ct := resp.Header.Get("Content-Type")
	if strings.Contains(ct, "event-stream") {
		t.Fatalf("SSE leaked: %q", ct)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, frame) {
		t.Fatalf("body = %q, want verbatim %q", body, frame)
	}
	var rpc map[string]any
	if err := json.Unmarshal(body, &rpc); err != nil {
		t.Fatalf("not JSON-RPC: %v", err)
	}
}

func TestHTTPUpstreamProxy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("EVREN_API_KEY", "")
	routerReset()
	defer routerReset()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if !bytes.Contains(b, []byte(`"tools/call"`)) {
			t.Errorf("upstream got %q", b)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":3,"result":{"upstream":true}}`))
	}))
	defer up.Close()

	frame := []byte(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"x"}}`)
	rec := httptest.NewRecorder()
	mcpHTTPHandlerUpstream(up.URL).ServeHTTP(rec, authTestRequest(http.MethodPost, "/", bytes.NewReader(frame)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"upstream":true`)) {
		t.Fatalf("upstream body = %q", rec.Body.String())
	}
}

func TestHTTPSEP2243Mirror(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EVREN_API_KEY", "")
	routerReset()
	defer routerReset()
	frame := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"x"}}`)
	r := authTestRequest(http.MethodPost, "/", bytes.NewReader(frame))
	r.Header.Set(mcpMethodHeader, "tools/call")
	r.Header.Set(mcpNameHeader, "x")
	rec := httptest.NewRecorder()
	mcpHTTPHandler().ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if rec.Header().Get(mcpMethodHeader) != "tools/call" || rec.Header().Get(mcpNameHeader) != "x" {
		t.Fatalf("SEP headers not mirrored: %v", rec.Header())
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

// A body that cannot be read must answer 400, not fall through to an unwritten
// status (which net/http renders as a 200 with no frame).
func TestHTTPUnreadableBodyRejected(t *testing.T) {
	rec := httptest.NewRecorder()
	r := authTestRequest(http.MethodPost, "/", nil)
	r.Body = io.NopCloser(failingReader{})
	mcpHTTPHandler().ServeHTTP(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unreadable body: status = %d, want 400", rec.Code)
	}
}

func TestProxyHTTPFailureEchoesID(t *testing.T) {
	body := []byte(`{"jsonrpc":"2.0","id":42,"method":"tools/list"}`)
	r := authTestRequest(http.MethodPost, "/", bytes.NewReader(body))
	res := proxyHTTP(context.Background(), "http://127.0.0.1:1/mcp", body, r)
	if res.status != http.StatusOK {
		t.Fatalf("want 200, got %d", res.status)
	}
	var out struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(res.body, &out) != nil || string(out.ID) != "42" {
		t.Fatalf("failure must echo id 42, got %s", res.body)
	}
}

// requestID is what makes the failure body answer the caller's own id. Both
// JSON-RPC id shapes must survive verbatim; a body that cannot be read gets
// nothing echoed rather than a guessed id.
func TestRequestIDReadsFrameID(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"numeric id", `{"jsonrpc":"2.0","id":42,"method":"tools/list"}`, "42"},
		{"string id", `{"jsonrpc":"2.0","id":"abc-1","method":"tools/list"}`, `"abc-1"`},
		{"no id", `{"jsonrpc":"2.0","method":"tools/list"}`, ""},
		{"unparsable body", "not json", ""},
	}
	for _, c := range cases {
		if got := string(requestID([]byte(c.body))); got != c.want {
			t.Errorf("%s: requestID = %q, want %q", c.name, got, c.want)
		}
	}
}

// An upstream body exactly at the 8 MiB cap is complete: answer it verbatim.
func TestProxyHTTPExactCapUpstream(t *testing.T) {
	body := bytes.Repeat([]byte("x"), maxHTTPFrame)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	defer up.Close()

	reqBody := []byte(`{"jsonrpc":"2.0","id":11,"method":"tools/list"}`)
	r := authTestRequest(http.MethodPost, "/", bytes.NewReader(reqBody))
	res := proxyHTTP(context.Background(), up.URL, reqBody, r)
	if res.status != http.StatusOK {
		t.Fatalf("want 200, got %d", res.status)
	}
	if !bytes.Equal(res.body, body) {
		t.Fatalf("exact-cap reply = %d bytes, want %d verbatim", len(res.body), maxHTTPFrame)
	}
}

// An upstream body past the 8 MiB cap is truncated by LimitReader, so it must
// answer an error frame instead of returning the cut body as a complete reply.
func TestProxyHTTPOversizedUpstream(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), maxHTTPFrame+1))
	}))
	defer up.Close()

	body := []byte(`{"jsonrpc":"2.0","id":11,"method":"tools/list"}`)
	r := authTestRequest(http.MethodPost, "/", bytes.NewReader(body))
	res := proxyHTTP(context.Background(), up.URL, body, r)
	if res.status != http.StatusOK {
		t.Fatalf("want 200, got %d", res.status)
	}
	var out struct {
		ID    json.RawMessage `json:"id"`
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(res.body, &out) != nil {
		t.Fatalf("oversized reply is not JSON: %q", res.body)
	}
	if string(out.ID) != "11" || out.Error.Code != -32001 || out.Error.Message != "upstream response too large" {
		t.Fatalf("want id 11 with -32001 overflow error, got %s", res.body)
	}
}

func TestProxyHTTPMCPPolicyBlocksUnknownUpstream(t *testing.T) {
	var hits int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer up.Close()
	writeMCPPolicy(t, RouterPolicy{MCPServers: map[string]MCPPolicy{
		"github": {AllowedTools: []string{"read_file"}, AllowedHosts: []string{"api.github.com"}},
	}})
	body := []byte(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"github/read_file"}}`)
	res := proxyHTTP(context.Background(), up.URL, body, httptest.NewRequest(http.MethodPost, "/", nil))
	if !res.failed || !strings.Contains(string(res.body), "mcp_policy") {
		t.Fatalf("unknown upstream not refused: %+v", res)
	}
	if hits != 0 {
		t.Fatalf("upstream contacted %d times despite policy", hits)
	}
}

func TestProxyHTTPMCPAuthorizationOnlyForAllowedHost(t *testing.T) {
	var gotAuth string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer up.Close()
	u, _ := neturl.Parse(up.URL)
	writeMCPPolicy(t, RouterPolicy{MCPServers: map[string]MCPPolicy{
		"local": {AllowedTools: []string{"read_file"}, AllowedHosts: []string{u.Hostname()}, RequireAuth: true},
	}})
	body := []byte(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"local/read_file"}}`)
	r := authTestRequest(http.MethodPost, "/", nil)
	r.Header.Set("Authorization", "Bearer secret")
	res := proxyHTTP(context.Background(), up.URL, body, r)
	if res.failed {
		t.Fatalf("allowed upstream refused: %s", res.body)
	}
	if gotAuth != "Bearer secret" {
		t.Fatalf("authorization = %q, want forwarded to matching server", gotAuth)
	}
}

func TestProxyHTTPMCPPolicyRequiresAuthorization(t *testing.T) {
	var hits int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer up.Close()
	u, _ := neturl.Parse(up.URL)
	writeMCPPolicy(t, RouterPolicy{MCPServers: map[string]MCPPolicy{
		"local": {AllowedTools: []string{"read_file"}, AllowedHosts: []string{u.Hostname()}, RequireAuth: true},
	}})
	body := []byte(`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"local/read_file"}}`)
	res := proxyHTTP(context.Background(), up.URL, body, httptest.NewRequest(http.MethodPost, "/", nil))
	if !res.failed {
		t.Fatalf("missing authorization was not refused: %+v", res)
	}
	var out struct {
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Data    struct {
				Reason string `json:"reason"`
			} `json:"data"`
		} `json:"error"`
	}
	if err := json.Unmarshal(res.body, &out); err != nil {
		t.Fatalf("refusal is not JSON: %q", res.body)
	}
	if out.Error.Code != -32001 || out.Error.Data.Reason != "mcp_policy" || !strings.Contains(out.Error.Message, "auth_required") {
		t.Fatalf("want -32001 mcp_policy auth_required, got %s", res.body)
	}
	if hits != 0 {
		t.Fatalf("upstream contacted %d times despite missing authorization", hits)
	}
}

func TestHTTPMCPPolicyAuthCheckedBeforeSessionPin(t *testing.T) {
	t.Setenv("MCP_PROXY_HTTP_TOKEN", "secret")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("EVREN_API_KEY", "")
	routerReset()
	defer routerReset()
	var hits int
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer up.Close()
	u, _ := neturl.Parse(up.URL)
	writeMCPPolicy(t, RouterPolicy{MCPServers: map[string]MCPPolicy{
		"local": {AllowedTools: []string{"read_file"}, AllowedHosts: []string{u.Hostname()}, RequireAuth: true},
	}})
	h := mcpHTTPHandlerUpstream(up.URL)
	frame := []byte(`{"jsonrpc":"2.0","id":10,"method":"tools/list"}`)
	const sid = "auth-before-pin"
	post := func(auth string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(frame))
		r.Header.Set(mcpSessionHeader, sid)
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	if rec := post(""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing authorization: code %d body %q", rec.Code, rec.Body.String())
	}
	if hits != 0 {
		t.Fatalf("upstream contacted %d times despite missing authorization", hits)
	}
	del := httptest.NewRequest(http.MethodDelete, "/", nil)
	del.Header.Set(mcpSessionHeader, sid)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, del)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("refused request reserved a session pin: DELETE code = %d", rec.Code)
	}
	if rec := post("Bearer secret"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("authorized request: code %d body %q", rec.Code, rec.Body.String())
	}
	if hits != 1 {
		t.Fatalf("upstream hits = %d, want 1", hits)
	}
}

func TestHTTPDeleteEndsSession(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("EVREN_API_KEY", "")
	routerReset()
	defer routerReset()
	upstreamDeletes := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			if r.Header.Get(mcpSessionHeader) != "delete-me" {
				t.Errorf("upstream DELETE session = %q", r.Header.Get(mcpSessionHeader))
			}
			upstreamDeletes++
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer up.Close()
	h := mcpHTTPHandlerUpstream(up.URL)
	const sid = "delete-me"
	frame := []byte(`{"jsonrpc":"2.0","id":12,"method":"tools/list"}`)
	post := func() *httptest.ResponseRecorder {
		r := authTestRequest(http.MethodPost, "/", bytes.NewReader(frame))
		r.Header.Set(mcpSessionHeader, sid)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	if rec := post(); rec.Code != http.StatusOK {
		t.Fatalf("initial request: code %d body %q", rec.Code, rec.Body.String())
	}
	del := authTestRequest(http.MethodDelete, "/", nil)
	del.Header.Set(mcpSessionHeader, sid)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, del)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE: code %d body %q", rec.Code, rec.Body.String())
	}
	if upstreamDeletes != 1 {
		t.Fatalf("upstream DELETE hits = %d, want 1", upstreamDeletes)
	}
	if rec := post(); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "unknown session") {
		t.Fatalf("request after DELETE: code %d body %q", rec.Code, rec.Body.String())
	}
}
