package app

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A: a checked identity must drive decision evaluation, not shared map fields.
// Session A pins a key; session B pins the no-key state. Restoring A's key makes
// the live pin comparison pass for A, but the shared map still says no-key.
func TestDecisionBridgeFixCheckedIdentityDrivesOracle(t *testing.T) {
	w01_env(t)
	var calls int32
	w01_so(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = w.Write([]byte(w01_answer("yes", 0.9)))
	}))
	t.Setenv("EVREN_API_KEY", "sim-key-a")
	d := newDecisionBridge()
	a, ok := d.refreshIdentityForSession("session-a")
	if !ok || !a.keySet {
		t.Fatal("session A did not pin the configured key")
	}
	t.Setenv("EVREN_API_KEY", "")
	b, ok := d.refreshIdentityForSession("session-b")
	if !ok || b.keySet {
		t.Fatal("session B did not pin the no-key state")
	}
	t.Setenv("EVREN_API_KEY", "sim-key-a")
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)

	req := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_file","arguments":{"path":"/tmp/fix-a"},` + w01_caps + `}}`)
	if resp, blocked := d.enforcingGate(req, b); !blocked || !strings.Contains(string(resp), "so-unpinned-oracle") {
		t.Fatalf("session B should fail the pin check: blocked=%v resp=%s", blocked, resp)
	}
	if calls != 0 {
		t.Fatalf("session B reached the oracle before the pin check: calls=%d", calls)
	}
	if resp, blocked := d.enforcingGate(req, a); blocked {
		t.Fatalf("session A was refused with its own pin: %s", resp)
	}
	if got := atomic.LoadInt32(&calls); got == 0 {
		t.Fatal("session A was admitted without an oracle decision (shared no-key state leaked)")
	}
}

// B: validate before allocating a pin, and let completed/idle sessions release
// their slot. An active session keeps its original pin across rotation.
func TestDecisionBridgeFixSessionPinLifecycle(t *testing.T) {
	w01_env(t)
	w01_so(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(w01_answer("yes", 0.9)))
	}))
	t.Setenv("EVREN_API_KEY", "sim-key-a")
	d := newDecisionBridge()

	for _, sid := range []string{"bad id", "line\nbreak", strings.Repeat("x", maxSessionIDLen+1)} {
		if _, ok := d.refreshIdentityForSession(sid); ok {
			t.Fatalf("invalid session id %q was allocated", sid)
		}
	}
	for i := 0; i < maxSessionPins-1; i++ {
		if _, ok := d.refreshIdentityForSession("s-" + strconv.Itoa(i)); !ok {
			t.Fatalf("valid pin %d rejected", i)
		}
	}
	if _, ok := d.refreshIdentityForSession("last-valid"); !ok {
		t.Fatal("the last valid slot was refused")
	}
	if _, ok := d.refreshIdentityForSession("overflow"); ok {
		t.Fatal("a pin past the cap was allocated")
	}
	d.releaseSessionPin("s-0") // explicit completion hook
	if _, ok := d.refreshIdentityForSession("reused"); !ok {
		t.Fatal("a released pin slot was not reusable")
	}

	d.releaseSessionPin("s-1")
	active, ok := d.refreshIdentityForSession("active")
	if !ok {
		t.Fatal("active pin unavailable")
	}
	t.Setenv("EVREN_API_KEY", "sim-key-b")
	again, ok := d.refreshIdentityForSession("active")
	if !ok || string(again.pin) != string(active.pin) {
		t.Fatal("an active session accepted a rotated identity")
	}

	oldTTL := sessionPinIdleTTL
	sessionPinIdleTTL = time.Millisecond
	t.Cleanup(func() { sessionPinIdleTTL = oldTTL })
	d2 := newDecisionBridge()
	stale, ok := d2.refreshIdentityForSession("idle")
	if !ok {
		t.Fatal("idle pin unavailable")
	}
	time.Sleep(5 * time.Millisecond)
	t.Setenv("EVREN_API_KEY", "")
	fresh, ok := d2.refreshIdentityForSession("idle")
	if !ok || string(fresh.pin) == string(stale.pin) {
		t.Fatal("an idle session kept its stale pin, so its slot was never released")
	}
}

// D: an upstream write failure must interrupt a serverLoop blocked on a silent
// child. Normal EOF still half-closes the writer so replies can flush.
type fixFailWriter struct{}

func (fixFailWriter) Write([]byte) (int, error) { return 0, errors.New("upstream write failed") }

type fixBlockingCloserReader struct {
	closed chan struct{}
	done   func()
}

func newFixBlockingCloserReader() *fixBlockingCloserReader {
	closed := make(chan struct{})
	var once bool
	return &fixBlockingCloserReader{closed: closed, done: func() {
		if !once {
			once = true
			close(closed)
		}
	}}
}

func (r *fixBlockingCloserReader) Read(p []byte) (int, error) {
	<-r.closed
	return 0, errors.New("closed")
}

func (r *fixBlockingCloserReader) Close() error { r.done(); return nil }

func TestDecisionBridgeFixUpstreamWriteFailureUnblocksReader(t *testing.T) {
	w01_env(t)
	upstreamOut := newFixBlockingCloserReader()
	done := make(chan struct{})
	go func() {
		defer close(done)
		bridgeStdio(endlessFrameReader{frame: []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n")},
			&writeCounter{}, fixFailWriter{}, upstreamOut)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		upstreamOut.Close()
		t.Fatal("serverLoop stayed blocked after upstream write failed")
	}
}

type writeCounter struct{ n int64 }

func (w *writeCounter) Write(p []byte) (int, error) {
	atomic.AddInt64(&w.n, int64(len(p)))
	return len(p), nil
}

// E: use the arming result. Deadline-capable writers take the direct path;
// unarmed writers take the bounded goroutine path.
type fixWriteDeadlineOnly struct {
	set  bool
	when time.Time
}

func (w *fixWriteDeadlineOnly) SetWriteDeadline(t time.Time) error {
	w.set, w.when = true, t
	return nil
}

func (w *fixWriteDeadlineOnly) Write(p []byte) (int, error) { return len(p), nil }

type fixSetDeadlineOnly struct{ set bool }

func (w *fixSetDeadlineOnly) SetDeadline(t time.Time) error { w.set = true; return nil }
func (w *fixSetDeadlineOnly) Write(p []byte) (int, error)   { return len(p), nil }

type fixUnarmedBlockingWriter struct{ release chan struct{} }

func (w *fixUnarmedBlockingWriter) Write(p []byte) (int, error) {
	<-w.release
	return 0, errors.New("late write")
}

func TestDecisionBridgeFixArmingResultSelectsBoundedWriter(t *testing.T) {
	if !armWriteDeadlineOK(&fixWriteDeadlineOnly{}, time.Second) {
		t.Fatal("SetWriteDeadline writer was not armed")
	}
	if !armWriteDeadlineOK(&fixSetDeadlineOnly{}, time.Second) {
		t.Fatal("SetDeadline writer was not armed")
	}
	if armWriteDeadlineOK(&writeCounter{}, time.Second) {
		t.Fatal("unarmed writer reported armed")
	}

	w := &fixUnarmedBlockingWriter{release: make(chan struct{})}
	defer close(w.release)
	start := time.Now()
	err := writeUpstreamFrame(w, []byte("frame\n"))
	if err == nil || !strings.Contains(err.Error(), "upstream write timeout") {
		t.Fatalf("unarmed write did not time out: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("unarmed write took %v, want a short fallback", elapsed)
	}
}
