//go:build archive

package app

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Concurrent openers must not race the 8 MiB rotation: the archive keeps its
// bytes and no opener truncates a descriptor that was already renamed.
func TestSimR4AuditRotationPreservesArchive(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, routerDir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, routerAuditName)
	big := make([]byte, routerAuditMaxBytes+32)
	for i := range big {
		big[i] = 'x'
	}
	if err := os.WriteFile(path, big, 0600); err != nil {
		t.Fatal(err)
	}

	const workers = 32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			f, err := openAuditFile(path)
			if err == nil {
				f.Close()
			}
		}()
	}
	close(start)
	wg.Wait()

	st, err := os.Stat(path + ".1")
	if err != nil {
		t.Fatalf("archive missing: %v", err)
	}
	if st.Size() < int64(len(big)) {
		t.Fatalf("archive lost bytes: .1 size=%d, original=%d", st.Size(), len(big))
	}
}

// A tail-verified frame from another writer must enter c.frames; otherwise a
// later stable-stamp append chains a second decision point for that frame.
func TestSimR4ReceiptDedupAfterTail(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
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
	c := loadReceiptChain()
	if c == nil {
		t.Fatal("fresh chain did not load")
	}
	if _, err := c.appendReceipt(receipt{Event: "decision", FrameID: "f1"}); err != nil {
		t.Fatal(err)
	}

	r := receipt{Seq: c.seq + 1, Prev: hex.EncodeToString(c.head), Event: "decision",
		FrameID: "f2", ResponseID: "none"}
	body, err := canonicalJSON(r)
	if err != nil {
		t.Fatal(err)
	}
	sum := chainHash(c.head, body)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(append(body, '\n')); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hp, []byte(hex.EncodeToString(sum[:])+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	if _, err := c.appendReceipt(receipt{Event: "outbound_response", FrameID: "f2"}); err != nil {
		t.Fatal(err)
	}
	if c.seq != 1 {
		t.Fatalf("mirror of f2 not suppressed: seq=%d", c.seq)
	}
	if _, err := c.appendReceipt(receipt{Event: "decision", FrameID: "f3"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.appendReceipt(receipt{Event: "outbound_response", FrameID: "f2"}); err != nil {
		t.Fatal(err)
	}
	if c.seq != 3 {
		t.Fatalf("duplicate decision point chained: seq=%d want 3", c.seq)
	}
}
