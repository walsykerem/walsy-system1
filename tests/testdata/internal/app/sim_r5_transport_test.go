//go:build archive

package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type r5PartialDeadlineReader struct {
	mu   sync.Mutex
	data []byte
	sent bool
}

func (r *r5PartialDeadlineReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.sent {
		r.sent = true
		return copy(p, r.data), os.ErrDeadlineExceeded
	}
	return 0, os.ErrDeadlineExceeded
}

// Non-EOF read errors (deadlines) may carry a partial frame from readFrame.
// The bridge must discard that partial frame instead of forwarding/delivering
// it; EOF keeps its trailing-frame semantics.
func TestSimR5PartialFrameNonEOFNotForwarded(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "advisory")

	partial := []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)

	// client -> upstream: a partial client frame must not be forwarded.
	{
		var toUpstream bytes.Buffer
		clientIn := &r5PartialDeadlineReader{data: partial}
		bridgeStdio(clientIn, io.Discard, &toUpstream, bytes.NewReader(nil))
		if toUpstream.Len() != 0 {
			t.Fatalf("partial client frame forwarded: %q", toUpstream.Bytes())
		}
	}

	// upstream -> client: a partial server frame must not be delivered.
	{
		var toClient bytes.Buffer
		upstreamOut := &r5PartialDeadlineReader{data: partial}
		bridgeStdio(bytes.NewReader(nil), &toClient, io.Discard, upstreamOut)
		if toClient.Len() != 0 {
			t.Fatalf("partial server frame delivered: %q", toClient.Bytes())
		}
	}
}

// A dial failure drains the client with a short, finite deadline, so an open
// client (no CloseWrite) cannot hold a 64-cap slot for the full read timeout.
func TestSimR5DialFailureDrainShortDeadline(t *testing.T) {
	path := filepath.Join(os.TempDir(), fmt.Sprintf("ws1-r5-drain-%d.sock", os.Getpid()))
	os.Remove(path)
	l, err := listenUnix(path)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	defer l.Close()

	admittedCh := make(chan struct{}, unixMaxConns+1)
	go serveUnix(l, func() (net.Conn, error) {
		admittedCh <- struct{}{}
		return nil, errors.New("no upstream")
	})

	var clients []net.Conn
	defer func() {
		for _, c := range clients {
			c.Close()
		}
	}()
	for i := 0; i < unixMaxConns+1; i++ {
		c, err := net.Dial("unix", path)
		if err != nil {
			t.Fatalf("dial %d: %v", i, err)
		}
		clients = append(clients, c)
	}

	for i := 0; i < unixMaxConns; i++ {
		select {
		case <-admittedCh:
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d/%d sem slots admitted within 2s", i, unixMaxConns)
		}
	}
	select {
	case <-admittedCh:
		t.Fatalf("dial admitted beyond %d concurrent slots", unixMaxConns)
	case <-time.After(100 * time.Millisecond):
	}
	if uc, ok := clients[0].(*net.UnixConn); !ok {
		t.Fatalf("client 0 is %T, want *net.UnixConn", clients[0])
	} else if err := uc.CloseWrite(); err != nil {
		t.Fatalf("half-close client 0: %v", err)
	}
	select {
	case <-admittedCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("slot not drained after client half-close")
	}
}
