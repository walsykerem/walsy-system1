//go:build archive

package app

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Cross-process style: the audit lock file is created and rotation remains
// safe under concurrent openers.
func TestSimR5AuditRotationLock(t *testing.T) {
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

	const workers = 16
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

	if _, err := os.Stat(path + ".lock"); err != nil {
		t.Fatalf("audit lock file missing: %v", err)
	}
	st, err := os.Stat(path + ".1")
	if err != nil {
		t.Fatalf("archive missing: %v", err)
	}
	if st.Size() < int64(len(big)) {
		t.Fatalf("archive lost bytes: .1 size=%d, original=%d", st.Size(), len(big))
	}
}

// Archived FrameIDs must not stay in the in-memory dedup set after rotation.
func TestSimR5ReceiptFramesPrunedOnRotation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withReceiptCap(t, 1024)

	chain := loadReceiptChain()
	if chain == nil {
		t.Fatal("fresh chain did not load")
	}
	for i := 0; i < 20; i++ {
		if _, err := chain.appendReceipt(receipt{Event: "decision", FrameID: fmt.Sprintf("f%d", i)}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	if chain.frames["f0"] {
		t.Fatal("archived FrameID f0 retained in memory after rotation")
	}
	// Current-segment frame still present.
	last := fmt.Sprintf("f%d", 19)
	if !chain.frames[last] {
		t.Fatalf("current FrameID %s missing after rotation", last)
	}
}

// Repeated rotations keep the in-memory frame set bounded to the live segment.
func TestSimR5ReceiptFramesBoundedGrowth(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	withReceiptCap(t, 1024)

	chain := loadReceiptChain()
	if chain == nil {
		t.Fatal("fresh chain did not load")
	}
	for round := 0; round < 3; round++ {
		for i := 0; i < 10; i++ {
			id := fmt.Sprintf("r%d-f%d", round, i)
			if _, err := chain.appendReceipt(receipt{Event: "decision", FrameID: id}); err != nil {
				t.Fatalf("round %d append %d: %v", round, i, err)
			}
		}
	}
	// Only the last segment's frames should remain; first round's gone.
	if chain.frames["r0-f0"] {
		t.Fatal("frame from an archived segment retained in memory")
	}
	if !chain.frames["r2-f9"] {
		t.Fatal("frame from live segment missing")
	}
	if len(chain.frames) > 64 {
		t.Fatalf("in-memory frame set too large: %d", len(chain.frames))
	}
}
