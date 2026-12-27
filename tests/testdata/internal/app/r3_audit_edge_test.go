package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestR3EnforcingGateNormalizesMethodCase(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EVREN_API_KEY", "")
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	routerReset()
	t.Cleanup(routerReset)
	d := newDecisionBridge()
	frame := []byte(`{"jsonrpc":"2.0","id":1,"method":"Tools/Call","params":{"name":"read_file","arguments":{"path":"/tmp/x"}}}`)
	out, blocked := d.enforcingGate(frame)
	if !blocked || !bytes.Contains(out, []byte(`"code":-32001`)) {
		t.Fatalf("uppercase method bypassed enforcing gate: blocked=%v out=%q", blocked, out)
	}
}

func TestR3ReaskAfterBreakerCooldownProbesOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("EVREN_API_KEY", "sim-r3-test-key")
	t.Setenv("WALSY_ROUTER_BREAKER_THRESHOLD", "1")
	t.Setenv("WALSY_ROUTER_BREAKER_COOLDOWN", "20ms")
	routerReset()
	t.Cleanup(routerReset)
	var posts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&posts, 1)
		_, _ = io.WriteString(w, `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95,"probabilities":{"yes":0.95,"no":0.05}}}}`)
	}))
	oldEndpoint, oldClient := soEndpoint, soClient
	soEndpoint, soClient = srv.URL, srv.Client()
	t.Cleanup(func() {
		soEndpoint, soClient = oldEndpoint, oldClient
		srv.Close()
	})
	routerMu.Lock()
	routerInitLocked()
	b := routerState.breakers["systemone"]
	b.failures, b.last = routerState.threshold, time.Now().Add(-time.Hour)
	routerState.breakers["systemone"] = b
	routerMu.Unlock()
	request := `{"state":"classify r3 reask","method":"tools/call","need_label":true,"no_scratch":true,"safe":true,"reversible":true,"opt_in":true,"phase":"before-model","authority":true,"calibrated":true}`
	first := routeResult{Decision: decPass, Reason: "so-low-conf", Abstained: true,
		LastDecision: soDecision{Choice: "yes", Conf: 0.64, AnswerType: "choice", MarginKnown: true, Margin: 0.04}}
	r := newDecisionBridge().reaskLowConfidence(request, first)
	if got := atomic.LoadInt32(&posts); got != 1 {
		t.Fatalf("reask after cooldown posts = %d, want 1", got)
	}
	if r.Decision != decPin || r.Reason != "so-admit" {
		t.Fatalf("reask after cooldown decision=%q reason=%q", r.Decision, r.Reason)
	}
}

func TestR3ReceiptFrameIDDistinguishesNumericString(t *testing.T) {
	num := frame{ID: json.RawMessage(`42`)}
	str := frame{ID: json.RawMessage(`"42"`)}
	if receiptFrameID(num) == receiptFrameID(str) {
		t.Fatalf("numeric id and numeric-string id collide: %q", receiptFrameID(num))
	}
}

func TestR3ComboProbeRejectsDuplicateJSONKeys(t *testing.T) {
	good := []byte(`{"answers":{"probe":{"type":"choice","choice":"yes","confidence":0.9}}}`)
	if !validSOProbeBody(good) {
		t.Fatal("valid SO probe body rejected")
	}
	for _, body := range []string{
		`{"answers":{"gate":{"choice":"yes"}},"answers":{"gate":{"choice":"no"}}}`,
		`{"answers":{"gate":{"choice":"yes","Choice":"no"}}}`,
		`{"answers":{"gate":{"choice":"yes"}}} trailing`,
	} {
		if validSOProbeBody([]byte(body)) {
			t.Errorf("non-strict SO probe body accepted: %s", body)
		}
	}
}

func TestR3CanonicalStateRejectsTrailingTokens(t *testing.T) {
	if canonicalState("1 2") == canonicalState("1 3") {
		t.Fatal("canonicalState collapsed distinct trailing-token inputs")
	}
	if canonicalState("1") != canonicalState("1") {
		t.Fatal("canonicalState unstable for one value")
	}
}

func TestR3DecisionRegistryFailsLoudOnDuplicateID(t *testing.T) {
	for _, raw := range []string{
		`{"items":[{"id":"a"},{"id":"a"}]}`,
		`{"items":[{"id":""}]}`,
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("parseDecisionItems accepted malformed registry %s", raw)
				}
			}()
			parseDecisionItems([]byte(raw))
		}()
	}
}

func TestR3ReceiptSidecarRejectsFIFOAndSymlink(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := loadReceiptChain()
	if c == nil {
		t.Fatal("fresh chain should load")
	}
	if _, err := c.appendReceipt(receipt{Event: "test"}); err != nil {
		t.Fatalf("append: %v", err)
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	valid, err := os.ReadFile(hp)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(hp); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(hp, 0600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan *receiptChain, 1)
	go func() { done <- loadReceiptChain() }()
	select {
	case got := <-done:
		if got != nil {
			t.Fatal("FIFO sidecar was accepted")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("loadReceiptChain blocked on FIFO sidecar")
	}
	if err := os.Remove(hp); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(filepath.Dir(hp), "head-target")
	if err := os.WriteFile(target, valid, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, hp); err != nil {
		t.Fatal(err)
	}
	if loadReceiptChain() != nil {
		t.Fatal("symlinked sidecar was followed")
	}
	if raw, err := os.ReadFile(target); err != nil || !bytes.Equal(raw, valid) {
		t.Fatalf("sidecar symlink target changed: %q %v", raw, err)
	}
}

func TestR3ReceiptRejectsSymlinkedStateRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	outside := filepath.Join(home, "outside")
	if err := os.MkdirAll(outside, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, routerDir)); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if loadReceiptChain() != nil {
		t.Fatal("receipt chain loaded through symlinked state root")
	}
	if _, err := (&receiptChain{}).appendReceipt(receipt{Event: "test"}); err == nil {
		t.Fatal("append wrote through symlinked state root")
	}
	if _, err := os.Stat(filepath.Join(outside, "receipt.chain")); !os.IsNotExist(err) {
		t.Fatalf("outside store touched: %v", err)
	}
}

func TestR3AuditRejectsStateRootSwappedToSymlink(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	routerAudit("test", "reason", "first")
	dir := filepath.Join(home, routerDir)
	old := filepath.Join(home, "old-state")
	if err := os.Rename(dir, old); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(home, "outside")
	if err := os.MkdirAll(outside, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Skipf("symlink: %v", err)
	}
	routerAudit("test", "reason", "second")
	if _, err := os.Stat(filepath.Join(outside, routerAuditName)); !os.IsNotExist(err) {
		t.Fatalf("audit followed swapped symlink root: %v", err)
	}
}
