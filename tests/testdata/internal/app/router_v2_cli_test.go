package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const routerCLITestPolicy = `{"version":2,"min_confidence":0.8,"top_k":5,"single_stage_max_candidates":8,"risk_allowlist":["low"],"confirm_risk":[]}`

func routerCLIInputJSON(policy string, scores string) string {
	return `{"candidates":[` +
		`{"id":"tool.a","kind":"tool","name":"A","risk":"low","available":true,"verified":true},` +
		`{"id":"tool.b","kind":"tool","name":"B","risk":"low","available":true,"verified":true}],` +
		`"policy":` + policy + `,"actor_permissions":[],"scores":` + scores + `}`
}

func TestRouterCLISelected(t *testing.T) {
	var out, errOut bytes.Buffer
	code := RunRouterCLI([]string{"--input", "-"},
		strings.NewReader(routerCLIInputJSON(routerCLITestPolicy, `{"tool.a":0.91,"tool.b":0.4}`)),
		&out, &errOut)
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr %q)", code, errOut.String())
	}
	var d RouterDecision
	if err := json.Unmarshal(out.Bytes(), &d); err != nil {
		t.Fatalf("decision JSON: %v in %q", err, out.String())
	}
	if d.Status != RouterSelected || d.Selected != "tool.a" {
		t.Fatalf("decision = %+v", d)
	}
	if d.Confidence != 0.91 {
		t.Fatalf("confidence = %v, want 0.91", d.Confidence)
	}
}

func TestRouterCLINoDecision(t *testing.T) {
	var out, errOut bytes.Buffer
	code := RunRouterCLI([]string{"--input", "-"},
		strings.NewReader(routerCLIInputJSON(routerCLITestPolicy, `{"tool.a":0.2,"tool.b":0.1}`)),
		&out, &errOut)
	if code != 2 {
		t.Fatalf("exit = %d, want 2 (stderr %q)", code, errOut.String())
	}
	var d RouterDecision
	if err := json.Unmarshal(out.Bytes(), &d); err != nil {
		t.Fatalf("decision JSON: %v", err)
	}
	if d.Status != RouterNoDecision || d.Selected != "" {
		t.Fatalf("decision = %+v", d)
	}
}

func TestRouterCLIConfirmation(t *testing.T) {
	policy := `{"version":2,"min_confidence":0.8,"top_k":5,"single_stage_max_candidates":8,"risk_allowlist":["low"],"confirm_risk":["high"]}`
	input := `{"candidates":[{"id":"tool.x","kind":"tool","name":"X","risk":"high","available":true,"verified":true}],` +
		`"policy":` + policy + `,"actor_permissions":[],"scores":{"tool.x":0.99}}`
	var out, errOut bytes.Buffer
	code := RunRouterCLI([]string{"--input", "-"}, strings.NewReader(input), &out, &errOut)
	if code != 2 {
		t.Fatalf("exit = %d, want 2 (stderr %q)", code, errOut.String())
	}
	var d RouterDecision
	if err := json.Unmarshal(out.Bytes(), &d); err != nil {
		t.Fatalf("decision JSON: %v", err)
	}
	if d.Status != RouterNeedsConfirmation || d.Selected != "" {
		t.Fatalf("decision = %+v", d)
	}
}

func TestRouterCLIMalformedInput(t *testing.T) {
	var out, errOut bytes.Buffer
	code := RunRouterCLI([]string{"--input", "-"}, strings.NewReader("{not json"), &out, &errOut)
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if out.Len() != 0 {
		t.Fatalf("malformed input produced output: %q", out.String())
	}
	if errOut.Len() == 0 {
		t.Fatal("malformed input produced no diagnostic")
	}
}

func TestRouterCLICheck(t *testing.T) {
	dir := t.TempDir()
	manifest := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(manifest, []byte(`{"items":[{"id":"tool.a","kind":"tool","name":"A"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	policy := filepath.Join(dir, "policy.json")
	if err := os.WriteFile(policy, []byte(routerCLITestPolicy), 0600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := RunRouterCLI([]string{"--check", "--manifest", manifest, "--policy", policy}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("check exit = %d, want 0 (stderr %q)", code, errOut.String())
	}
	badPolicy := filepath.Join(dir, "bad-policy.json")
	if err := os.WriteFile(badPolicy, []byte(`{"version":2,"min_confidence":2}`), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := RunRouterCLI([]string{"--check", "--manifest", manifest, "--policy", badPolicy}, strings.NewReader(""), &out, &errOut); code != 1 {
		t.Fatalf("bad policy check exit = %d, want 1", code)
	}
	out.Reset()
	errOut.Reset()
	if code := RunRouterCLI([]string{"--check", "--manifest", manifest}, strings.NewReader(""), &out, &errOut); code != 1 {
		t.Fatalf("missing policy flag exit = %d, want 1", code)
	}
	badManifest := filepath.Join(dir, "bad-manifest.json")
	if err := os.WriteFile(badManifest, []byte(`{"items":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := RunRouterCLI([]string{"--check", "--manifest", badManifest, "--policy", policy}, strings.NewReader(""), &out, &errOut); code != 1 {
		t.Fatalf("empty manifest check exit = %d, want 1", code)
	}
}

func TestRouterCLIReplay(t *testing.T) {
	var out, errOut bytes.Buffer
	code := RunRouterCLI([]string{"--replay", "--input", "-"},
		strings.NewReader(routerCLIInputJSON(routerCLITestPolicy, `{"tool.a":0.91,"tool.b":0.4}`)),
		&out, &errOut)
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr %q)", code, errOut.String())
	}
	var d RouterDecision
	if err := json.Unmarshal(out.Bytes(), &d); err != nil {
		t.Fatalf("decision JSON: %v in %q", err, out.String())
	}
	if d.Status != RouterSelected || d.Selected != "tool.a" {
		t.Fatalf("replay decision = %+v", d)
	}
}
