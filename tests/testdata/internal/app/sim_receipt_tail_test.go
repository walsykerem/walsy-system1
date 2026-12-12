//go:build archive

package app

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// rewriteStore replaces the store bytes while keeping the head sidecar as-is.
func rewriteStore(t *testing.T, raw []byte) {
	t.Helper()
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func readStore(t *testing.T) []byte {
	t.Helper()
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// A complete tail that lost its newline plus a stale but well-formed head is
// an integrity failure: the tail parses, so the store must not be rewritten.
func TestLoadReceiptChainKeepsBytesOnStaleHeadWithNewlineMissingTail(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	chain := &receiptChain{}
	for i := 0; i < 2; i++ {
		if _, err := chain.appendReceipt(receipt{Event: "test"}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	full := readStore(t)
	want := bytes.TrimSuffix(full, []byte("\n"))
	rewriteStore(t, want)

	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hp, []byte(strings.Repeat("ab", 32)), 0600); err != nil {
		t.Fatal(err)
	}

	if loadReceiptChain() != nil {
		t.Fatal("stale head with a parseable tail must fail closed")
	}
	if got := readStore(t); !bytes.Equal(got, want) {
		t.Fatalf("stale-head store was rewritten: got %q want %q", got, want)
	}
}

// A kill mid-write leaves an unterminated, unparseable line: only then is the
// tail cut back to the last complete line.
func TestLoadReceiptChainTruncatesTornJSONTail(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	chain := &receiptChain{}
	if _, err := chain.appendReceipt(receipt{Event: "test"}); err != nil {
		t.Fatal(err)
	}
	complete := readStore(t)
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"broken":`); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	got := loadReceiptChain()
	if got == nil || got.seq != 1 {
		t.Fatalf("torn tail should truncate to the complete line, got %v", got)
	}
	if after := readStore(t); !bytes.Equal(after, complete) {
		t.Fatalf("torn tail not truncated cleanly: got %q want %q", after, complete)
	}
}

// A complete final record missing only its newline is valid and must be kept
// and terminated, so the next append cannot splice onto it.
func TestLoadReceiptChainTerminatesValidTailMissingNewline(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	chain := &receiptChain{}
	for i := 0; i < 2; i++ {
		if _, err := chain.appendReceipt(receipt{Event: "test"}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	full := readStore(t)
	rewriteStore(t, bytes.TrimSuffix(full, []byte("\n")))

	got := loadReceiptChain()
	if got == nil || got.seq != 2 {
		t.Fatalf("valid newline-less tail should load, got %v", got)
	}
	if after := readStore(t); !bytes.Equal(after, full) {
		t.Fatalf("valid tail not terminated: got %q want %q", after, full)
	}
}
