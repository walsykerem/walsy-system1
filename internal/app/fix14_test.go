package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// buildSlot is process-local: a second dashboard process must be refused by the
// inter-process lock instead of sharing dist/<binary>.tmp and .prev.
func TestBuildRejectsConcurrentProcess(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	sdir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	called := false
	orig, origVet, origTest := runGoBuild, runGoVet, runGoTest
	t.Cleanup(func() { runGoBuild, runGoVet, runGoTest = orig, origVet, origTest })
	runGoBuild = func(context.Context, string, string, string, string) ([]byte, error) {
		called = true
		return nil, nil
	}
	runGoVet = func(context.Context, string) ([]byte, error) { return nil, nil }
	runGoTest = func(context.Context, string) ([]byte, error) { return nil, nil }
	err = withStateFileLock(filepath.Join(sdir, "build"), 0, func() error {
		rec := httptest.NewRecorder()
		handleUIBuild(rec, dashRequest(http.MethodPost, "/ui/build", nil), t.TempDir())
		if !strings.Contains(rec.Body.String(), "BUILD ALREADY RUNNING") {
			t.Fatalf("build while another process holds the lock = %q", rec.Body.String())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("build ran while another process held the lock")
	}
}

// The raw scan never sees through JSON escapes; the decoded scan must.
func TestRouteTestScansDecodedSecret(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	body := `{"state":"\u0073k_live_abcdefghijkl"}`
	req := dashRequest(http.MethodPost, "/api/router/v2/route-test", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	NewDashboardHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "secret in request") {
		t.Fatalf("status %d body %q, want 400 secret in request", rec.Code, rec.Body.String())
	}
}

// A corrupt prompts.json must be reported, not answered as the built-in default.
func TestPromptAPIReportsCorruptState(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path, err := promptsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0600); err != nil {
		t.Fatal(err)
	}
	h := NewDashboardHandler()
	for _, target := range []string{"/api/system-prompt", "/api/prompts"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, dashRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "prompt state corrupt") {
			t.Errorf("%s = %d %q, want 500 prompt state corrupt", target, rec.Code, rec.Body.String())
		}
	}
}

func TestJSONAnswersNoSniff(t *testing.T) {
	rec := httptest.NewRecorder()
	writeJSON(rec, http.StatusOK, map[string]bool{"ok": true})
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
}

// A failed rollback must be reported, not discarded behind the original error.
func TestRollbackSnapshotsReportsFailedRestore(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "models.txt")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	applied := []stateFileSnapshot{{path: target, existed: true, data: []byte("old")}}
	err = rollbackSnapshots(applied)
	if err == nil || !strings.Contains(err.Error(), "rollback failed for models.txt") {
		t.Fatalf("rollbackSnapshots = %v, want a failure naming models.txt", err)
	}
}

// One unparsable line must not wedge removing its neighbour.
func TestRemoveRegistryEntryDropsUnparsableLine(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := filepath.Join(os.Getenv("HOME"), ".walsy-system1")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := writeProviders(t, dir, "Good, http://127.0.0.1:1, K\nnot a provider line\n", 0600)
	if _, err := loadRegistryFrom(path); err == nil {
		t.Fatal("poisoned registry unexpectedly parses")
	}
	if err := removeRegistryEntry("Good"); err != nil {
		t.Fatalf("remove on poisoned registry: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "not a provider line") || strings.Contains(string(data), "Good") {
		t.Fatalf("registry not repaired: %q", data)
	}
	if _, err := loadRegistryFrom(path); err != nil {
		t.Fatalf("registry still wedged: %v", err)
	}
}
