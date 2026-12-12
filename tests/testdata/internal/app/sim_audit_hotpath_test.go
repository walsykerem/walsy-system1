//go:build archive

package app

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestSimAuditHotpath pins the syscall-trimmed relay audit writer to its
// contract: allowlist + redaction on disk, 0600 mode, synchronous visibility,
// a FIFO that neither stalls the writer nor receives a row, and a cache that
// follows HOME.
func TestSimAuditHotpath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, routerDir, routerAuditName)
	secret := "sk-secret leaked value" // space makes routerSafeField reject it

	routerAudit("relay_frame", "phase", "client", "method", "tools/call", "status", "ok", "count", "7", "bucket", secret, "unknown", secret)

	data, err := os.ReadFile(path) // no sleep: the row must already be on disk
	if err != nil {
		t.Fatalf("read audit: %v", err)
	}
	if strings.Contains(string(data), secret) {
		t.Fatalf("redaction leak: %s", data)
	}
	if !strings.Contains(string(data), `"method":"tools/call"`) || !strings.Contains(string(data), `"phase":"client"`) {
		t.Fatalf("allowlisted fields missing: %s", data)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0600 {
		t.Fatalf("audit mode = %o, want 600", st.Mode().Perm())
	}

	// A FIFO at the audit path must not block the relay writer and must not
	// receive a row.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Skipf("mkfifo unsupported here: %v", err)
	}
	done := make(chan struct{})
	go func() {
		routerAudit("relay_frame", "phase", "server", "method", "ping", "status", "ok", "count", "1")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("audit write blocked on FIFO")
	}
	if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("fifo path changed: %v %v", fi, err)
	}

	// A new HOME must invalidate the cached directory and be used.
	home2 := t.TempDir()
	t.Setenv("HOME", home2)
	routerAudit("relay_frame", "phase", "client", "method", "ping", "status", "ok", "count", "1")
	path2 := filepath.Join(home2, routerDir, routerAuditName)
	if data, err := os.ReadFile(path2); err != nil || !strings.Contains(string(data), `"method":"ping"`) {
		t.Fatalf("new HOME not audited: %v %s", err, data)
	}
}
