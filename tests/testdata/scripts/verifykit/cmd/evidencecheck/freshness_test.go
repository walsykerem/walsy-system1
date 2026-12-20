package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"walsy-system1/scripts/verifykit"
)

func geWrite(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestGECurrentEvidencePin(t *testing.T) {
	claims := []verifykit.Claim{{ID: "K1", Text: "alpha"}}
	fp := verifykit.FingerprintClaims(claims)
	if fp != "0f387991271aa1e2b02e80ad672ee49a339e69ef7d7cc5c5155e4d20b4bd038a" {
		t.Fatalf("claim fingerprint = %q", fp)
	}
	root := t.TempDir()
	cited, err := verifykit.CitedDigest(root, claims)
	if err != nil {
		t.Fatal(err)
	}
	path := geWrite(t, "current.md", "CLAIMTEXT "+fp+" closed 1/1\ncited sha256: "+cited+"\nK1 done 0.9500\nAGGREGATE 0.9500 mean over 1 closed claims, min 0.9500, open 0\nVERDICT COMPLETE 1/1\n")
	if err := checkCurrent(path, claims, fp, root); err != nil {
		t.Fatalf("valid pin = %v", err)
	}
	stale := geWrite(t, "stale.md", "CLAIMTEXT "+strings.Repeat("0", 64)+" closed 1/1\nK1 done 0.9500\n")
	if err := checkCurrent(stale, claims, fp, root); err == nil || !strings.Contains(err.Error(), "re-run finalgate and re-pin evidence") {
		t.Fatalf("stale pin = %v", err)
	}
	missing := geWrite(t, "missing.md", "CLAIMTEXT "+fp+" closed 1/1\n")
	if err := checkCurrent(missing, claims, fp, root); err == nil || !strings.Contains(err.Error(), "no done score for K1") {
		t.Fatalf("missing score = %v", err)
	}
	historical := geWrite(t, "historical.md", "HISTORICAL RECORD\nCLAIMTEXT "+fp+" closed 1/1\nK1 done 0.9500\n")
	if err := checkCurrent(historical, claims, fp, root); err == nil || !strings.Contains(err.Error(), "must hold the current pin") {
		t.Fatalf("historical as current = %v", err)
	}
}

func TestGECurrentEvidenceRejectsStaleCitedDigest(t *testing.T) {
	root := t.TempDir()
	citedFile := filepath.Join(root, "internal", "app", "app.go")
	if err := os.MkdirAll(filepath.Dir(citedFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(citedFile, []byte("package app\n// one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	claims := []verifykit.Claim{{ID: "K1", Text: "reads internal/app/app.go"}}
	fp := verifykit.FingerprintClaims(claims)
	cited, err := verifykit.CitedDigest(root, claims)
	if err != nil {
		t.Fatal(err)
	}
	body := "CLAIMTEXT " + fp + " closed 1/1\ncited sha256: " + cited + "\nK1 done 0.9500\nAGGREGATE 0.9500 mean over 1 closed claims, min 0.9500, open 0\nVERDICT COMPLETE 1/1\n"
	path := filepath.Join(root, "FINALGATE-CURRENT.txt")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkCurrent(path, claims, fp, root); err != nil {
		t.Fatalf("current cited digest = %v", err)
	}
	if err := os.WriteFile(citedFile, []byte("package app\n// two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkCurrent(path, claims, fp, root); err == nil || !strings.Contains(err.Error(), "cited sha256") {
		t.Fatalf("stale cited digest = %v, want cited sha256 mismatch", err)
	}
}

func TestGEHistoricalEvidencePin(t *testing.T) {
	current := strings.Repeat("a", 64)
	path := geWrite(t, "history.md", "HISTORICAL RECORD\n# CLAIMTEXT "+strings.Repeat("b", 64)+" closed 1/1\n")
	if err := checkHistory(path, current); err != nil {
		t.Fatalf("valid history pin = %v", err)
	}
	repinned := geWrite(t, "repinned.md", "HISTORICAL RECORD\n# CLAIMTEXT "+current+" closed 1/1\n")
	if err := checkHistory(repinned, current); err == nil || !strings.Contains(err.Error(), "must keep their own fingerprint") {
		t.Fatalf("re-pinned history = %v", err)
	}
	unmarked := geWrite(t, "unmarked.md", "# CLAIMTEXT "+strings.Repeat("b", 64)+" closed 1/1\n")
	if err := checkHistory(unmarked, current); err == nil || !strings.Contains(err.Error(), "must stay marked historical") {
		t.Fatalf("unmarked history = %v", err)
	}
}

func TestGETranscriptVerdictInEvidencecheck(t *testing.T) {
	root := k12Root(t)
	inputs, err := verifykit.AppInputDigest(root)
	if err != nil {
		t.Fatal(err)
	}
	body := "app test functions: 1\nartifact digest: " + strings.Repeat("a", 64) + "\ninputs sha256: " + inputs + "\nSKIP 5/10: stage unavailable\nPASS 9/10, skipped: 5\nEXIT=0\n"
	path := filepath.Join(root, "transcript.txt")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkTranscript(root, path); err != nil {
		t.Fatalf("valid transcript = %v", err)
	}
	tampered := strings.Replace(body, "EXIT=0", "EXIT=1", 1)
	if err := os.WriteFile(path, []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkTranscript(root, path); err == nil || !strings.Contains(err.Error(), "verdict is invalid") {
		t.Fatalf("tampered transcript = %v", err)
	}
	missing := "PASS 10/10\n"
	if err := os.WriteFile(path, []byte(missing), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkTranscript(root, path); err == nil || !strings.Contains(err.Error(), "verdict is invalid") {
		t.Fatalf("incomplete transcript = %v", err)
	}
}

func TestFix14CurrentPinRejectsIndentedClaimText(t *testing.T) {
	claims := []verifykit.Claim{{ID: "K1", Text: "alpha"}}
	fp := verifykit.FingerprintClaims(claims)
	path := geWrite(t, "indented.md", "CLAIMTEXT "+fp+" closed 1/1\nK1 done 0.9500\n # CLAIMTEXT "+strings.Repeat("0", 64)+" closed 1/1\n")
	if err := checkCurrent(path, claims, fp, t.TempDir()); err == nil || !strings.Contains(err.Error(), "malformed CLAIMTEXT") {
		t.Fatalf("indented CLAIMTEXT = %v, want malformed CLAIMTEXT", err)
	}
}
