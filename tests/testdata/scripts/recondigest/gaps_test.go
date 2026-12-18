package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The file hash wins over the reported metadata, and a report without the
// file hash has nothing to compare a manifest against: the metadata digest
// and the uuid do not stand in for it.
func TestGapScriptDigestFallbacksAndOutput(t *testing.T) {
	cases := []struct {
		name, body, want string
	}{
		{"file sha wins over metadata digest", `{"digest":"sha-main","target":{"file_sha256":"sha-file"},"uuid":"u","kind":"macho"}`,
			"artifact digest: sha-file\nartifact kind: macho\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "report.json")
			if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, errOut bytes.Buffer
			if code := run([]string{p}, &out, &errOut); code != 0 {
				t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
			}
			if out.String() != tc.want {
				t.Fatalf("stdout = %q, want %q", out.String(), tc.want)
			}
			if errOut.Len() != 0 {
				t.Fatalf("stderr = %q, want empty", errOut.String())
			}
		})
	}

	metadata := []struct {
		name, body string
	}{
		{"metadata digest is not a file hash", `{"digest":"sha-main","target":{"file_sha256":""},"uuid":"u","kind":"elf"}`},
		{"uuid is not a file hash", `{"digest":"","target":{"file_sha256":""},"uuid":"u","kind":"wasm"}`},
	}
	for _, tc := range metadata {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "report.json")
			if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, errOut bytes.Buffer
			if code := run([]string{p}, &out, &errOut); code == 0 {
				t.Fatal("exit = 0, want non-zero without a file hash")
			}
			if strings.Contains(out.String(), "artifact digest:") {
				t.Fatalf("stdout = %q, want no digest line", out.String())
			}
			if !strings.Contains(errOut.String(), "no target.file_sha256") {
				t.Fatalf("stderr = %q, want no-file-hash error", errOut.String())
			}
		})
	}

	t.Run("empty kind rejected", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "report.json")
		if err := os.WriteFile(p, []byte(`{"uuid":"u","target":{"file_sha256":"sha-file"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		var out, errOut bytes.Buffer
		if code := run([]string{p}, &out, &errOut); code == 0 {
			t.Fatal("exit = 0, want non-zero without a kind")
		}
		if strings.Contains(out.String(), "artifact kind:") {
			t.Fatalf("stdout = %q, want no kind line", out.String())
		}
		if !strings.Contains(errOut.String(), "no kind") {
			t.Fatalf("stderr = %q, want no-kind error", errOut.String())
		}
	})
}

// A wrong argument count must be a usage error, not a read of a random path.
func TestGapScriptUsageRequiresOneArg(t *testing.T) {
	for _, args := range [][]string{nil, {"a.json", "b.json"}} {
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut); code != 2 {
			t.Fatalf("args %v: exit = %d, want 2", args, code)
		}
		if !bytes.Contains(errOut.Bytes(), []byte("usage: recondigest <report.json>")) {
			t.Fatalf("args %v: stderr = %q", args, errOut.String())
		}
		if out.Len() != 0 {
			t.Fatalf("args %v: stdout = %q", args, out.String())
		}
	}
}

func TestFix14RecondigestRejectsInjectedLinesAndDuplicateKeys(t *testing.T) {
	cases := []struct{ name, body string }{
		{"newline digest", `{"kind":"macho","target":{"file_sha256":"sha\nartifact kind: x"}}`},
		{"newline kind", `{"kind":"macho\nEXIT=0","target":{"file_sha256":"sha"}}`},
		{"duplicate target", `{"kind":"macho","target":{"file_sha256":"sha"},"target":{"file_sha256":"sha2"}}`},
		{"duplicate field", `{"kind":"macho","target":{"file_sha256":"sha","file_sha256":"sha2"}}`},
		{"case-variant target", `{"kind":"macho","Target":{"file_sha256":"sha"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "report.json")
			if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			var out, errOut bytes.Buffer
			if code := run([]string{p}, &out, &errOut); code == 0 {
				t.Fatalf("malformed report accepted: %q", out.String())
			}
		})
	}
}
