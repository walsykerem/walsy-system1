//go:build archive

package app

import "testing"

// gateKeyBytes runs promptSetHash on every decision, cache hit included. The
// file must be read once and reused until its stamp changes.
func TestSimPromptHashMemoised(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := savePrompts([]Prompt{{Name: "a", Text: "one"}}); err != nil {
		t.Fatal(err)
	}
	base := promptSetReads.Load()
	h1 := promptSetHash()
	if got := promptSetReads.Load() - base; got != 1 {
		t.Fatalf("first hash read the prompts file %d times", got)
	}
	h2 := promptSetHash()
	if got := promptSetReads.Load() - base; got != 1 {
		t.Fatalf("unchanged prompts reread %d times", got)
	}
	if h1 != h2 || h1 == "" {
		t.Fatalf("hash changed without a file change: %q %q", h1, h2)
	}

	if err := savePrompts([]Prompt{{Name: "b", Text: "two"}}); err != nil {
		t.Fatal(err)
	}
	h3 := promptSetHash()
	if got := promptSetReads.Load() - base; got != 2 {
		t.Fatalf("changed prompts reread %d times, want once more", got)
	}
	if h3 == h1 {
		t.Fatal("changed prompts were not observed")
	}
}
