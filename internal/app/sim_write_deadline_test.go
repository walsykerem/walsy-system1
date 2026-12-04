package app

import (
	"bytes"
	"errors"
	"io"
	"strconv"
	"sync"
	"testing"
	"time"
)

// simWriteClock records the deadline armed before each client write so the
// test can prove it is fresh and per-write, never a shared accept-time value.
type simWriteClock struct {
	mu    sync.Mutex
	marks []simWriteMark
	err   error
}

type simWriteMark struct{ deadline, wrote time.Time }

func (w *simWriteClock) SetWriteDeadline(d time.Time) error {
	w.mu.Lock()
	w.marks = append(w.marks, simWriteMark{deadline: d})
	w.mu.Unlock()
	return nil
}

func (w *simWriteClock) Write(p []byte) (int, error) {
	w.mu.Lock()
	if n := len(w.marks); n > 0 && w.marks[n-1].wrote.IsZero() {
		w.marks[n-1].wrote = time.Now()
	}
	err := w.err
	w.mu.Unlock()
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

func (w *simWriteClock) snapshot() []simWriteMark {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]simWriteMark(nil), w.marks...)
}

func simWireFrame(id int) []byte {
	return []byte(`{"jsonrpc":"2.0","id":` + strconv.Itoa(id) + `,"result":{}}` + "\n")
}

// A socket client that sends but never reads must get a fresh write deadline
// immediately before each reply, so net.Conn can unblock the bridge instead of
// pinning a unix slot and its fds forever.
func TestSimWriteDeadlineArmedPerWrite(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "advisory")
	w := &simWriteClock{}
	upR, upW := io.Pipe()
	done := make(chan struct{})
	go func() {
		bridgeStdio(bytes.NewReader(nil), w, io.Discard, upR)
		close(done)
	}()
	go func() {
		_, _ = upW.Write(simWireFrame(3))
		_ = upW.Close()
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("bridge did not finish")
	}
	marks := w.snapshot()
	if len(marks) == 0 {
		t.Fatal("client write never armed a deadline")
	}
	m := marks[0]
	if m.deadline.IsZero() || m.wrote.IsZero() {
		t.Fatalf("write mark incomplete: %+v", m)
	}
	if lead := m.deadline.Sub(m.wrote); lead < httpReadTimeout-2*time.Second || lead > httpReadTimeout+2*time.Second {
		t.Fatalf("write deadline %v ahead of write, want ~%v", lead, httpReadTimeout)
	}
}

// A failed client write must end the bridge (and so release its slot) even
// while the upstream stays open and keeps sending.
func TestSimWriteFailureReleasesBridge(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "advisory")
	w := &simWriteClock{err: errors.New("client gone")}
	upR, upW := io.Pipe()
	done := make(chan struct{})
	go func() {
		bridgeStdio(bytes.NewReader(nil), w, io.Discard, upR)
		close(done)
	}()
	go func() {
		_, _ = upW.Write(simWireFrame(4))
		_, _ = upW.Write(simWireFrame(5))
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = upW.Close()
		t.Fatal("bridge stayed pinned after the client write failed")
	}
	_ = upW.Close()
}
