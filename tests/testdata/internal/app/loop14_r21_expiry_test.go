package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestR21_3ExpiredDegradedReceiptRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	hp, err := receiptHeadPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(hp), 0700); err != nil {
		t.Fatal(err)
	}
	pin := []byte("01234567890123456789012345678901")
	now := time.Unix(1_800_000_000, 0)
	rec := receipt{
		Seq: 1, Nonce: strings.Repeat("0", 31) + "1", Prev: "",
		Event: "decision", Decision: "deny", Reason: "so-degraded", Method: "initialize",
		Bucket: "0.9", ResponseID: "none", ExpiresAt: now.Add(30 * time.Minute).Unix(),
	}
	rec.Signature = receiptSignatureWithPin(rec, pin)
	if !receiptSignatureValidAt(rec, pin, now) {
		t.Fatal("valid degraded receipt rejected at issue time")
	}
	if !receiptSignatureValidAt(rec, pin, time.Unix(rec.ExpiresAt, 0)) {
		t.Fatal("valid degraded receipt rejected at expiry instant")
	}
	if receiptSignatureValidAt(rec, pin, time.Unix(rec.ExpiresAt+1, 0)) {
		t.Fatal("expired degraded receipt accepted")
	}
	body, err := canonicalJSON(rec)
	if err != nil {
		t.Fatal(err)
	}
	raw := append(append([]byte(nil), body...), '\n')
	if verifyReceiptChain(raw, true, pin) == nil {
		t.Fatal("chain failed to verify after expiry; chain integrity must not depend on wall clock")
	}
	rec.ExpiresAt = 0
	rec.Signature = receiptSignatureWithPin(rec, pin)
	if receiptSignatureValidAt(rec, pin, now) {
		t.Fatal("degraded receipt with ExpiresAt 0 accepted")
	}
}
