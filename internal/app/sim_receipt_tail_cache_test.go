package app

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// A second writer that only appended must be verified from the new suffix, not
// by reparsing the 200 lines already covered by the cached head.
func TestSimReceiptTailIncrementalAppend(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}

	var store []byte
	var prev []byte
	for i := 1; i <= 200; i++ {
		r := receipt{Seq: i, Prev: hex.EncodeToString(prev), Event: "decision",
			FrameID: fmt.Sprintf("f%d", i), ResponseID: "none"}
		body, err := canonicalJSON(r)
		if err != nil {
			t.Fatal(err)
		}
		sum := chainHash(prev, body)
		store = append(store, body...)
		store = append(store, '\n')
		prev = sum[:]
	}
	if err := os.WriteFile(path, store, 0600); err != nil {
		t.Fatal(err)
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hp, []byte(hex.EncodeToString(prev)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	chain := loadReceiptChain()
	if chain == nil || chain.seq != 200 {
		t.Fatalf("load chain seq=%v", chain)
	}

	// Another process appends record 201 and updates the sidecar. Only these
	// bytes are new; the cached head already covers the first 200.
	r201 := receipt{Seq: 201, Prev: hex.EncodeToString(prev), Event: "decision",
		FrameID: "f201", ResponseID: "none"}
	body201, err := canonicalJSON(r201)
	if err != nil {
		t.Fatal(err)
	}
	sum201 := chainHash(prev, body201)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(append(body201, '\n')); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hp, []byte(hex.EncodeToString(sum201[:])+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	before := receiptStoreReadBytes.Load()
	if _, err := chain.appendReceipt(receipt{Event: "decision", FrameID: "f202"}); err != nil {
		t.Fatal(err)
	}
	if got := receiptStoreReadBytes.Load() - before; got != int64(len(body201)+1) {
		t.Fatalf("append reread %d bytes, want only the %d-byte suffix", got, len(body201)+1)
	}
	if chain.seq != 202 {
		t.Fatalf("chain seq=%d, want 202", chain.seq)
	}

	// The whole store still verifies end to end.
	reloaded := loadReceiptChain()
	if reloaded == nil || reloaded.seq != 202 {
		t.Fatalf("reload seq=%v", reloaded)
	}
}
