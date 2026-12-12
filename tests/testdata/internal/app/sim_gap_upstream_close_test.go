//go:build archive

package app

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

// uxsRecordCloseConn records the full Close of a dialed upstream conn while
// delegating CloseWrite so the proxy's half-close reaches the peer, like the
// *net.UnixConn the real dial returns.
type uxsRecordCloseConn struct {
	net.Conn
	once   sync.Once
	closed chan struct{}
}

func (c *uxsRecordCloseConn) CloseWrite() error {
	if uc, ok := c.Conn.(*net.UnixConn); ok {
		return uc.CloseWrite()
	}
	return nil
}

func (c *uxsRecordCloseConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

// uxsSocketpair returns a connected unix stream pair. net.Pipe cannot model a
// half-close (its Close tears down both directions), so the upstream side uses
// a real socketpair.
func uxsSocketpair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	wrap := func(fd int) net.Conn {
		f := os.NewFile(uintptr(fd), "uxs-pair")
		c, err := net.FileConn(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	return wrap(fds[0]), wrap(fds[1])
}

// TestSimGapUpstreamCloseOnBridgeReturn proves serveUnix releases the dialed
// upstream fd once bridgeStdio returns, and that a client CloseWrite still
// drains to a clean EOF instead of a broken pipe.
func TestSimGapUpstreamCloseOnBridgeReturn(t *testing.T) {
	uxs_env(t)
	// Darwin caps sun_path at 104 bytes; t.TempDir() embeds the long test name.
	dir, err := os.MkdirTemp("", "uxs")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "s.sock")
	l, err := listenUnix(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	frame := []byte(`{"jsonrpc":"2.0","id":1,"method":"resources/list"}` + "\n")
	closed := make(chan struct{})
	dial := func() (net.Conn, error) {
		up, peer := uxsSocketpair(t)
		go func() {
			defer peer.Close()
			br := bufio.NewReader(peer)
			if _, err := readFrame(br); err != nil {
				return
			}
			if _, err := peer.Write(frame); err != nil {
				return
			}
			// Drain until the proxy's CloseWrite, then close so the bridge's
			// upstream read loop sees EOF and bridgeStdio returns.
			for {
				if _, err := readFrame(br); err != nil {
					return
				}
			}
		}()
		return &uxsRecordCloseConn{Conn: up, closed: closed}, nil
	}
	go serveUnix(l, dial)

	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write(frame); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(frame))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, frame) {
		t.Fatalf("echo mismatch: %q", got)
	}
	uc, ok := c.(*net.UnixConn)
	if !ok {
		t.Fatalf("client conn type %T, want *net.UnixConn", c)
	}
	if err := uc.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if rest, err := io.ReadAll(c); err != nil || len(rest) != 0 {
		t.Fatalf("drain after CloseWrite = %q, %v; want clean EOF", rest, err)
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("upstream conn was not closed after bridgeStdio returned")
	}
}
