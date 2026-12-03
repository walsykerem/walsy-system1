package app

import (
	"encoding/hex"
	"encoding/json"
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
