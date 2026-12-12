//go:build archive

package app

import (
	"bytes"
	"encoding/hex"
	"os"
	"testing"
)

// A stamp change may be an in-place edit of the cached prefix. Appending must
// reverify the whole store, not trust the cached head for unread bytes.
func TestSimReceiptStampChangeReverifiesPrefix(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	chain := &receiptChain{}
	if _, err := chain.appendReceipt(receipt{Event: "decision", Decision: decPin}); err != nil {
		t.Fatal(err)
	}
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	// External append built on the original head, then an in-place edit of an
	// earlier line with the same byte length: size grows, so a suffix-only
	// check would accept it and produce a chain a cold load rejects.
	r2 := receipt{Seq: 2, Prev: hex.EncodeToString(chain.head), Event: "decision", ResponseID: "none"}
	body2, err := canonicalJSON(r2)
	if err != nil {
		t.Fatal(err)
	}
	edited := bytes.Replace(before, []byte(`"event":"decision"`), []byte(`"event":"testxxxx"`), 1)
	if bytes.Equal(edited, before) {
		t.Fatal("test edit did not change the store")
	}
	tampered := append(edited, append(body2, '\n')...)
	if err := os.WriteFile(path, tampered, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := chain.appendReceipt(receipt{Event: "decision", Decision: decPin}); err == nil {
		t.Fatal("append accepted a store whose cached prefix was edited in place")
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, tampered) {
		t.Fatalf("rejected append modified the store: %q err=%v", after, err)
	}

	// A genuine external append must still work after full reverification.
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	fresh := loadReceiptChain()
	if fresh == nil || fresh.seq != 1 {
		t.Fatalf("fresh reload seq=%v", fresh)
	}
	if _, err := fresh.appendReceipt(receipt{Event: "decision", Decision: decPass}); err != nil {
		t.Fatalf("append after genuine external append: %v", err)
	}
	if got := loadReceiptChain(); got == nil || got.seq != 2 {
		t.Fatalf("reload seq=%v, want 2", got)
	}
}
