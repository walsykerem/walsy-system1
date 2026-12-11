//go:build archive

package app

import (
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

// signalingListener reports each successful Accept so tests can wait until
// serveUnix has started handlers for every connection before closing the
// listener.
type signalingListener struct {
	net.Listener
	accepted chan struct{}
}

func (l *signalingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.accepted <- struct{}{}
	}
	return c, err
}

// TestServeUnixCloseWithFullSemaphore verifies that closing the listener
// unblocks the serve loop even when unixMaxConns sessions hold its semaphore.
// The old loop parked on a blocking sem send and never reached Accept, so
// shutdown hung and handlers leaked.
func TestServeUnixCloseWithFullSemaphore(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sl := &signalingListener{Listener: l, accepted: make(chan struct{}, unixMaxConns+2)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveUnix(sl, nil) // no upstream: handlers block reading their client
	}()

	var conns [unixMaxConns]net.Conn
	for i := range conns {
		c, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		conns[i] = c
		select {
		case <-sl.accepted:
		case <-time.After(3 * time.Second):
			t.Fatalf("serveUnix did not accept connection %d", i+1)
		}
	}

	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("serveUnix did not exit within 3s after listener close")
	}
	for _, c := range conns {
		_ = c.Close()
	}
}

// TestServeUnixDialFailureDrainsSlowClientWrite verifies that a client writing
// more than the socket buffer in chunks over >100ms gets a clean EOF when the
// upstream dial fails, not an ECONNRESET. The old 100ms drain deadline closed
// the connection while a slow write was still in flight.
func TestServeUnixDialFailureDrainsSlowClientWrite(t *testing.T) {
	path := gapTransportSocketPath(t, "dial-fail-slow.sock")
	l, err := listenUnix(path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveUnix(l, func() (net.Conn, error) { return nil, errors.New("dial failed") })
	}()
	defer func() {
		_ = l.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("serveUnix did not stop after listener close")
		}
	}()

	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	// Write a large payload in small chunks paced to exceed the old 100ms
	// deadline; the server's drain stays alive through the whole write.
	const payloadSize = 1 << 20
	const chunkSize = 4096
	payload := make([]byte, payloadSize)
	for i := range payload {
		payload[i] = 'x'
	}
	slowDone := make(chan error, 1)
	go func() {
		for off := 0; off < len(payload); off += chunkSize {
			end := off + chunkSize
			if end > len(payload) {
				end = len(payload)
			}
			if _, err := c.Write(payload[off:end]); err != nil {
				slowDone <- err
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		slowDone <- nil
	}()

	select {
	case err := <-slowDone:
		if err != nil {
			t.Fatalf("slow client write: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("slow write did not complete")
	}

	if err := c.(*net.UnixConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 1)
	n, err := c.Read(buf)
	if n != 0 || err != io.EOF {
		t.Fatalf("dial failure reply: n=%d err=%v, want 0 and io.EOF", n, err)
	}

	// A second connection must also get clean EOF: no ECONNRESET from a
	// premature close while data was in flight.
	c2, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	if err := c2.(*net.UnixConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	_ = c2.SetReadDeadline(time.Now().Add(3 * time.Second))
	n2, err := c2.Read(buf)
	if n2 != 0 || err != io.EOF {
		t.Fatalf("second connection: n=%d err=%v, want 0 and io.EOF", n2, err)
	}
}
