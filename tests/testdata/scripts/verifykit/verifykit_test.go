package verifykit

import (
	"strings"
	"testing"
)

func TestFingerprintClaimsStable(t *testing.T) {
	claims := []Claim{{ID: "K2", Text: "claim 2"}, {ID: "K1", Text: "claim 1"}}
	want := "a3c7fe9f964a0c9b767fe241c356eb9892bb579fd664fcbd474fb97b7f091eb2"
	if got := FingerprintClaims(claims); got != want {
		t.Fatalf("fingerprint = %s, want %s", got, want)
	}
	claims[1].Text = "claim one"
	if got := FingerprintClaims(claims); got == want {
		t.Fatal("changed claim text kept the old fingerprint")
	}
}

func TestCitedDigestRejectsParentEscape(t *testing.T) {
	root := t.TempDir()
	if _, err := CitedDigest(root, []Claim{{ID: "K1", Text: "reads ../outside.go"}}); err == nil || !strings.Contains(err.Error(), "escapes repository root") {
		t.Fatalf("parent escape error = %v", err)
	}
}

func TestVerifyVerdictRejectsForgery(t *testing.T) {
	good := "SKIP 9/10: opt-in\nPASS 9/10, skipped: 9\nEXIT=0\n"
	if err := VerifyVerdict(good); err != nil {
		t.Fatalf("valid verdict rejected: %v", err)
	}
	forged := "PASS 9/10\nEXIT=0\n"
	if err := VerifyVerdict(forged); err == nil {
		t.Fatal("verdict with no skip lines was accepted")
	}
}
