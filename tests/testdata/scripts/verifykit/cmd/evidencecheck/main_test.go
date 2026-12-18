package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"walsy-system1/scripts/verifykit"
)

func TestCheckCurrentRejectsStalePin(t *testing.T) {
	claims := []verifykit.Claim{{ID: "K1", Text: "current claim"}}
	fp := verifykit.FingerprintClaims(claims)
	path := filepath.Join(t.TempDir(), "FINALGATE-CURRENT.txt")
	body := fmt.Sprintf("CLAIMTEXT %064d closed 1/1\nK1   done    0.5000\n", 0)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	err := checkCurrent(path, claims, fp, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "current claim text hashes to "+fp) {
		t.Fatalf("stale pin error = %v, want a clear current-fingerprint message", err)
	}
}

func TestCheckCurrentRejectsOutOfRangeConfidence(t *testing.T) {
	claims := []verifykit.Claim{{ID: "K1", Text: "current claim"}}
	fp := verifykit.FingerprintClaims(claims)
	path := filepath.Join(t.TempDir(), "FINALGATE-CURRENT.txt")
	body := fmt.Sprintf("CLAIMTEXT %s closed 1/1\nK1   done    1.0001\n", fp)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	err := checkCurrent(path, claims, fp, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "out-of-range confidence 1.0001") {
		t.Fatalf("out-of-range error = %v, want a clear confidence message", err)
	}
	body = fmt.Sprintf("CLAIMTEXT %s closed 1/1\nK1   done    0.7900\n", fp)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkCurrent(path, claims, fp, t.TempDir()); err == nil || !strings.Contains(err.Error(), "below the 0.8 close threshold") {
		t.Fatalf("low-confidence error = %v, want a threshold message", err)
	}
}
