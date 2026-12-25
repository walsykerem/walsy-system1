package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestWiringSOFailurePassthrough proves an SO outage never changes the stream.
func TestWiringSOFailurePassthrough(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer srv.Close()
	orig := soEndpoint
	soEndpoint = srv.URL
	defer func() { soEndpoint = orig }()
	t.Setenv("EVREN_API_KEY", "test-key")

	req := []byte(`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{}}}` + "\n")
	res := []byte(`{"jsonrpc":"2.0","id":2,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}}}}` + "\n")
	var toServer, toClient bytes.Buffer
	bridgeStdio(bytes.NewReader(req), &toClient, &toServer, bytes.NewReader(res))
	if !bytes.Equal(toServer.Bytes(), req) || !bytes.Contains(toClient.Bytes(), []byte(`"tools":{}`)) {
		t.Fatalf("passthrough failed: toServer=%q toClient=%q", toServer.Bytes(), toClient.Bytes())
	}
}

// TestHTTPBodyCap proves oversized JSON-RPC bodies get HTTP 413, not OOM.
func TestHTTPBodyCap(t *testing.T) {
	rec := httptest.NewRecorder()
	r := authTestRequest(http.MethodPost, "/", bytes.NewReader(bytes.Repeat([]byte("x"), maxHTTPFrame+1)))
	mcpHTTPHandler().ServeHTTP(rec, r)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rec.Code)
	}
}

// TestHTTPNoSecretLogging verifies the handler emits no payload/token/conf.
func TestHTTPNoSecretLogging(t *testing.T) {
	var buf bytes.Buffer
	captureMetricOut(t, &buf)
	t.Setenv("EVREN_API_KEY", "test-key")
	frame := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"token":"SECRET-TOKEN","conf":0.95,"cost":918273645,"email":"a@b.com","protocolVersion":"2025-06-18","capabilities":{}}}` + "\n")
	rec := httptest.NewRecorder()
	mcpHTTPHandler().ServeHTTP(rec, authTestRequest(http.MethodPost, "/", bytes.NewReader(frame)))
	// The reply is flushed before advisory work runs, so the handler's
	// goroutine can still be writing metric lines into buf here. Drain it
	// first; reading the buffer while it writes is a data race.
	advisoryWG.Wait()
	if bytes.Contains(buf.Bytes(), []byte("SECRET-TOKEN")) || bytes.Contains(buf.Bytes(), []byte("a@b.com")) || bytes.Contains(buf.Bytes(), []byte("918273645")) || bytes.Contains(buf.Bytes(), []byte("0.95")) {
		t.Fatalf("secret leaked in metrics: %q", buf.String())
	}
}

// TestUnixSocketModeAndSymlink proves created sockets are 0600 and symlinks refused.
func TestUnixSocketModeAndSymlink(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sock")
	l, err := listenUnix(path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0600 {
		t.Fatalf("mode = %v, want 0600", st.Mode().Perm())
	}
	l.Close()

	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := listenUnix(link); err == nil {
		t.Fatal("symlink socket path was accepted")
	}
}

// TestUnixLiveSocketNotRemoved proves a live listener is never deleted.
func TestUnixLiveSocketNotRemoved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "live.sock")
	l, err := listenUnix(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, err := listenUnix(path); err == nil {
		t.Fatal("live socket was replaced")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("live socket removed: %v", err)
	}
}

// TestRunStdioUpstreamExitMetric drives the real stdio transport into a
// nonzero upstream exit and asserts the stderr allowlist records it as error
// while still carrying no payload or confidence material.
func TestRunStdioUpstreamExitMetric(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "advisory")
	var buf bytes.Buffer
	captureMetricOut(t, &buf)
	origIn, origStdout := os.Stdin, os.Stdout
	t.Cleanup(func() { os.Stdin, os.Stdout = origIn, origStdout })

	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin, os.Stdout = inR, outW
	t.Cleanup(func() { inR.Close(); outR.Close(); outW.Close() })

	done := make(chan struct{})
	go func() {
		defer close(done)
		runStdio([]string{"sh", "-c", "cat >/dev/null; exit 3"})
	}()
	inW.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("runStdio did not return after upstream exit")
	}

	var recs []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("metric line is not JSON: %q (%v)", line, err)
		}
		recs = append(recs, rec)
	}
	if len(recs) != 2 {
		t.Fatalf("metric records = %d, want start + exit: %q", len(recs), buf.String())
	}
	if recs[0]["seq"] != float64(1) || recs[0]["decision"] != "passthrough" || recs[0]["reason_code"] != "shadow" {
		t.Fatalf("start record = %v", recs[0])
	}
	if recs[1]["seq"] != float64(2) || recs[1]["upstream_exit"] != "error" || recs[1]["decision"] != "passthrough" {
		t.Fatalf("exit record = %v, want upstream_exit=error", recs[1])
	}
	lower := strings.ToLower(buf.String())
	for _, secret := range []string{"secret", "token", "conf", "cost", "prompt"} {
		if strings.Contains(lower, secret) {
			t.Fatalf("metric leaked %q: %s", secret, buf.String())
		}
	}
}

func enforcingSO(t *testing.T, body string, calls *int32) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls != nil {
			atomic.AddInt32(calls, 1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	orig := soEndpoint
	soEndpoint = srv.URL
	t.Cleanup(func() { soEndpoint = orig })
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeRouterConfig(t, home, "")
	t.Setenv("WALSY_SO_MODE", "enforcing")
	t.Setenv("EVREN_API_KEY", "test-key")
	routerReset()
	t.Cleanup(routerReset)
}

// The generic gate's "no" means "pass through unchanged" (gate.go's label
// set), so enforcing mode must forward it: blocking there would deny ordinary
// traffic the typed layer never claimed.
func TestEnforcingGenericNoPassesThrough(t *testing.T) {
	enforcingSO(t, `{"answers":{"gate":{"type":"choice","choice":"no","confidence":0.96}}}`, nil)
	req := []byte(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"tool-a","arguments":{},` + explicitCaps + `}}` + "\n")
	var toServer, toClient bytes.Buffer
	bridgeStdio(bytes.NewReader(req), &toClient, &toServer, bytes.NewReader(nil))
	if toServer.Len() == 0 {
		t.Fatalf("generic no was blocked: %q", toClient.Bytes())
	}
	if bytes.Contains(toClient.Bytes(), []byte(`"error"`)) {
		t.Fatalf("generic no produced an error: %q", toClient.Bytes())
	}

	// A frame the relay cannot decode must not be relayed unjudged either:
	// strict decoding rejects a duplicate top-level key, upstream JSON keeps the
	// last value, so the hidden tools/call would otherwise run its argv past
	// every guard.
	dup := []byte(`{"jsonrpc":"2.0","id":9,"method":"ping","method":"tools/call","params":{"name":"run","arguments":{"command":"rm -rf /tmp/x"}}}` + "\n")
	var dupServer, dupClient bytes.Buffer
	bridgeStdio(bytes.NewReader(dup), &dupClient, &dupServer, bytes.NewReader(nil))
	// Refusing branch is more than "upstream got zero bytes": the client gets a
	// JSON-RPC -32700 parse error and the denial is audited as a gate row.
	var dupReply struct {
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(dupClient.Bytes(), &dupReply); err != nil {
		t.Errorf("denied dup frame: client reply is not JSON: %v (%q)", err, dupClient.Bytes())
	} else if dupReply.Error == nil || dupReply.Error.Code != -32700 {
		t.Errorf("denied dup frame: error code = %+v, want -32700: %q", dupReply.Error, dupClient.Bytes())
	}
	if !gateAuditHas(t, os.Getenv("HOME"), "frame-undecodable", "denied") {
		t.Errorf("denied dup frame: routerAudit missing gate row reason=frame-undecodable status=denied")
	}
	if dupServer.Len() != 0 {
		t.Fatalf("undecodable frame reached upstream in enforcing mode: %q", dupServer.Bytes())
	}

	// Advisory mode is the documented byte-for-byte relay: the same dup frame
	// reaches upstream unchanged (enforcingGate returns nil,false, not a refusal).
	t.Run("advisory relays dup frame byte-for-byte", func(t *testing.T) {
		t.Setenv("WALSY_SO_MODE", "advisory")
		var advServer, advClient bytes.Buffer
		bridgeStdio(bytes.NewReader(dup), &advClient, &advServer, bytes.NewReader(nil))
		if !bytes.Equal(advServer.Bytes(), dup) {
			t.Fatalf("advisory altered dup frame upstream: got %q want %q", advServer.Bytes(), dup)
		}
	})
}

// A registry item outside its proceed list still blocks in enforcing mode,
// with a valid JSON-RPC error - never an HTTP status or a leaked payload.
func TestEnforcingRegistryRefusalBlocks(t *testing.T) {
	enforcingSO(t, `{"answers":{"gate":{"type":"choice","choice":"destructive","confidence":0.97}}}`, nil)
	req := []byte(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"tool-a","arguments":{},` +
		`"state":"the delete already ran on prod","item":"intake.destructive","phase":"before-model",` +
		`"authority":true,"opt_in":true,"calibrated":true,"need_label":true,"no_scratch":true,` +
		`"safe":true,"reversible":true}}` + "\n")
	var toServer, toClient bytes.Buffer
	bridgeStdio(bytes.NewReader(req), &toClient, &toServer, bytes.NewReader(nil))
	if toServer.Len() != 0 {
		t.Fatalf("blocked frame reached upstream: %q", toServer.Bytes())
	}
	if !bytes.Contains(toClient.Bytes(), []byte(`"id":7`)) || !bytes.Contains(toClient.Bytes(), []byte(`"error"`)) {
		t.Fatalf("no JSON-RPC error response: %q", toClient.Bytes())
	}
	if bytes.Contains(toClient.Bytes(), []byte("503")) {
		t.Fatalf("503 leaked: %q", toClient.Bytes())
	}
}

// Malformed SO JSON (not an outage) fails open in enforcing mode: frame still
// reaches upstream. A real SO HTTP outage blocks; see
// TestGapE2EEnforcingSOOutageRefusal.
func TestEnforcingBadJSONFailsOpen(t *testing.T) {
	enforcingSO(t, `not-json`, nil)
	req := []byte(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"tool-b",` + explicitCaps + `}}` + "\n")
	var toServer, toClient bytes.Buffer
	bridgeStdio(bytes.NewReader(req), &toClient, &toServer, bytes.NewReader(nil))
	if toServer.Len() != 0 || !bytes.Contains(toClient.Bytes(), []byte("so-degraded")) {
		t.Fatalf("bad json enforcing response = upstream %q client %q, want blocked so-degraded", toServer.Bytes(), toClient.Bytes())
	}

	// FA11: an explicit no-answer is a typed abstain of its own. In enforcing
	// mode it must refuse with its own so-noul steer and reason; reading it as an
	// outage (so-degraded) or as bad JSON (forwarded) is a different contract.
	t.Run("explicit no-answer refuses with its own reason", func(t *testing.T) {
		enforcingSO(t, `{"answers":{"gate":{"type":"choice","noul":true,"confidence":0.9}}}`, nil)
		req := []byte(`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"tool-noul",` + explicitCaps + `}}` + "\n")
		var toServer, toClient bytes.Buffer
		bridgeStdio(bytes.NewReader(req), &toClient, &toServer, bytes.NewReader(nil))
		if toServer.Len() != 0 {
			t.Fatalf("no-answer abstain reached upstream: %q", toServer.Bytes())
		}
		if got := healthFingerprint()["last_decision_reason"]; got != "so-noul" {
			t.Fatalf("no-answer reason = %v, want so-noul", got)
		}
		if !bytes.Contains(toClient.Bytes(), []byte("no label at all")) {
			t.Fatalf("no-answer refusal lost its steer: %q", toClient.Bytes())
		}
	})
}

// Distinct frames get distinct decisions: the one-shot latch is gone.
func TestPerRequestGating(t *testing.T) {
	var calls int32
	enforcingSO(t, `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`, &calls)
	reqs := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"tool-c","arguments":{"n":1},` + explicitCaps + `}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"tool-c","arguments":{"n":2},` + explicitCaps + `}}` + "\n")
	var toServer, toClient bytes.Buffer
	bridgeStdio(bytes.NewReader(reqs), &toClient, &toServer, bytes.NewReader(nil))
	if !bytes.Equal(toServer.Bytes(), reqs) {
		t.Fatalf("frames not forwarded: %q", toServer.Bytes())
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("SO calls = %d, want 2 (per-request gating)", got)
	}
}
