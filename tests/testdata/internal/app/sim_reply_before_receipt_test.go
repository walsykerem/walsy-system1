//go:build archive

package app

import (
	"bytes"
	"io"
	"sync"
	"testing"
	"time"
)

type simStartedReader struct {
	r       io.Reader
	once    sync.Once
	started chan struct{}
}

func (s *simStartedReader) Read(p []byte) (int, error) {
	s.once.Do(func() { close(s.started) })
	return s.r.Read(p)
}

type simSyncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *simSyncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *simSyncBuffer) contains(sub []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return bytes.Contains(s.b.Bytes(), sub)
}

// The reply must reach the client before the receipt is chained. With the
// ledger flock held, the old order blocked the client reply inside
// appendReceipt; the new order delivers first and chains after.
func TestSimReplyDeliveredBeforeReceipt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "advisory")
	clientR, clientW := io.Pipe()
	upR, upW := io.Pipe()
	var out simSyncBuffer
	started := make(chan struct{})
	in := &simStartedReader{r: clientR, started: started}
	done := make(chan struct{})
	go func() {
		bridgeStdio(in, &out, io.Discard, upR)
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("bridge did not start")
	}

	lockHeld := make(chan struct{})
	release := make(chan struct{})
	lockDone := make(chan struct{})
	go func() {
		defer close(lockDone)
		_ = withReceiptLock(func() error {
			close(lockHeld)
			<-release
			return nil
		})
	}()
	select {
	case <-lockHeld:
	case <-time.After(3 * time.Second):
		t.Fatal("receipt lock not acquired")
	}

	go func() {
		_, _ = upW.Write([]byte(`{"jsonrpc":"2.0","id":7,"result":{"ok":true}}` + "\n"))
	}()

	deadline := time.After(3 * time.Second)
	for !out.contains([]byte(`"id":7`)) {
		select {
		case <-deadline:
			close(release)
			t.Fatal("reply withheld while the receipt lock was held")
		case <-time.After(10 * time.Millisecond):
		}
	}
	close(release)
	<-lockDone
	_ = upW.Close()
	_ = clientW.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("bridge did not finish")
	}
}
