package app

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func withReceiptCap(t *testing.T, cap int64) {
	t.Helper()
	old := maxReceiptStoreBytes
	maxReceiptStoreBytes = cap
	t.Cleanup(func() { maxReceiptStoreBytes = old })
}

// Rotation must keep seq/head/verification continuous and leave the evidence
// hard link pointing at the live store, so later appends still work.
func TestSimReceiptRotationPreservesChain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withReceiptCap(t, 4096)

	chain := loadReceiptChain()
	if chain == nil {
		t.Fatal("fresh chain should load")
	}
	const n = 40
	var head string
	for i := 1; i <= n; i++ {
		h, err := chain.appendReceipt(receipt{Event: "decision", FrameID: fmt.Sprintf("f%d", i)})
		if err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
		head = h
	}

	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() > maxReceiptStoreBytes {
		t.Fatalf("live store %d bytes exceeds cap %d", st.Size(), maxReceiptStoreBytes)
	}

	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	archives := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".archive") {
			archives++
		}
	}
	if archives == 0 {
		t.Fatal("store crossed the cap but no segment was archived")
	}

	// The whole store, header included, verifies and still ends at seq n/head.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	vc := verifyReceiptChain(raw, true)
	if vc == nil || vc.seq != n || hex.EncodeToString(vc.head) != head {
		t.Fatalf("verify after rotation: got %v want seq=%d head=%s", vc, n, head)
	}

	// The evidence path must still be a hard link to the live store inode.
	ev, err := receiptPath()
	if err != nil {
		t.Fatal(err)
	}
	es, err := os.Lstat(ev)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(st, es) {
		t.Fatal("evidence path no longer hard-links the live store")
	}

	// A fresh process reloads and appends past the rotation without a seq reset.
	reloaded := loadReceiptChain()
	if reloaded == nil || reloaded.seq != n {
		t.Fatalf("reload seq=%v want %d", reloaded, n)
	}
	next, err := reloaded.appendReceipt(receipt{Event: "decision", FrameID: "after-rotation"})
	if err != nil {
		t.Fatalf("append after reload: %v", err)
	}
	final := loadReceiptChain()
	if final == nil || final.seq != n+1 || hex.EncodeToString(final.head) != next {
		t.Fatalf("final reload seq=%v want %d", final, n+1)
	}
}

// The head sidecar must stay the newest digest across rotations.
func TestSimReceiptRotationHeadConsistent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withReceiptCap(t, 2048)

	chain := loadReceiptChain()
	if chain == nil {
		t.Fatal("fresh chain should load")
	}
	const n = 20
	var head string
	for i := 1; i <= n; i++ {
		h, err := chain.appendReceipt(receipt{Event: "decision", FrameID: fmt.Sprintf("h%d", i)})
		if err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
		head = h
	}

	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	rec, err := os.ReadFile(hp)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(rec)) != head {
		t.Fatalf("head sidecar %q != newest digest %q", strings.TrimSpace(string(rec)), head)
	}

	reloaded := loadReceiptChain()
	if reloaded == nil || reloaded.seq != n || hex.EncodeToString(reloaded.head) != head {
		t.Fatalf("reload seq=%v head does not match sidecar", reloaded)
	}
}

// An oversized or corrupt store must be refused with a bounded read, leaving
// the bytes untouched (no silent truncate, no whole-file allocation).
func TestSimReceiptOversizedStoreBoundedFailClosed(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withReceiptCap(t, 64)

	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}

	oversized := bytes.Repeat([]byte("x"), int(maxReceiptStoreBytes)+16)
	if err := os.WriteFile(path, oversized, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hp, []byte("deadbeef\n"), 0600); err != nil {
		t.Fatal(err)
	}
	before := receiptStoreReadBytes.Load()
	if loadReceiptChain() != nil {
		t.Fatal("oversized store must fail closed")
	}
	if got := receiptStoreReadBytes.Load() - before; got > maxReceiptStoreBytes+1 {
		t.Fatalf("oversized load read %d bytes, bound is %d", got, maxReceiptStoreBytes+1)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, oversized) {
		t.Fatal("oversized store was modified instead of left intact")
	}

	// A populated but non-chain store is corrupt evidence: fail closed, intact.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	garbage := []byte("{\"nope\":true}\n")
	if err := os.WriteFile(path, garbage, 0600); err != nil {
		t.Fatal(err)
	}
	if loadReceiptChain() != nil {
		t.Fatal("corrupt store must fail closed")
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, garbage) {
		t.Fatalf("corrupt store was modified: %q err=%v", after, err)
	}
}
