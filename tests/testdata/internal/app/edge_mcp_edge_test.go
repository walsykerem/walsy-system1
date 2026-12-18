package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestEdgeMCPClaimOwnerConcurrentStaleSingleWinner(t *testing.T) {
	const workers = 8
	for trial := 0; trial < 10; trial++ {
		path := filepath.Join(t.TempDir(), fmt.Sprintf("claim-%d.json", trial))
		stale, err := json.Marshal(dashboardClaim{PID: -1, Addr: "127.0.0.1:1", ClaimedAt: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, stale, 0o600); err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		errs := make(chan error, workers)
		var wins int32
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			claim := dashboardClaim{PID: os.Getpid(), Addr: fmt.Sprintf("127.0.0.1:%d", 2000+i), ClaimedAt: time.Now().Unix()}
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, ok, err := claimOwner(path, claim, func(prev dashboardClaim) bool {
					if prev.PID == os.Getpid() {
						return true
					}
					time.Sleep(20 * time.Millisecond)
					return false
				})
				if err != nil {
					errs <- err
					return
				}
				if ok {
					atomic.AddInt32(&wins, 1)
				}
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("trial %d claimOwner error: %v", trial, err)
		}
		if got := atomic.LoadInt32(&wins); got != 1 {
			t.Fatalf("trial %d: winners = %d, want 1", trial, got)
		}
	}
}

func TestEdgeMCPToolsReplayCanonicalParams(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EVREN_API_KEY", "test-key")
	routerReset()

	var posts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&posts, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"chat","confidence":0.95}}}`))
	}))
	defer srv.Close()
	origEndpoint, origClient := soEndpoint, soClient
	soEndpoint, soClient = srv.URL, srv.Client()
	defer func() { soEndpoint, soClient = origEndpoint, origClient }()

	first := `{"jsonrpc":"2.0","id":77,"method":"tools/call","params":{"name":"system1_decide","arguments":{"item":"intake.intent","state":"classify canonical retry"}}}`
	retry := `{ "jsonrpc":"2.0", "id":77, "method":"tools/call", "params":{ "arguments": { "state": "classify canonical retry", "item": "intake.intent" }, "name": "system1_decide" } }`
	replies := toolsSession(t, first, retry)
	if len(replies) != 2 {
		t.Fatalf("replies = %d, want 2", len(replies))
	}
	if got := atomic.LoadInt32(&posts); got != 1 {
		t.Fatalf("SO POSTs = %d, want 1 for an equivalent replayed call", got)
	}
	text := func(r map[string]any) string {
		return r["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	}
	if a, b := text(replies[0]), text(replies[1]); a != b {
		t.Fatalf("replay reply differs: %q / %q", a, b)
	}
}

func TestEdgeMCPToolsAuditKeepsLineAtExactTailBoundary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, routerDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	first := `{"status":"ok","reason":"first"}` + "\n"
	second := `{"status":"error_probe","reason":"second"}` + "\n"
	thirdPrefix := `{"status":"ok","reason":"third","api_key":"`
	thirdSuffix := `"}`
	padLen := maxHTTPFrame - len(second) - len(thirdPrefix) - len(thirdSuffix)
	if padLen < 0 {
		t.Fatal("invalid fixture sizing")
	}
	third := thirdPrefix + strings.Repeat("x", padLen) + thirdSuffix
	content := first + second + third
	if len(content) != len(first)+maxHTTPFrame {
		t.Fatalf("fixture size = %d, want %d", len(content), len(first)+maxHTTPFrame)
	}
	if err := os.WriteFile(filepath.Join(dir, routerAuditName), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := toolsAudit(10, false)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Count  int               `json:"count"`
		Events []json.RawMessage `json:"events"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("audit output not JSON: %v", err)
	}
	tags := 0
	for _, raw := range got.Events {
		var rec struct {
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Reason == "second" || rec.Reason == "third" {
			tags++
		}
	}
	if got.Count != 2 || tags != 2 {
		t.Fatalf("audit count=%d tags=%d, want both boundary lines: %s", got.Count, tags, out[:min(len(out), 200)])
	}
}

func TestEdgeMCPDashboardAddrClearedAfterShutdown(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv(dashboardOpenOptOut, "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startDashboardWithMCP(ctx, "0")
	addr, ok := mcpDashboardAddr.Load().(string)
	if !ok || addr == "" {
		t.Fatal("dashboard addr was not published")
	}
	if _, err := net.DialTimeout("tcp", addr, time.Second); err != nil {
		t.Fatalf("dashboard not listening on %s: %v", addr, err)
	}
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := toolsStatus()
		if err != nil {
			t.Fatalf("toolsStatus: %v", err)
		}
		var status map[string]any
		if err := json.Unmarshal([]byte(raw), &status); err != nil {
			t.Fatalf("status not JSON: %v", err)
		}
		if _, present := status["dashboardAddr"]; !present {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("toolsStatus still reports dashboardAddr after dashboard shutdown")
}
