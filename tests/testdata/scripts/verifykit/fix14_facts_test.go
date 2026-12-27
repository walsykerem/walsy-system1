package verifykit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateClaimFactsMissingGoModFailsClosed(t *testing.T) {
	root := t.TempDir()
	err := ValidateClaimFacts(root, []Claim{{ID: "K1", Text: "claim"}})
	if err == nil || !strings.Contains(err.Error(), "go.mod") {
		t.Fatalf("ValidateClaimFacts without go.mod = %v, want go.mod refusal", err)
	}
}

func TestVerifyDocManifestFieldsMatch(t *testing.T) {
	if err := ValidateVerifyDocManifest(filepath.Join("..", "..")); err != nil {
		t.Fatalf("current docs/VERIFY.md disagrees with manifest: %v", err)
	}
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("walsy-system1.digest.json", `{"target":{"file_sha256":"`+strings.Repeat("a", 64)+`","size":14659922},"names":"pclntab:11636"}`)
	write("docs/VERIFY.md", "## Records to fill after the full run\n- size 14659922 `pclntab:11636`, digest `"+strings.Repeat("a", 64)+"`\n")
	if err := ValidateVerifyDocManifest(root); err != nil {
		t.Fatalf("matching fixture rejected: %v", err)
	}
	write("docs/VERIFY.md", "## Records to fill after the full run\n- size 14659923 `pclntab:11636`, digest `"+strings.Repeat("a", 64)+"`\n")
	if err := ValidateVerifyDocManifest(root); err == nil || !strings.Contains(err.Error(), "size 14659923") {
		t.Fatalf("tampered size error = %v, want size mismatch", err)
	}
	write("docs/VERIFY.md", "## Records to fill after the full run\n- size 14659922 `pclntab:11635`, digest `"+strings.Repeat("a", 64)+"`\n")
	if err := ValidateVerifyDocManifest(root); err == nil || !strings.Contains(err.Error(), "pclntab:11635") {
		t.Fatalf("tampered pclntab error = %v, want pclntab mismatch", err)
	}
	write("docs/VERIFY.md", "## Records to fill after the full run\n- size 14659922 `pclntab:11636`, digest `"+strings.Repeat("b", 64)+"`\n")
	if err := ValidateVerifyDocManifest(root); err == nil || !strings.Contains(err.Error(), "records digest") {
		t.Fatalf("tampered digest error = %v, want digest mismatch", err)
	}
	write("docs/VERIFY.md", "## Records to fill after the full run\n- size 14659922 `pclntab:11636`\n")
	if err := ValidateVerifyDocManifest(root); err == nil || !strings.Contains(err.Error(), "no current artifact digest") {
		t.Fatalf("missing digest error = %v, want missing digest refusal", err)
	}
}
