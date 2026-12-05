package app

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestSimR8AuditAppendHoldsLock proves appendAuditLine keeps the audit flock
// across its write: a competing opener holding the lock blocks the append, so no
// rotation can land between the open and the append. Without the lock the row
// could be written to an inode that a competing rotation has already replaced.
func TestSimR8AuditAppendHoldsLock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, routerAuditName)
	if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// A competing opener takes the same cross-process lock first.
	lf, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- appendAuditLine(path, []byte(`{"event":"sim_r8"}`)) }()

	select {
	case err := <-done:
		t.Fatalf("append completed while a competing opener held the lock: %v", err)
	case <-time.After(200 * time.Millisecond):
	}

	// Release the competing lock; the append must now proceed and land the row.
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("appendAuditLine: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "sim_r8") {
		t.Fatalf("appended row missing from live audit: %q", data)
	}
}
