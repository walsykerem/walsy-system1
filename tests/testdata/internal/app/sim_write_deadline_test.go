//go:build archive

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

// waitCompleted blocks until n writes are fully done, so the caller can send
// the next reply only after the previous one was armed and written. A timeout
// is not fatal here: the caller runs in a goroutine, and the mark-count
// assertion reports it.
func (w *simWriteClock) waitCompleted(n int) {
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); {
		done := 0
		for _, m := range w.snapshot() {
			if !m.wrote.IsZero() {
				done++
			}
		}
		if done >= n {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

func simWireFrame(id int) []byte {
	return []byte(`{"jsonrpc":"2.0","id":` + strconv.Itoa(id) + `,"result":{}}` + "\n")
}

// A socket client that sends but never reads must get a fresh write deadline
// immediately before each reply, so net.Conn can unblock the bridge instead of
// pinning a unix slot and its fds forever. The second reply is sent only after
// the first write completed, so a shared session deadline or a missing refresh
// is observable.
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
		w.waitCompleted(1)
		_, _ = upW.Write(simWireFrame(4))
		_ = upW.Close()
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("bridge did not finish")
	}
	marks := w.snapshot()
	// One mark per reply: a probe that arms without writing, or a second reply
	// that reuses the first arm, breaks this count.
	if len(marks) != 2 {
		t.Fatalf("got %d write marks for 2 replies, want 2: %+v", len(marks), marks)
	}
	for i, m := range marks {
		if m.deadline.IsZero() || m.wrote.IsZero() {
			t.Fatalf("write mark %d incomplete (armed=%v wrote=%v): %+v", i, !m.deadline.IsZero(), !m.wrote.IsZero(), m)
		}
		if lead := m.deadline.Sub(m.wrote); lead < httpReadTimeout-2*time.Second || lead > httpReadTimeout+2*time.Second {
			t.Fatalf("write mark %d deadline %v ahead of write, want ~%v", i, lead, httpReadTimeout)
		}
	}
	// A shared session deadline arms once and reuses it, so the second reply
	// would carry the first reply's absolute deadline.
	if !marks[1].deadline.After(marks[0].deadline) {
		t.Fatalf("second reply reused deadline %v from the first reply: no per-write refresh", marks[1].deadline)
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
