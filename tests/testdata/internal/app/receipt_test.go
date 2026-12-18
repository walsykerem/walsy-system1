package app

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A populated chain truncated in place must fail closed, not restart at seq 1.
func TestLoadReceiptChainRejectsTruncatedPopulatedStore(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	c := loadReceiptChain()
	if c == nil {
		t.Fatal("fresh chain should load")
	}
	if _, err := c.appendReceipt(receipt{Event: "test"}); err != nil {
		t.Fatalf("append: %v", err)
	}

	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	if loadReceiptChain() != nil {
		t.Fatal("truncated populated store must fail closed")
	}
}

// A torn tail must not truncate a chain that already fails verification.
func TestLoadReceiptChainKeepsBytesWhenTornTailFollowsBrokenChain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	c := loadReceiptChain()
	if c == nil {
		t.Fatal("fresh chain should load")
	}
	if _, err := c.appendReceipt(receipt{Event: "test"}); err != nil {
		t.Fatalf("append: %v", err)
	}
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	valid, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tampered := append(append([]byte(nil), valid...), []byte(`{"seq":`)...)
	if err := os.WriteFile(path, tampered, 0600); err != nil {
		t.Fatal(err)
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hp, []byte(strings.Repeat("0", 64)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if loadReceiptChain() != nil {
		t.Fatal("broken chain with torn tail must fail closed")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(tampered) {
		t.Fatalf("failed load rewrote store: got %q want %q", after, tampered)
	}
}

// A store that never received a completed append is still a fresh chain.
func TestLoadReceiptChainAcceptsInitialEmptyStore(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if loadReceiptChain() == nil {
		t.Fatal("initial empty store should load as a fresh chain")
	}
	// A symlink planted at the store path must not redirect the receipt chain.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(filepath.Dir(path), "symlink-target")
	if err := os.WriteFile(target, []byte("foreign"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	// A torn tail (no trailing newline) triggers the repair-truncate path; it
	// must refuse the symlink instead of truncating the planted target.
	if loadReceiptChain() != nil {
		t.Fatal("symlinked store must not load")
	}
	if raw, err := os.ReadFile(target); err != nil || string(raw) != "foreign" {
		t.Fatalf("load truncate followed the symlink: %q err=%v", raw, err)
	}
	if err := terminateReceiptLine(path); err == nil {
		t.Fatal("terminate must refuse a symlinked store, not follow it")
	}
	if raw, err := os.ReadFile(target); err != nil || string(raw) != "foreign" {
		t.Fatalf("terminate followed the symlink: %q err=%v", raw, err)
	}
	if _, err := (&receiptChain{}).appendReceipt(receipt{Event: "test"}); err == nil {
		t.Fatal("append must refuse a symlinked store, not follow it")
	}

	// A symlinked store holding a valid chain must not be read through.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := (&receiptChain{}).appendReceipt(receipt{Event: "test"}); err != nil {
		t.Fatalf("append valid chain: %v", err)
	}
	valid, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	validTarget := filepath.Join(filepath.Dir(path), "valid-target")
	if err := os.WriteFile(validTarget, valid, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(validTarget, path); err != nil {
		t.Fatal(err)
	}
	if loadReceiptChain() != nil {
		t.Fatal("valid symlinked store must not load through")
	}
	if raw, err := os.ReadFile(validTarget); err != nil || string(raw) != string(valid) {
		t.Fatalf("valid symlink target changed: %q err=%v", raw, err)
	}

	// A populated store with no newline and an unverifiable line has no
	// complete prefix to keep; it must fail closed byte-identical, not truncate.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	before := []byte(`{"broken":true` + "\x00\x01")
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	if loadReceiptChain() != nil {
		t.Fatal("unverifiable populated store must fail closed")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("unverifiable populated store was truncated: %q", after)
	}

	// A FIFO planted at the store path must not hang startup: open is
	// non-blocking and the fstat rejects the non-regular inode.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Skipf("mkfifo unsupported here: %v", err)
	}
	done := make(chan *receiptChain, 1)
	go func() { done <- loadReceiptChain() }()
	select {
	case got := <-done:
		if got != nil {
			t.Fatal("FIFO store must not load as a receipt chain")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("loadReceiptChain blocked on a FIFO store")
	}
	st, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("FIFO store removed: %v", err)
	}
	if st.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("FIFO store was replaced, mode=%v", st.Mode())
	}

	// Every writer opens the same non-regular inode. A blocked writer open hangs
	// the daemon just like a blocked read, so each one must return by itself.
	writeWithin := func(name string, fn func() error) {
		errc := make(chan error, 1)
		go func() { errc <- fn() }()
		select {
		case err := <-errc:
			if err == nil {
				t.Fatalf("%s wrote through a FIFO store", name)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s blocked on a FIFO store", name)
		}
	}
	writeWithin("terminateReceiptLine", func() error { return terminateReceiptLine(path) })
	writeWithin("appendReceipt", func() error {
		_, err := (&receiptChain{}).appendReceipt(receipt{Event: "test"})
		return err
	})
	if st, err := os.Lstat(path); err != nil || st.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("writer replaced the FIFO store: %v %v", err, st)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	// With a reader holding the pipe open the opens succeed, so the regular-file
	// proof must be the fstat on the descriptor, not a FIFO-specific errno.
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Skipf("mkfifo unsupported here: %v", err)
	}
	reader, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	readHeld := func(name string, fn func() error) {
		if err := fn(); !errors.Is(err, errReceiptUnsafeFile) {
			t.Fatalf("%s accepted a FIFO store: %v", name, err)
		}
	}
	readHeld("terminateReceiptLine", func() error { return terminateReceiptLine(path) })
	readHeld("appendReceipt", func() error {
		_, err := (&receiptChain{}).appendReceipt(receipt{Event: "test"})
		return err
	})
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	// The cross-process lock is opened before the store is read, so a FIFO
	// planted at the lock path must not block a writer either.
	lockPath, err := receiptLockPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(lockPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(lockPath); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(lockPath, 0600); err != nil {
		t.Skipf("mkfifo unsupported here: %v", err)
	}
	writeWithin("withReceiptLock", func() error { return withReceiptLock(func() error { return nil }) })
	if st, err := os.Lstat(lockPath); err != nil || st.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("lock FIFO was replaced: %v %v", err, st)
	}

	// A store written by a build without the redacted evidence keys must stay
	// verifiable and appendable after the upgrade, not be dropped as tampering.
	t.Run("legacy lines survive the upgrade", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		path, err := receiptStorePath()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		var prev []byte
		var lines []string
		for i := 1; i <= 2; i++ {
			nonce := hex.EncodeToString([]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, byte(i)})
			body, err := canonicalJSON(legacyReceipt{
				Seq: i, Nonce: nonce, Prev: hex.EncodeToString(prev), Event: "decision",
				Decision: "pin", Reason: "so-admit", Method: "initialize", Bucket: "0.9",
				ResponseID: "none",
			})
			if err != nil {
				t.Fatal(err)
			}
			sum := chainHash(prev, body)
			prev = sum[:]
			lines = append(lines, string(body))
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		hp, err := receiptHeadPath()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(hp); !os.IsNotExist(err) {
			t.Fatalf("test setup: sidecar must be absent: %v", err)
		}
		c := loadReceiptChain()
		if c == nil {
			t.Fatal("a legacy store must load after the upgrade")
		}
		if c.seq != 2 {
			t.Fatalf("seq = %d, want 2", c.seq)
		}
		gotHead, err := os.ReadFile(hp)
		if err != nil {
			t.Fatalf("legacy load did not repair sidecar: %v", err)
		}
		if want := hex.EncodeToString(prev) + "\n"; string(gotHead) != want {
			t.Fatalf("repaired sidecar = %q, want %q", gotHead, want)
		}
		if _, err := c.appendReceipt(receipt{Event: "decision", Decision: decPin}); err != nil {
			t.Fatalf("append after legacy lines: %v", err)
		}
		if got := loadReceiptChain(); got == nil || got.seq != 3 {
			t.Fatalf("reloaded chain = %v, want seq 3", got)
		}
	})
}

// A tail dropped or rewritten at a line boundary still parses as a shorter,
// internally consistent chain: only the head sidecar records the newest line.
func TestLoadReceiptChainRejectsTailRollback(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	chain := &receiptChain{}
	for _, d := range []string{decPin, decPin} {
		if _, err := chain.appendReceipt(receipt{Event: "decision", Decision: d, Method: "tools/call"}); err != nil {
			t.Fatal(err)
		}
	}
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	write := func(lines []string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if got := loadReceiptChain(); got != nil {
			t.Fatalf("rolled-back chain loaded as seq %d", got.seq)
		}
	}
	write(lines[:1]) // newest receipt deleted
	var last receipt
	if err := json.Unmarshal([]byte(lines[1]), &last); err != nil {
		t.Fatal(err)
	}
	last.Decision = decPass
	body, err := canonicalJSON(last)
	if err != nil {
		t.Fatal(err)
	}
	write([]string{lines[0], string(body)}) // newest receipt rewritten
}

// A crash between the chain line write and the head sidecar update leaves the
// sidecar one line behind. The chain must keep loading and accept new receipts.
func TestLoadReceiptChainAcceptsStaleSidecarAfterInterruptedAppend(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := loadReceiptChain()
	if c == nil {
		t.Fatal("fresh chain should load")
	}
	for i := 0; i < 2; i++ {
		if _, err := c.appendReceipt(receipt{Event: "test"}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	var first receipt
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	body, err := canonicalJSON(first)
	if err != nil {
		t.Fatal(err)
	}
	sum := chainHash(nil, body)
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hp, []byte(hex.EncodeToString(sum[:])+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	reloaded := loadReceiptChain()
	if reloaded == nil {
		t.Fatal("stale sidecar one line behind must load after interrupted append")
	}
	if reloaded.seq != 2 {
		t.Fatalf("seq = %d, want 2", reloaded.seq)
	}
}

// A post-write failure (a foreign evidence file is refused) must leave the
// in-memory chain on the durable line, or the next append reuses its seq and
// the store stops loading.
func TestAppendReceiptAdvancesAfterPostWriteFailure(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	evidence, err := receiptPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(evidence), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(evidence, []byte("foreign\n"), 0600); err != nil {
		t.Fatal(err)
	}

	c := loadReceiptChain()
	if c == nil {
		t.Fatal("fresh chain should load")
	}
	if _, err := c.appendReceipt(receipt{Event: "test"}); err == nil {
		t.Fatal("foreign evidence file must fail the append")
	}
	if c.seq != 1 || len(c.head) == 0 {
		t.Fatalf("chain state = seq %d head %x, want the durable line counted", c.seq, c.head)
	}
	if _, err := c.appendReceipt(receipt{Event: "test"}); err == nil {
		t.Fatal("second append must fail on the same foreign file")
	}
	if loadReceiptChain() == nil {
		t.Fatal("store must stay loadable after a post-write failure")
	}
}

// A cached head must be discarded when another process appends to the store.
func TestAppendReceiptDetectsExternalAppend(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := &receiptChain{}
	if _, err := c.appendReceipt(receipt{Event: "decision", Decision: decPin}); err != nil {
		t.Fatal(err)
	}
	other := loadReceiptChain()
	if other == nil || other.seq != 1 {
		t.Fatalf("external chain seq = %v, want 1", other)
	}
	if _, err := other.appendReceipt(receipt{Event: "decision", Decision: decPass}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.appendReceipt(receipt{Event: "decision", Decision: decPin}); err != nil {
		t.Fatal(err)
	}
	got := loadReceiptChain()
	if got == nil || got.seq != 3 {
		t.Fatalf("chain seq = %v, want 3 after external append", got)
	}
}
