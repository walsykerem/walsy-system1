//go:build archive

package app

import (
	"bytes"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type simR4BlockingWriter struct{}

func (simR4BlockingWriter) Write([]byte) (int, error) {
	select {}
}

func TestBridgeStdioChattyClientReturnsAfterUpstreamEOF(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "advisory")
	frame := []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n")
	done := make(chan struct{})
	go func() {
		bridgeStdio(endlessFrameReader{frame: frame}, io.Discard, io.Discard, bytes.NewReader(nil))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("bridgeStdio pinned by chatty client after upstream EOF")
	}
}

func TestBridgeStdioUpstreamWriteTimeoutReleasesBridge(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "advisory")
	frame := []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n")
	done := make(chan struct{})
	go func() {
		bridgeStdio(bytes.NewReader(frame), io.Discard, simR4BlockingWriter{}, bytes.NewReader(nil))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("bridgeStdio pinned by stalled upstream writer")
	}
}

type simR4TempErr struct{}

func (simR4TempErr) Error() string   { return "temporary accept error" }
func (simR4TempErr) Timeout() bool   { return true }
func (simR4TempErr) Temporary() bool { return true }

type simR4FlakyListener struct {
	net.Listener
	n atomic.Int32
}

func (l *simR4FlakyListener) Accept() (net.Conn, error) {
	if l.n.Add(1) == 1 {
		return nil, simR4TempErr{}
	}
	return l.Listener.Accept()
}

func TestSimR4AcceptTransientErrorRetries(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	done := make(chan struct{})
	go func() {
		serveUnix(&simR4FlakyListener{Listener: l}, nil)
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("serveUnix returned on a transient accept error")
	case <-time.After(400 * time.Millisecond):
	}
}

type simR4DeadlineConn struct {
	net.Conn
	mu    sync.Mutex
	count int
}

func (c *simR4DeadlineConn) SetReadDeadline(d time.Time) error {
	c.mu.Lock()
	c.count++
	c.mu.Unlock()
	return c.Conn.SetReadDeadline(d)
}

func (c *simR4DeadlineConn) arms() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.count
}

type simR4DeadlineListener struct {
	net.Listener
	conns chan *simR4DeadlineConn
}

func (l *simR4DeadlineListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	w := &simR4DeadlineConn{Conn: c}
	l.conns <- w
	return w, nil
}

func TestSimR4NoUpstreamRefreshesReadDeadline(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "advisory")
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	wl := &simR4DeadlineListener{Listener: l, conns: make(chan *simR4DeadlineConn, 1)}
	go serveUnix(wl, nil)

	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var srv *simR4DeadlineConn
	select {
	case srv = <-wl.conns:
	case <-time.After(3 * time.Second):
		t.Fatal("serveUnix did not accept client")
	}

	frame := []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n")
	for i := 0; i < 4; i++ {
		if _, err := c.Write(frame); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
		time.Sleep(120 * time.Millisecond)
	}
	if got := srv.arms(); got < 4 {
		t.Fatalf("client read deadline armed %d times for 4 frames", got)
	}
}
