package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReceiptRejectsMissingSidecarOnTwoRecordChain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := &receiptChain{}
	for i := 0; i < 2; i++ {
		if _, err := c.appendReceipt(receipt{Event: "decision"}); err != nil {
			t.Fatal(err)
		}
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(hp); err != nil {
		t.Fatal(err)
	}
	if got := loadReceiptChain(); got != nil {
		t.Fatalf("missing sidecar on 2-record chain accepted as seq %d", got.seq)
	}
}

func TestReceiptRejectsMissingSidecarOnHeaderOnlySegment(t *testing.T) {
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
	header, err := receiptSegmentHeader(4, bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeReceiptSegment(path, header); err != nil {
		t.Fatal(err)
	}
	if got := loadReceiptChain(); got != nil {
		t.Fatalf("missing sidecar on header-only segment accepted as seq %d", got.seq)
	}
}

func TestReceiptRejectsInjectedFieldOnStoredLine(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := &receiptChain{}
	if _, err := c.appendReceipt(receipt{Event: "decision"}); err != nil {
		t.Fatal(err)
	}
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	trimmed := bytes.TrimRight(raw, "\n")
	end := bytes.LastIndexByte(trimmed, '}')
	if end < 0 {
		t.Fatalf("stored line has no object end: %q", raw)
	}
	forged := append(append(append([]byte{}, trimmed[:end]...), []byte(`,"injected":true`)...), trimmed[end:]...)
	forged = append(forged, '\n')
	if err := os.WriteFile(path, forged, 0600); err != nil {
		t.Fatal(err)
	}
	if got := loadReceiptChain(); got != nil {
		t.Fatalf("stored line with injected unknown field verified as seq %d", got.seq)
	}
}

func TestReceiptFrameIDKeepsFractionalNumbersDistinct(t *testing.T) {
	cases := []string{"42", "1.5", "1e2", `"req-1"`}
	seen := map[string]bool{}
	for _, id := range cases {
		got := receiptFrameID(frame{ID: json.RawMessage(id)})
		if seen[got] {
			t.Fatalf("frame id %s collided on %q", id, got)
		}
		seen[got] = true
	}
	if got := receiptFrameID(frame{ID: json.RawMessage("1.5")}); got != "1.5" {
		t.Fatalf("fractional frame id = %q, want 1.5", got)
	}
}

func TestRouterLatencyMedianAveragesMiddlePair(t *testing.T) {
	b := routerBreaker{latencyCount: 2}
	b.latencies[0] = 10 * time.Millisecond
	b.latencies[1] = 1500 * time.Millisecond
	if got, want := b.latencyMedian(), 755*time.Millisecond; got != want {
		t.Fatalf("median of two samples = %v, want %v", got, want)
	}
}

func TestAuditReceiptHeadSymlinkRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := &receiptChain{}
	if _, err := c.appendReceipt(receipt{Event: "decision"}); err != nil {
		t.Fatal(err)
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other")
	if err := os.WriteFile(other, []byte("0000000000000000000000000000000000000000000000000000000000000000\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(hp); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, hp); err != nil {
		t.Fatal(err)
	}
	if got := loadReceiptChain(); got != nil {
		t.Fatalf("symlink sidecar accepted as seq %d", got.seq)
	}
}

func TestAuditRMRFDirectoryFlagged(t *testing.T) {
	targets, ok := commandWriteTargets("rm -rf /tmp/guard-dir")
	if !ok || len(targets) != 1 || targets[0] != directoryWritePrefix+"/tmp/guard-dir" {
		t.Fatalf("rm -rf targets = %v,%v want directory prefix", targets, ok)
	}
	targets, ok = commandWriteTargets("rm /tmp/guard-file")
	if !ok || len(targets) != 1 || targets[0] != "/tmp/guard-file" {
		t.Fatalf("rm targets = %v,%v want plain file", targets, ok)
	}
}
