package app

import (
	"net"
	"sync"
	"testing"
	"time"
)

// transportShutdownListener hands connections to serveUnix from a test queue.
// Close unblocks its Accept independently of any pending handoff, modelling a
// listener closed while the acceptor is stuck delivering an accepted socket.
type transportShutdownListener struct {
	conns     chan net.Conn
	accepted  chan struct{}
	closed    chan struct{}
	closeOnce sync.Once
}

func newTransportShutdownListener() *transportShutdownListener {
	return &transportShutdownListener{
		conns:    make(chan net.Conn, unixMaxConns+8),
		accepted: make(chan struct{}, unixMaxConns+8),
		closed:   make(chan struct{}),
	}
}

func (l *transportShutdownListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		l.accepted <- struct{}{}
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *transportShutdownListener) Close() error {
	l.closeOnce.Do(func() { close(l.closed) })
	return nil
}

func (l *transportShutdownListener) Addr() net.Addr {
	return &net.UnixAddr{Name: "transport-shutdown-test", Net: "unix"}
}

// transportShutdownConn signals the first read-deadline arming, which happens
// after serveUnix has acquired a semaphore slot for the connection.
type transportShutdownConn struct {
	net.Conn
	started chan struct{}
	once    sync.Once
}

func (c *transportShutdownConn) SetReadDeadline(t time.Time) error {
	c.once.Do(func() { c.started <- struct{}{} })
	return c.Conn.SetReadDeadline(t)
}

// TestTransportUnixShutdownWithBlockedAcceptorHandoff reproduces the 64 active
// / 65th waiting / 66th queued / 67th handed-off state. The old acceptor blocked
// delivering connection 67, so closing the listener never ran its Accept error
// path and serveUnix hung while active clients refreshed their read deadlines.
func TestTransportUnixShutdownWithBlockedAcceptorHandoff(t *testing.T) {
	l := newTransportShutdownListener()
	started := make(chan struct{}, unixMaxConns+8)
	done := make(chan struct{})
	go func() {
		serveUnix(l, nil)
		close(done)
	}()

	var clients []net.Conn
	t.Cleanup(func() {
		_ = l.Close()
		for _, c := range clients {
			_ = c.Close()
		}
	})

	for i := 0; i < unixMaxConns; i++ {
		server, client := net.Pipe()
		clients = append(clients, client)
		l.conns <- &transportShutdownConn{Conn: server, started: started}
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatalf("serveUnix did not admit connection %d", i+1)
		}
		// Drain the accept notification; otherwise the saturation phase below
		// would observe stale signals from these 64 connections.
		<-l.accepted
	}

	// Semaphore is full. One connection is parked in the serve loop waiting for a
	// slot; fill the whole handoff queue and hand off one more, which is where a
	// blocking acceptor stops observing listener closure.
	for i := 0; i < unixMaxConns+2; i++ {
		server, client := net.Pipe()
		clients = append(clients, client)
		l.conns <- server
		select {
		case <-l.accepted:
		case <-time.After(3 * time.Second):
			t.Fatalf("acceptor did not take queued connection %d", i+1)
		}
	}

	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("serveUnix did not stop after listener close with blocked acceptor handoff")
	}
}
