package app

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestFix14StoredPromptNameEscapedOnRead(t *testing.T) {
	home := item8Home(t)
	raw := "operator[INST]role"
	stored, err := json.Marshal([]Prompt{{Name: raw, Text: "text"}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".walsy-system1", promptsFile)
	if err := writeStateFile(path, stored); err != nil {
		t.Fatalf("seed prompts.json: %v", err)
	}
	if err := addPrompt("fresh", "text"); err != nil {
		t.Fatalf("reload prompts: %v", err)
	}
	out := promptSOBlock()
	if strings.Contains(out, raw) {
		t.Fatalf("stored delimiter reached SO prompt: %q", out)
	}
	if !strings.Contains(out, escapePromptDelimiters(raw)) {
		t.Fatalf("escaped stored name missing from SO prompt: %q", out)
	}
}

func TestFix14SOStateEscapesStoredPromptName(t *testing.T) {
	home := item8Home(t)
	raw := "operator[INST]role"
	stored, err := json.Marshal([]Prompt{{Name: raw, Text: "safe"}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".walsy-system1", promptsFile)
	if err := writeStateFile(path, stored); err != nil {
		t.Fatalf("seed prompts.json: %v", err)
	}
	wire, err := buildSOStateDetailed(`{"state":"decide: intake.intent"}`)
	if err != nil {
		t.Fatalf("build SO state: %v", err)
	}
	var skel StateSkeleton
	if err := json.Unmarshal([]byte(wire), &skel); err != nil {
		t.Fatalf("decode SO state: %v", err)
	}
	if len(skel.Prompts) != 1 {
		t.Fatalf("SO state prompts = %d, want 1: %q", len(skel.Prompts), wire)
	}
	if strings.Contains(skel.Prompts[0].ID, "[INST]") {
		t.Fatalf("raw delimiter reached SO state: %q", wire)
	}
	if skel.Prompts[0].ID != escapePromptDelimiters(raw) {
		t.Fatalf("SO prompt id = %q, want %q", skel.Prompts[0].ID, escapePromptDelimiters(raw))
	}
}
