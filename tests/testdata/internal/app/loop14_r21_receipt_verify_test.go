package app

import (
	"os"
	"testing"
)

// R21-2: a signed record must be checked against the persisted ledger key when
// the chain is read back, not only when it is written.
func TestLoop14R21SignedReceiptVerifiedOnRead(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	d := &decisionBridge{chain: &receiptChain{}, oraclePin: []byte("oracle-identity-pin")}
	d.emitReceiptDetailed(routeResult{Reason: "so-degraded"}, "tools/call", "read_file", receiptDetails{FrameID: "f1"})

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
		t.Fatalf("persisted ledger key = %v, err %v", len(key), err)
	}
	if verifyReceiptChain(raw, true, key) == nil {
		t.Fatal("a chain signed with the persisted ledger key failed to verify")
	}
	if verifyReceiptChain(raw, true, []byte("another-pin")) != nil {
		t.Fatal("a signed chain verified under the wrong pin")
	}
	if verifyReceiptChain(raw, true, d.oraclePin) != nil {
		t.Fatal("a signed chain verified under the identity pin")
	}
	if verifyReceiptChain(raw, true) != nil {
		t.Fatal("verification without the persisted key must fail, not succeed")
	}
}

// R21-1: length-prefixed signing must keep adjacent and optional fields
// distinct so two different receipts never share an HMAC.
func TestR21_1SignatureFieldBoundariesDistinct(t *testing.T) {
	pin := []byte("01234567890123456789012345678901")
	cases := []struct {
		name string
		a, b receipt
	}{
		{"trace-span", receipt{TraceID: "abc"}, receipt{SpanID: "abc"}},
		{"policy-trace", receipt{PolicyVersion: "x"}, receipt{TraceID: "x"}},
		{"empty-span", receipt{}, receipt{SpanID: "x"}},
		{"adjacent", receipt{Bucket: "a", FrameID: "b"}, receipt{Bucket: "ab"}},
		{"chain-seq", receipt{Seq: 1, Nonce: "a"}, receipt{Seq: 1, Nonce: "a", Prev: "b"}},
		{"choice", receipt{Choice: "a"}, receipt{Choice: "b"}},
	}
	for _, tc := range cases {
		if receiptSignatureWithPin(tc.a, pin) == receiptSignatureWithPin(tc.b, pin) {
			t.Fatalf("%s: distinct receipts collided", tc.name)
		}
	}
}
