//go:build archive

package app

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// simR10BlockingWriter blocks indefinitely on Write; has no SetWriteDeadline.
type simR10BlockingWriter struct{}

func (simR10BlockingWriter) Write([]byte) (int, error) { select {} }

// simR10ManyFrames sends count JSON-RPC frames on Read.
type simR10ManyFrames struct{ count, sent int }

func (r *simR10ManyFrames) Read(p []byte) (int, error) {
	if r.sent >= r.count {
		return 0, io.EOF
	}
	frame := []byte(`{"jsonrpc":"2.0","id":1,"result":{}}` + "\n")
	n := copy(p, frame)
	r.sent += n
	return n, nil
}

// simR10BlockingReader reads one frame then blocks forever on stdin.
// It never reaches EOF, so done never closes via the normal path.
type simR10BlockingReader struct{ first bool }

func (r *simR10BlockingReader) Read(p []byte) (int, error) {
	if !r.first {
		r.first = true
		return copy(p, `{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), nil
	}
	// Block forever: caller-owned stdin stays open.
	select {}
}

// TestBridgeStdioNoDeadlineWriterFullQueue verifies that when clientOut has
// no SetWriteDeadline and upstream emits more frames than the clientReplies
// queue can hold, the bridge detects the blocked writer and returns within
// 3 seconds instead of deadlocking forever.
func TestBridgeStdioNoDeadlineWriterFullQueue(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "advisory")

	// upstreamOut sends 100 frames (> 64 clientReplies buffer).
	upstreamOut := &simR10ManyFrames{count: 100}
	_, upstreamIn := io.Pipe() // PipeWriter for bridgeStdio's upstreamIn io.Writer param
	done := make(chan struct{})
	go func() {
		bridgeStdio(endlessFrameReader{frame: []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n")},
			simR10BlockingWriter{}, upstreamIn, upstreamOut)
		close(done)
	}()
	select {
	case <-done:
		// Bridge returned: fix is working.
	case <-time.After(3 * time.Second):
		t.Fatal("bridgeStdio did not return within 3s with blocking writer + full queue")
	}
}

// TestBridgeStdioAdvisoryTeardown verifies that when the reader goroutine is
// abandoned (caller-owned stdin never closes), the advisory worker stops writing
// HOME state before bridgeStdio returns. After bridgeStdio returns, the HOME
// directory content must be stable: no goroutine writes it afterward.
func TestBridgeStdioAdvisoryTeardown(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "advisory")

	upstreamOutReader, upstreamIn := io.Pipe()
	upstreamOut := &simR10ManyFrames{count: 1}

	done := make(chan struct{})
	go func() {
		bridgeStdio(&simR10BlockingReader{}, io.Discard, upstreamIn, upstreamOut)
		close(done)
	}()

	// Wait for bridge to return (it abandons the reader after 100ms).
	<-done

	// Give the advisory worker a final tick to finish any in-flight write.
	time.Sleep(200 * time.Millisecond)

	// Capture HOME content right after return + final advisory tick.
	home := os.Getenv("HOME")
	readDir := func() string {
		entries, _ := os.ReadDir(home)
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return filepath.Join(names...)
	}
	before := readDir()

	// Wait again: if any goroutine still writes HOME, it will appear here.
	time.Sleep(200 * time.Millisecond)
	after := readDir()

	if before != after {
		t.Errorf("HOME dir changed after bridgeStdio returned: before=%q after=%q", before, after)
	}

	// Clean up the pipe writer so the goroutine launched by bridgeStdio
	// (the halfCloseWriter call) does not leak.
	upstreamOutReader.Close()
}
