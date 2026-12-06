package app

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// lockUnixSocket takes the exclusive, non-blocking owner lock for path. The
// flock lives as long as the returned file, so a second daemon at the same
// socket path fails with an error naming the live owner instead of racing it.
func lockUnixSocket(path string) (*os.File, error) {
	lockPath := path + ".lock"
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("socket lock is not a regular file: %s", lockPath)
	}
	_ = f.Chmod(0600)
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		owner, _ := io.ReadAll(f)
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			msg := "socket lock held by a live daemon"
			if pid := strings.TrimSpace(string(owner)); pid != "" {
				msg += " (pid " + pid + ")"
			}
			return nil, fmt.Errorf("%s: %s", msg, lockPath)
		}
		return nil, err
	}
	_, _ = f.Seek(0, io.SeekStart)
	_ = f.Truncate(0)
	_, _ = f.WriteString(strconv.Itoa(os.Getpid()))
	return f, nil
}

// lockedUnixListener releases the socket-owner lock alongside the listener.
type lockedUnixListener struct {
	*net.UnixListener
	lock *os.File
}

// Close closes the socket and releases the owner lock so the next daemon can
// bind the same path.
func (l *lockedUnixListener) Close() error {
	err := l.UnixListener.Close()
	if lockErr := l.lock.Close(); err == nil {
		err = lockErr
	}
	return err
}

// listenUnix binds a unix socket with 0600 permissions. It refuses symlinks
// and live sockets, and removes only a genuinely stale socket file. The owner
// lock is taken first: while another daemon holds it this refuses without
// unlinking or binding, because a saturated live backlog can refuse a probe.
func listenUnix(path string) (net.Listener, error) {
	lock, err := lockUnixSocket(path)
	if err != nil {
		return nil, err
	}
	release := false
	defer func() {
		if !release {
			_ = lock.Close()
		}
	}()
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			return nil, &os.PathError{Op: "listen", Path: path, Err: os.ErrExist}
		}
		if st.Mode()&os.ModeSocket == 0 {
			return nil, &os.PathError{Op: "listen", Path: path, Err: os.ErrExist}
		}
		// A live listener answers a dial; only a refused dial proves the socket
		// stale. A timeout means a full backlog on a live daemon, so unlinking
		// here would split clients across two servers.
		c, err := net.DialTimeout("unix", path, 100_000_000)
		if err == nil {
			c.Close()
			return nil, &os.PathError{Op: "listen", Path: path, Err: os.ErrExist}
		}
		if !staleUnixSocket(err) {
			return nil, &os.PathError{Op: "listen", Path: path, Err: err}
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		l.Close()
		return nil, err
	}
	ul, ok := l.(*net.UnixListener)
	if !ok {
		l.Close()
		return nil, fmt.Errorf("unix listener type %T", l)
	}
	release = true
	return &lockedUnixListener{UnixListener: ul, lock: lock}, nil
}

// unixMaxConns caps concurrent served connections, so a burst of accepted
// sockets cannot spawn goroutines without bound. Beyond the cap, accepted
// sockets wait in the handoff queue; once that is full too, the acceptor
// closes the extra socket instead of blocking (a blocked acceptor could not
// observe listener closure, so shutdown hung).
const unixMaxConns = 64

// unixDialTimeout bounds one upstream dial: an unbounded dial parks one of the
// unixMaxConns slots (and the accept loop behind a full sem) forever.
const unixDialTimeout = 5 * time.Second

// armWriteDeadline bounds one client write. A client that sends frames but
// never reads blocks the bridge writer forever and pins one of the 64 unix
// slots (and its fds) until the process exits. Only sockets expose
// SetWriteDeadline; stdio keeps no write deadline and stays exempt.
func armWriteDeadline(w io.Writer, timeout time.Duration) {
	if c, ok := w.(interface{ SetWriteDeadline(time.Time) error }); ok {
		_ = c.SetWriteDeadline(time.Now().Add(timeout))
	}
}

// serveUnix accepts clients until the listener closes, at most unixMaxConns at
// once. dial supplies one upstream connection per client; nil is a transparent
// no-op (drain + EOF), never a 503 or a synthetic error frame.
func serveUnix(l net.Listener, dial func() (net.Conn, error)) {
	sem := make(chan struct{}, unixMaxConns)
	// accepted buffers connections the serve loop cannot take yet. Never block
	// the acceptor on this handoff: when the semaphore is full and this buffer
	// is full, extra accepted sockets are closed. Blocking here used to hide
	// listener closure from the acceptor and hang shutdown.
	accepted := make(chan net.Conn, unixMaxConns)
	done := make(chan struct{})
	acceptorDone := make(chan struct{})
	var doneOnce sync.Once
	signalDone := func() { doneOnce.Do(func() { close(done) }) }

	var mu sync.Mutex
	active := make(map[net.Conn]struct{})
	var handlers sync.WaitGroup

	go func() {
		defer close(acceptorDone)
		for {
			c, err := l.Accept()
			if err != nil {
				if ne, ok := err.(net.Error); ok && ne.Temporary() {
					time.Sleep(5 * time.Millisecond)
					continue
				}
				signalDone()
				return
			}
			select {
			case accepted <- c:
			default:
				_ = c.Close()
			}
		}
	}()

	closeActive := func() {
		mu.Lock()
		for c := range active {
			_ = c.Close()
		}
		mu.Unlock()
	}
	finish := func() {
		// The acceptor never blocks on a handoff now, so it is safe to wait
		// for it to leave Accept before draining every queued socket.
		<-acceptorDone
		for {
			select {
			case c := <-accepted:
				_ = c.Close()
			default:
				closeActive()
				handlers.Wait()
				return
			}
		}
	}

	for {
		var c net.Conn
		select {
		case sem <- struct{}{}:
			select {
			case c = <-accepted:
			case <-done:
				<-sem
				finish()
				return
			}
		case c = <-accepted:
			select {
			case sem <- struct{}{}:
			case <-done:
				_ = c.Close()
				finish()
				return
			}
		case <-done:
			finish()
			return
		}
		// Bound a silent client so a stalled frame cannot pin a slot forever.
		// Same 30s budget as the HTTP path; each connection gets its own clock.
		// SetReadDeadline leaves the write side free: the decision bridge
		// refreshes reads per frame, so a shared write clock would silently cut
		// off replies after 30s on a long-lived session.
		_ = c.SetReadDeadline(time.Now().Add(httpReadTimeout))
		mu.Lock()
		active[c] = struct{}{}
		mu.Unlock()
		handlers.Add(1)
		go func() {
			defer handlers.Done()
			defer func() { <-sem }()
			defer func() {
				mu.Lock()
				delete(active, c)
				mu.Unlock()
				_ = c.Close()
			}()
			if dial == nil {
				// No upstream stays a transparent no-op, but every frame still
				// passes the shared decision hook before it is discarded.
				d := newDecisionBridge()
				br := bufio.NewReader(c)
				for {
					_ = c.SetReadDeadline(time.Now().Add(httpReadTimeout))
					raw, err := readFrame(br)
					if err != nil {
						if err == io.EOF && len(raw) > 0 {
							_ = d.decideFrame(raw)
						}
						return
					}
					_ = d.decideFrame(raw)
				}
			}
			up, err := dial()
			if err != nil {
				// On unix sockets, half-close then drain so an in-flight client
				// Write cannot hit a closed socket: transparent EOF, no broken
				// pipe. Other conns keep the immediate passthrough close so a
				// dial failure frees the concurrency slot at once.
				if uc, ok := c.(*net.UnixConn); ok {
					_ = uc.CloseWrite()
					_ = c.SetReadDeadline(time.Now().Add(httpReadTimeout))
					_, _ = io.Copy(io.Discard, c)
				}
				return
			}
			defer up.Close()
			bridgeStdio(c, c, up, up)
		}()
	}
}

// staleUnixSocket reports whether a failed probe dial proves the socket file
// is dead. Only a refused dial does: a timeout means a live listener whose
// accept backlog is full, and unlinking it would split clients across servers.
func staleUnixSocket(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) }
