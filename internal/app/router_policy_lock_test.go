package app

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestRouterPolicyLockAuditAcquisitionBounded proves a foreign flock holder
// cannot park audit callers forever. O_NONBLOCK on the lock file only bounds
// open(2); flock(2) itself used to block while auditFileMu was held, so both
// this caller and every other audit caller in the process hung.
func TestRouterPolicyLockAuditAcquisitionBounded(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, routerAuditName)
	lf, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
		_ = lf.Close()
	}()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}

	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { errs <- appendAuditLine(path, []byte(`{"event":"held"}`)) }()
	}
	for i := 0; i < 2; i++ {
		select {
		case err := <-errs:
			if err == nil {
				t.Fatal("appendAuditLine succeeded while a foreign flock was held")
			}
			if !strings.Contains(err.Error(), "audit lock timeout") {
				t.Fatalf("appendAuditLine error = %v, want bounded audit lock timeout", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("appendAuditLine blocked while a foreign flock was held")
		}
	}
}

// TestRouterPolicyLockTimeoutReturnsFromRouterAudit proves the bounded lock
// failure returns to the decision path, which routes every append error to
// warnAuditUnavailable instead of blocking or silently dropping the row.
func TestRouterPolicyLockTimeoutReturnsFromRouterAudit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	auditDirForget(dir)
	t.Cleanup(func() { auditDirForget(dir) })
	auditDir := filepath.Join(dir, routerDir)
	if err := os.MkdirAll(auditDir, 0700); err != nil {
		t.Fatal(err)
	}
	lf, err := os.OpenFile(filepath.Join(auditDir, routerAuditName+".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
		_ = lf.Close()
	}()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		routerAudit("decision")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("routerAudit blocked while a foreign audit flock was held")
	}
}
