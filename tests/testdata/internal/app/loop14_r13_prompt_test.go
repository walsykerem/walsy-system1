package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// A crash between the prompts.json and system_prompt.txt writes leaves the two
// files split. prompts.json is authoritative, so the dashboard must show it.
func TestLoadSystemPromptUsesPromptsJSONOverLegacy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, stateDirName)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, systemPromptFile), []byte("legacy stale"), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal([]Prompt{{Name: "default", Text: "json newer"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, promptsFile), data, 0600); err != nil {
		t.Fatal(err)
	}
	if got := loadSystemPrompt(); got != "json newer" {
		t.Fatalf("loadSystemPrompt = %q, want the prompts.json text", got)
	}
}

// A delete that already removed the file must not be reported as a failure just
// because the directory sync failed: removePrompt would restore prompts.json
// while the legacy file stays gone.
func TestRemoveStateFileIgnoresDirSyncFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state")
	if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0700) })
	if err := removeStateFile(path); err != nil {
		t.Fatalf("removeStateFile after a completed delete = %v, want nil", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("state file survived: %v", err)
	}
}
