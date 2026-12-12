//go:build archive

package app

import (
	"os"
	"testing"
)

// A cold promptSetHash on a 0644 prompts.json must not memoise the empty
// digest: chmod back to 0600 keeps inode, size and mtime, so a cached stamp
// would never see the restore and gateKeyBytes would keep the empty set.
func TestSimR8PromptStampSkipsUnsafeMode(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	promptHashMu.Lock()
	promptHashStamp, promptHashValue = nil, ""
	promptHashMu.Unlock()

	if err := savePrompts([]Prompt{{Name: "a", Text: "one"}}); err != nil {
		t.Fatal(err)
	}
	path, err := promptsPath()
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	unsafe := promptSetHash()

	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	restored := promptSetHash()
	want := computePromptSetHash()

	if restored != want {
		t.Fatalf("stale digest survived mode restore: got %q want %q", restored, want)
	}
	if restored == unsafe {
		t.Fatalf("unsafe 0644 digest %q was reused after restore", unsafe)
	}
}
