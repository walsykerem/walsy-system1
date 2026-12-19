package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestR4BraceExpansionHandlesQuotedAndEscapedSpaces(t *testing.T) {
	for _, body := range []string{
		`tee {a,"b c"}`, `tee {a,b\ c}`, `cp x{1..2} /tmp/`,
		`echo "don't" $HOME/x`,
		"echo \"it's\" `id`",
		`echo "it's" $(id)`,
	} {
		if !shellExpansion(body) {
			t.Errorf("shellExpansion(%q) = false, want true", body)
		}
	}
	for _, body := range []string{
		`echo "{a,b}"`, `echo 'x{a,b}'`, `echo "{}"`,
		`echo "don't \$HOME"`,
		`echo 'don'\''t $HOME'`,
	} {
		if shellExpansion(body) {
			t.Errorf("shellExpansion(%q) = true, want false", body)
		}
	}
}

func TestR4ReceiptFrameIDTypePrefixIsUnambiguous(t *testing.T) {
	numericString := frame{ID: json.RawMessage(`"42"`)}
	prefixedString := frame{ID: json.RawMessage(`"s:42"`)}
	number := frame{ID: json.RawMessage(`42`)}
	if receiptFrameID(numericString) == receiptFrameID(prefixedString) || receiptFrameID(number) == receiptFrameID(prefixedString) {
		t.Fatalf("frame ids collide: %q %q %q", receiptFrameID(number), receiptFrameID(numericString), receiptFrameID(prefixedString))
	}
}

func TestR4ProbeRejectsInvalidUTF8(t *testing.T) {
	if validSOProbeBody([]byte("{\"answers\":{\"a\":\"\xff\"}}")) {
		t.Fatal("invalid UTF-8 probe body accepted")
	}
	if !validSOProbeBody([]byte(`{"answers":{"probe":{"type":"choice","choice":"yes","confidence":0.9}}}`)) {
		t.Fatal("valid probe body rejected")
	}
}

func TestR4ReceiptHeaderWithoutArchiveRejected(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	c := &receiptChain{}
	for i := 0; i < 2; i++ {
		if _, err := c.appendReceipt(receipt{Event: "decision", FrameID: fmt.Sprintf("f%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	head, err := os.ReadFile(hp)
	if err != nil {
		t.Fatal(err)
	}
	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	forged := fmt.Sprintf("{\"base_seq\":1,\"base_head\":%q}\n", string(head[:len(head)-1]))
	if err := os.WriteFile(path, []byte(forged), 0600); err != nil {
		t.Fatal(err)
	}
	if got := loadReceiptChain(); got != nil {
		t.Fatalf("forged header without archive loaded as seq %d", got.seq)
	}
}

func TestR4ReceiptSidecarRejectsInvalidData(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(string) string
	}{
		{"torn prefix", func(s string) string { return s[:12] }},
		{"invalid hex", func(s string) string { return "z" + s[1:] }},
		{"wrong digest", func(s string) string {
			if s[0] == 'a' {
				return "b" + s[1:]
			}
			return "a" + s[1:]
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if err := os.Chmod(home, 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("HOME", home)
			c := &receiptChain{}
			if _, err := c.appendReceipt(receipt{Event: "decision"}); err != nil {
				t.Fatal(err)
			}
			hp, err := receiptHeadPath()
			if err != nil {
				t.Fatal(err)
			}
			recorded, err := os.ReadFile(hp)
			if err != nil {
				t.Fatal(err)
			}
			next := tc.mutate(string(recorded[:len(recorded)-1]))
			if err := os.WriteFile(hp, []byte(next+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if got := loadReceiptChain(); got != nil {
				t.Fatalf("invalid sidecar accepted, chain=%v", got)
			}
		})
	}
}

func TestR4ReceiptEvidenceRejectsSymlinkedStateRootBeforeMkdir(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	outside := filepath.Join(home, "outside")
	if err := os.Mkdir(outside, 0700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(home, routerDir)
	if err := os.Symlink(outside, root); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(outside, "receipt.chain")
	if err := os.WriteFile(store, []byte("chain"), 0600); err != nil {
		t.Fatal(err)
	}
	evidence := filepath.Join(root, "evidence", "receipt.chain")
	if err := linkReceiptEvidence(store, evidence); err == nil {
		t.Fatal("symlinked state root accepted")
	}
	if _, err := os.Stat(filepath.Join(outside, "evidence")); !os.IsNotExist(err) {
		t.Fatalf("evidence dir created through symlink: %v", err)
	}
}
