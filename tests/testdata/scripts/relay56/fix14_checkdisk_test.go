package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckDiskExistingCleanFileFailsAndMissingPasses(t *testing.T) {
	dir := t.TempDir()
	fail = 0
	defer func() { fail = 0 }()
	checkDisk("missing", filepath.Join(dir, "missing.txt"), "SECRET")
	if fail != 0 {
		t.Fatalf("missing target: fail=%d want 0", fail)
	}
	clean := filepath.Join(dir, "clean.txt")
	if err := os.WriteFile(clean, []byte("plain text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	checkDisk("clean", clean, "SECRET")
	if fail != 1 {
		t.Fatalf("existing clean target: fail=%d want 1", fail)
	}
}
