package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLoop14BuildStateKeepsUserSystemPromptOutOfFallbackState(t *testing.T) {
	st := buildState(`{"user_system_prompt":"SENTINEL-PROMPT","other":"kept"}`)
	var env stateEnvelope
	if err := json.Unmarshal([]byte(st), &env); err != nil {
		t.Fatalf("envelope invalid: %v", err)
	}
	if strings.Contains(env.State, "SENTINEL-PROMPT") {
		t.Fatalf("user_system_prompt merged into fallback state: %s", env.State)
	}
	if !strings.Contains(env.State, "kept") {
		t.Fatalf("ordinary request data was lost: %s", env.State)
	}
}

func TestLoop14BuildStateRejectsTrailingDocument(t *testing.T) {
	raw := `{"state":"ok"} {"state":"evil"}`
	st := buildState(raw)
	if !strings.Contains(st, "evil") {
		t.Fatalf("trailing JSON document was silently accepted: %s", st)
	}
	var env stateEnvelope
	if err := json.Unmarshal([]byte(st), &env); err != nil {
		t.Fatalf("fallback envelope invalid: %v", err)
	}
	if env.State == "ok" {
		t.Fatalf("structured state came from trailing-document request: %s", st)
	}
}
