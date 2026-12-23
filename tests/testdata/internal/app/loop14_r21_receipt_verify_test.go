package app

import (
	"os"
	"testing"
)

// R21-2: a signed record must be checked against the pin when the chain is
// read back, not only when it is written.
func TestLoop14R21SignedReceiptVerifiedOnRead(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	pin := []byte("signing-pin")
	d := &decisionBridge{chain: &receiptChain{pin: pin}, oraclePin: pin}
	d.emitReceiptDetailed(routeResult{Reason: "so-degraded"}, "tools/call", "read_file", receiptDetails{FrameID: "f1"})

	path, err := receiptStorePath()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if verifyReceiptChain(raw, true, pin) == nil {
		t.Fatal("a chain signed with this pin failed to verify")
	}
	if verifyReceiptChain(raw, true, []byte("another-pin")) != nil {
		t.Fatal("a signed chain verified under the wrong pin")
	}
	if verifyReceiptChain(raw, true) == nil {
		t.Fatal("the unkeyed chain should still verify without a pin")
	}
}
