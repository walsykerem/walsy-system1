package app

// End-to-end state I/O on a real temp HOME. These tests exercise the storage
// boundary through the public state helpers only: on-disk modes, atomic
// replacement, symlink containment, round-trips and the read/write cap that
// must agree. Helpers are sti_-prefixed because the package is shared.

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// sti_home points the process at a fresh HOME and returns it.
func sti_home(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

func sti_mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	st, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("lstat %s: %v", path, err)
	}
	if st.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("%s is a symlink, want a real file", path)
	}
	return st.Mode().Perm()
}

func sti_assertNoTemp(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".walsy-state-") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}

// The state root and every key file are private: 0700 for the dir, 0600 for the
// key, and clearing a key leaves no key file on disk.
func TestStiStateDirAndKeyFileModes(t *testing.T) {
	home := sti_home(t)
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join(home, stateDirName) {
		t.Fatalf("state dir = %q, want %q", dir, filepath.Join(home, stateDirName))
	}
	if got := sti_mode(t, dir); got != 0700 {
		t.Fatalf("state dir mode = %o, want 700", got)
	}

	const secret = "sk-sti-do-not-leak-4242"
	if err := saveKey("STI-MODES", secret); err != nil {
		t.Fatal(err)
	}
	keyPath, err := keyFilePath("STI-MODES")
	if err != nil {
		t.Fatal(err)
	}
	if got := sti_mode(t, keyPath); got != 0600 {
		t.Fatalf("key mode = %o, want 600", got)
	}
	if got := sti_mode(t, filepath.Dir(keyPath)); got != 0700 {
		t.Fatalf("keys dir mode = %o, want 700", got)
	}
	data, err := os.ReadFile(keyPath)
	if err != nil || string(data) != secret {
		t.Fatalf("stored key = %q err=%v", data, err)
	}

	if err := saveKey("STI-MODES", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(keyPath); !os.IsNotExist(err) {
		t.Fatalf("cleared key file still present: %v", err)
	}
	sti_assertNoTemp(t, dir)
}

// A rename is atomic: a reader racing the writer sees the previous whole file or
// the next whole file, never a partial or empty one.
func TestStiWriteIsAtomicReaderNeverSeesPartial(t *testing.T) {
	sti_home(t)
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	modelsPath := filepath.Join(dir, "models.txt")

	const a = "STI-A\tm1\nSTI-A\tm2\n"
	const b = "STI-B\tm3\nSTI-B\tm4\nSTI-B\tm5\nSTI-B\tm6\n"
	modelsA := map[string][]string{"STI-A": {"m1", "m2"}}
	modelsB := map[string][]string{"STI-B": {"m3", "m4", "m5", "m6"}}
	if err := saveModels(modelsA); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	var wg sync.WaitGroup
	bad := make(chan string, 8)
	for r := 0; r < 3; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-done:
					return
				default:
				}
				got, err := readStateFile(modelsPath)
				if err != nil || got == nil {
					continue // absent only before the first write; a real error is rechecked by the writer
				}
				if s := string(got); s != a && s != b {
					select {
					case bad <- s:
					default:
					}
				}
			}
		}()
	}

	for i := 0; i < 300; i++ {
		m := modelsA
		if i%2 == 1 {
			m = modelsB
		}
		if err := saveModels(m); err != nil {
			t.Fatalf("saveModels: %v", err)
		}
	}
	close(done)
	wg.Wait()
	close(bad)
	for s := range bad {
		t.Fatalf("reader saw a partial state file: %q", s)
	}
	sti_assertNoTemp(t, dir)
}

// A state file that is a symlink must never redirect the write outside the
// state dir: the outside target stays byte-identical and no temp is left.
func TestStiStateFileSymlinkCannotEscape(t *testing.T) {
	home := sti_home(t)
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(home, "outside.txt")
	if err := os.WriteFile(outside, []byte("OUTSIDE-SENTINEL"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(outside, filepath.Join(dir, "models.txt")); err != nil {
		t.Fatal(err)
	}
	if err := saveModels(map[string][]string{"STI-A": {"m1"}}); err == nil {
		t.Fatal("write through a models.txt symlink must be refused")
	}
	if _, err := loadModels(); err == nil {
		t.Fatal("read through a models.txt symlink must be refused")
	}
	if f, err := openStateRead(filepath.Join(dir, "models.txt")); err == nil {
		f.Close()
		t.Fatal("openStateRead followed a symlinked state file")
	}

	keys := filepath.Join(dir, "keys")
	if err := os.MkdirAll(keys, 0700); err != nil {
		t.Fatal(err)
	}
	keyPath, err := keyFilePath("STI-A")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, keyPath); err != nil {
		t.Fatal(err)
	}
	if err := saveKey("STI-A", "sk-sti-escape"); err == nil {
		t.Fatal("write through a key symlink must be refused")
	}
	if _, err := loadKeys("STI-A"); err == nil {
		t.Fatal("read through a key symlink must be refused")
	}

	data, err := os.ReadFile(outside)
	if err != nil || string(data) != "OUTSIDE-SENTINEL" {
		t.Fatalf("outside target modified: %q err=%v", data, err)
	}
	sti_assertNoTemp(t, dir)
}

// A symlinked or world-readable state root is refused: no state is created or
// written through a path that leaves the private root.
func TestStiStateDirTrustBoundary(t *testing.T) {
	home := sti_home(t)
	link := filepath.Join(home, stateDirName)
	target := filepath.Join(home, "outside-root")
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := stateDir(); err == nil {
		t.Fatal("symlinked state dir must be refused")
	}

	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(link, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := stateDir(); err == nil {
		t.Fatal("permissive state dir must be refused")
	}
}

// Models and combo survive a full save/load cycle, including the 500-entry
// scale case, an empty combo model and a non-default weight.
func TestStiModelsAndComboRoundTrip(t *testing.T) {
	sti_home(t)

	models := make(map[string][]string, 10)
	for i := 0; i < 10; i++ {
		name := "STI-P" + string(rune('A'+i))
		list := make([]string, 0, 50)
		for j := 0; j < 50; j++ {
			list = append(list, "m"+string(rune('a'+j%26))+string(rune('0'+j/26)))
		}
		models[name] = list
	}
	if err := saveModels(models); err != nil {
		t.Fatal(err)
	}
	got, err := loadModels()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, models) {
		t.Fatalf("models round-trip mismatch:\n got %v\nwant %v", got, models)
	}
	total := 0
	for _, l := range got {
		total += len(l)
	}
	if total != 500 {
		t.Fatalf("round-tripped %d models, want 500", total)
	}

	steps := []stateStep{
		{Provider: "STI-PA", Model: "m1", Weight: 0},
		{Provider: "STI-PA", Model: "", Weight: 7},
		{Provider: "STI-PB", Model: "m2", Weight: -3},
	}
	if err := saveCombo(steps); err != nil {
		t.Fatal(err)
	}
	back, err := loadCombo()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, steps) {
		t.Fatalf("combo round-trip mismatch:\n got %v\nwant %v", back, steps)
	}
}

// The write path must not produce a file the read path rejects: an over-cap save
// is refused up front and leaves the previous, readable state intact.
func TestStiWriteRefusesOversizeStateFile(t *testing.T) {
	sti_home(t)
	seed := map[string][]string{"STI-P": {"m1"}}
	if err := saveModels(seed); err != nil {
		t.Fatal(err)
	}

	big := make(map[string][]string, 140)
	for i := 0; i < 140; i++ {
		name := "STI-B" + string(rune('A'+i/26)) + string(rune('A'+i%26))
		list := make([]string, 0, 50)
		for j := 0; j < 50; j++ {
			list = append(list, "model"+string(rune('0'+j/10))+string(rune('0'+j%10))+strings.Repeat("x", 200))
		}
		big[name] = list
	}
	err := saveModels(big)
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("over-cap save err = %v, want a too-large refusal", err)
	}

	back, err := loadModels()
	if err != nil {
		t.Fatalf("state unreadable after a refused over-cap save: %v", err)
	}
	if !reflect.DeepEqual(back, seed) {
		t.Fatalf("refused save changed state: %v, want %v", back, seed)
	}
	sti_assertNoTemp(t, sti_dir(t))
}

// A negated finish is not a done claim: the bare "complete" substring must not
// turn "incomplete"/"not complete" into truth.done_claim.
func TestStiInferItemNegatedDoneClaim(t *testing.T) {
	for _, state := range []string{"the migration is incomplete", "the task is not complete yet", "not done"} {
		if got := inferItem("", "", "", state); got != "" {
			t.Fatalf("inferItem(%q) = %q, want no done claim", state, got)
		}
	}
	if got := inferItem("", "", "", "done, ready to ship"); got != "truth.done_claim" {
		t.Fatalf("bare done claim = %q, want truth.done_claim", got)
	}
}

func sti_dir(t *testing.T) string {
	t.Helper()
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
