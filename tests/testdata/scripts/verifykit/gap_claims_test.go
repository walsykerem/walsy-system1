package verifykit

import (
	"os"
	"path/filepath"
	"testing"
)

// Claim list as it appears in finalgate main.go: tab-indented literal lines.
const gapClaimsSrc = "package main\n\nvar claims = []struct{ id, text string }{\n\t{\"K1\", \"alpha\"},\n\t{\"K2\", \"beta\"},\n}\n"

func TestGapParseClaimsReadsLiteralLines(t *testing.T) {
	claims, err := ParseClaims(gapClaimsSrc)
	if err != nil {
		t.Fatalf("ParseClaims: %v", err)
	}
	if len(claims) != 2 {
		t.Fatalf("claims = %+v, want 2", claims)
	}
	if claims[0].ID != "K1" || claims[0].Text != "alpha" || claims[1].ID != "K2" || claims[1].Text != "beta" {
		t.Fatalf("claims = %+v", claims)
	}
}

func TestGapParseClaimsFailsClosed(t *testing.T) {
	if _, err := ParseClaims("package main\n"); err == nil {
		t.Fatal("source with no claim list was accepted")
	}
	bad := "package main\n\t{\"K3\", \"bad\\x\"},\n"
	if _, err := ParseClaims(bad); err == nil {
		t.Fatal("unquotable claim text was accepted")
	}
}

func TestGapReadClaimsAndFingerprintSource(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	if err := os.WriteFile(path, []byte(gapClaimsSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	claims, err := ReadClaims(path)
	if err != nil {
		t.Fatalf("ReadClaims: %v", err)
	}
	if len(claims) != 2 {
		t.Fatalf("ReadClaims = %+v, want 2", claims)
	}
	if _, err := ReadClaims(filepath.Join(dir, "absent.go")); err == nil {
		t.Fatal("missing claims file was accepted")
	}

	got, err := FingerprintSource(gapClaimsSrc)
	if err != nil {
		t.Fatalf("FingerprintSource: %v", err)
	}
	if want := FingerprintClaims(claims); got != want {
		t.Fatalf("FingerprintSource = %s, want %s", got, want)
	}
	if _, err := FingerprintSource("package main\n"); err == nil {
		t.Fatal("FingerprintSource accepted a source with no claims")
	}
}

func TestGapConfigValueFromTrustBoundary(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(dir, "config.txt")
	if err := os.WriteFile(good, []byte("BASE=https://x/v1\nmalformed\nMISSING\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ConfigValueFrom(good, "BASE"); got != "https://x/v1" {
		t.Fatalf("BASE = %q", got)
	}
	if got := ConfigValueFrom(good, "NOPE"); got != "" {
		t.Fatalf("NOPE = %q, want empty", got)
	}
	if got := ConfigValueFrom(filepath.Join(dir, "absent.txt"), "BASE"); got != "" {
		t.Fatalf("absent file = %q, want empty", got)
	}

	loose := filepath.Join(dir, "loose.txt")
	if err := os.WriteFile(loose, []byte("K=v\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ConfigValueFrom(loose, "K"); got != "" {
		t.Fatalf("0644 config = %q, want empty (mode rejected)", got)
	}

	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	if got := ConfigValueFrom(link, "BASE"); got != "" {
		t.Fatalf("symlinked config = %q, want empty (symlink rejected)", got)
	}
}

func TestGapConfigValueInHome(t *testing.T) {
	if got := ConfigValueInHome("", "K"); got != "" {
		t.Fatalf("empty home = %q, want empty", got)
	}
	home := t.TempDir()
	dir := filepath.Join(home, ".walsy-system1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.txt"), []byte("K=v\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ConfigValueInHome(home, "K"); got != "v" {
		t.Fatalf("K = %q, want v", got)
	}
}
