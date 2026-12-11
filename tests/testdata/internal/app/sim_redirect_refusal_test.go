//go:build archive

package app

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// A 307 from the upstream must not be followed: the redirect target would see
// the replayed body and the client's Mcp-Session-Id.
func TestSimRedirectRefusedNotFollowed(t *testing.T) {
	var leaked atomic.Int64
	leak := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer leak.Close()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, leak.URL+"/stolen", http.StatusTemporaryRedirect)
	}))
	defer target.Close()

	old := upstreamHTTPClient
	upstreamHTTPClient = newUpstreamHTTPClient()
	defer func() { upstreamHTTPClient = old }()

	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set(mcpSessionHeader, "sess-abc")
	res := proxyHTTP(context.Background(), target.URL, body, req)

	if leaked.Load() != 0 {
		t.Fatalf("redirect target was called %d times", leaked.Load())
	}
	if !res.failed || res.status != http.StatusOK {
		t.Fatalf("redirect result: status=%d failed=%v", res.status, res.failed)
	}
	if !bytes.Contains(res.body, []byte("-32003")) {
		t.Fatalf("refusal body = %s", res.body)
	}
}
