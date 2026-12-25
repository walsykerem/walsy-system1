package app

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestR21_2PersistedKeyRejectsWrongPinAndUnsignedRow(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	d := &decisionBridge{chain: &receiptChain{}, oraclePin: []byte("oracle-identity-pin")}
	d.emitReceiptDetailed(routeResult{Reason: "so-admit"}, "tools/call", "read_file", receiptDetails{FrameID: "f1"})

	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	kp, err := receiptLedgerKeyPath()
	if err != nil {
		t.Fatal(err)
	}
	key, err := readReceiptLedgerKey(kp)
	if err != nil || len(key) != 32 {
		t.Fatalf("ledger key len=%d err=%v", len(key), err)
	}
	if verifyReceiptChain(raw, true, key) == nil {
		t.Fatal("chain failed to verify with persisted key")
	}
	wrong := append([]byte(nil), key...)
	wrong[0] ^= 0xff
	if verifyReceiptChain(raw, true, wrong) != nil {
		t.Fatal("chain verified under wrong pin")
	}
	if verifyReceiptChain(raw, true, d.oraclePin) != nil {
		t.Fatal("chain verified under identity pin")
	}
	if verifyReceiptChain(raw, true) != nil {
		t.Fatal("chain verified without pin")
	}

	// Append an unsigned row continuing the same chain: load must fail closed.
	line := bytes.TrimSpace(raw)
	var prevBody []byte
	if i := bytes.IndexByte(line, '\n'); i >= 0 {
		prevBody = line[:i]
	} else {
		prevBody = line
	}
	head := chainHash(nil, prevBody)
	unsigned, err := canonicalJSON(legacyReceipt{
		Seq: 2, Nonce: strings.Repeat("0", 31) + "2", Prev: hex.EncodeToString(head[:]),
		Event: "decision", Decision: "pin", Reason: "so-admit", Method: "initialize",
		Bucket: "0.9", ResponseID: "none",
	})
	if err != nil {
		t.Fatal(err)
	}
	tampered := append(append([]byte(nil), raw...), append(unsigned, '\n')...)
	if err := os.WriteFile(path, tampered, 0600); err != nil {
		t.Fatal(err)
	}
	if c := loadReceiptChain(); c != nil {
		t.Fatalf("chain with unsigned row loaded: %+v", c)
	}
}

func TestR21_2FreshLedgerCreatesKeyAndAppendsFirstSignedRow(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := loadReceiptChain()
	if c == nil {
		t.Fatal("fresh ledger did not load")
	}
	if _, err := c.appendReceipt(receipt{Event: "decision", Decision: decPin}); err != nil {
		t.Fatalf("append first row: %v", err)
	}
	kp, err := receiptLedgerKeyPath()
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(kp)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0600 {
		t.Fatalf("key mode = %o, want 600", st.Mode().Perm())
	}
	key, err := readReceiptLedgerKey(kp)
	if err != nil || len(key) != 32 {
		t.Fatalf("key len=%d err=%v", len(key), err)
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
	var rec receipt
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Signature == "" {
		t.Fatal("first row has no signature")
	}
	if verifyReceiptChain(raw, true, key) == nil {
		t.Fatal("signed chain failed to verify with key")
	}
	if verifyReceiptChain(raw, true, []byte("wrong-pin-wrong-pin-wrong-pin-32")) != nil {
		t.Fatal("signed chain verified with wrong key")
	}
}

func TestR21_2MissingKeyFailsClosedWithoutTouchingStore(t *testing.T) {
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
	original := []byte(strings.Join(lines, "\n") + "\n")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hp, []byte(hex.EncodeToString(prev)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if c := loadReceiptChain(); c != nil {
		t.Fatalf("ledger without key loaded: %+v", c)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, original) {
		t.Fatal("failed load rewrote store bytes")
	}
	kp, err := receiptLedgerKeyPath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(kp); !os.IsNotExist(err) {
		t.Fatalf("failed load created key: %v", err)
	}
}
