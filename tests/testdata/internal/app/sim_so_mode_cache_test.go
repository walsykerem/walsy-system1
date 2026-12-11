//go:build archive

package app

import (
	"os"
	"path/filepath"
	"testing"
)

func simWriteSOConfig(t *testing.T, dir, body string) {
	t.Helper()
	tmp := filepath.Join(dir, "config.txt.tmp")
	if err := os.WriteFile(tmp, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, "config.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestSimSOConfigSnapshotInvalidatesOnRename(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("WALSY_SO_APPROVER", "")
	dir := filepath.Join(home, ".walsy-system1")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}

	simWriteSOConfig(t, dir, "so_mode=advisory\n")
	for i := 0; i < 3; i++ {
		if got := soMode(); got != soModeAdvisory {
			t.Fatalf("unchanged config call %d: got %q, want advisory", i, got)
		}
	}

	simWriteSOConfig(t, dir, "so_mode=enforcing\napprover=ops\n")
	if got := soMode(); got != soModeEnforcing {
		t.Fatalf("renamed enforcing config: got %q, want enforcing", got)
	}

	simWriteSOConfig(t, dir, "so_mode=advisory\n")
	if got := soMode(); got != soModeAdvisory {
		t.Fatalf("renamed advisory config: got %q, want advisory", got)
	}
}
