package verifykit_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"walsy-system1/scripts/verifykit"
)

func TestLoop14RedactBrokenKeyTerminatesOnReplacementText(t *testing.T) {
	if got, want := verifykit.RedactBrokenKey("x[REDACTED]y", "REDACTED"), "x[[REDACTED]]y"; got != want {
		t.Fatalf("RedactBrokenKey = %q, want %q", got, want)
	}
	if got, want := verifykit.RedactBrokenKey("a[b", "["), "a[REDACTED]b"; got != want {
		t.Fatalf("RedactBrokenKey single char = %q, want %q", got, want)
	}
}

func TestLoop14RedactKeyEchoSurrogateAndControlEscapes(t *testing.T) {
	key := "a\U0001F600b\n"
	body := `{"echo":"a\ud83d\ude00b\n"}`
	got := verifykit.RedactKeyEcho(body, key)
	if strings.Contains(strings.ToLower(got), "d83d") || strings.Contains(got, "\U0001F600") || strings.Contains(got, `\n`) {
		t.Fatalf("escaped key survived RedactKeyEcho: %q", got)
	}
	if !strings.Contains(got, "[REDACTED]") {
		t.Fatalf("RedactKeyEcho did not mark the redaction: %q", got)
	}
}

func TestLoop14ParseClaimsRejectsMalformedAndDuplicateLines(t *testing.T) {
	if _, err := verifykit.ParseClaims("\t{\"K1\", \"ok\"},\n"); err != nil {
		t.Fatalf("valid claim list rejected: %v", err)
	}
	if _, err := verifykit.ParseClaims("\t{\"K1\", \"ok\"} ,\n"); err == nil {
		t.Fatal("malformed claim line was silently ignored")
	}
	if _, err := verifykit.ParseClaims("\t{\"K1\", \"a\"},\n\t{\"K1\", \"b\"},\n"); err == nil {
		t.Fatal("duplicate claim id was accepted")
	}
}

func TestLoop14ManifestDigestRejectsDuplicateKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	manifest := `{"target":{"file_sha256":"` + strings.Repeat("a", 64) + `","file_sha256":"` + strings.Repeat("b", 64) + `"}}`
	if err := os.WriteFile(path, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := verifykit.ManifestDigest(path); err == nil {
		t.Fatal("duplicate manifest key was accepted")
	}
}
