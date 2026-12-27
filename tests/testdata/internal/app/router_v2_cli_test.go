package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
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
	if d.Status != RouterNeedsConfirmation || d.Selected != "tool.x" {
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

// R9-5: -h prints usage and exits 0; a real parse error still exits 1.
func TestRouterCLIHelpExitsZero(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := RunRouterCLI([]string{"-h"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("help exit = %d, want 0", code)
	}
	out.Reset()
	errOut.Reset()
	if code := RunRouterCLI([]string{"--nope"}, strings.NewReader(""), &out, &errOut); code != 1 {
		t.Fatalf("unknown flag exit = %d, want 1", code)
	}
}

// R9-6: file input reads through the same size cap as stdin, so a source that
// keeps producing data stops at the cap instead of being drained in full.
func TestRouterCLIInputFileStopsAtCap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "input.fifo")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := readRouterCLIInput(path, strings.NewReader(""))
		done <- err
	}()
	w, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open fifo writer: %v", err)
	}
	defer w.Close()
	if _, err := w.Write(bytes.Repeat([]byte(" "), routerCLIMaxInputBytes+1)); err != nil {
		t.Fatalf("write fifo: %v", err)
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "size cap") {
			t.Fatalf("err = %v, want size cap", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("file input did not stop at the size cap")
	}
}

func writeCLITemp(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRouterCLISelectRejectsInvalidManifest(t *testing.T) {
	policy := writeCLITemp(t, "policy.json", routerCLITestPolicy)
	input := writeCLITemp(t, "input.json", routerCLIInputJSON(routerCLITestPolicy, `{"tool.a":0.91,"tool.b":0.4}`))
	base := Candidate{ID: "tool.a", Kind: "tool", Name: "A", Risk: "low", Available: true, Verified: true}
	badDigest := base
	badDigest.Digest = "not-a-digest"
	missingID := base
	missingID.ID = ""
	manifests := map[string]string{
		"empty":      `{"items":[]}`,
		"duplicate":  `{"items":[{"id":"tool.a","kind":"tool","name":"A","risk":"low","available":true,"verified":true},{"id":"tool.a","kind":"tool","name":"B","risk":"low","available":true,"verified":true}]}`,
		"bad-digest": `{"items":[{"id":"tool.a","kind":"tool","name":"A","risk":"low","available":true,"verified":true,"sha256":"not-a-digest"}]}`,
		"missing-id": `{"items":[{"id":"","kind":"tool","name":"A","risk":"low","available":true,"verified":true}]}`,
		"oversized":  strings.Repeat(" ", routerCLIMaxInputBytes+1),
	}
	wantErr := map[string]string{
		"empty":      "manifest has no candidates",
		"duplicate":  "duplicate candidate id",
		"bad-digest": "digest",
		"missing-id": "empty id",
		"oversized":  "manifest exceeded size cap",
	}
	for name, body := range manifests {
		t.Run(name, func(t *testing.T) {
			manifest := writeCLITemp(t, "manifest.json", body)
			var out, errOut bytes.Buffer
			code := RunRouterCLI([]string{"--manifest", manifest, "--input", input, "--policy", policy}, nil, &out, &errOut)
			if code != 1 || out.String() != "" || !strings.Contains(errOut.String(), wantErr[name]) {
				t.Fatalf("code=%d stdout=%q stderr=%q, want 1, empty stdout, stderr contains %q", code, out.String(), errOut.String(), wantErr[name])
			}
		})
	}
}

func TestRouterCLIReplayRejectsInvalidManifest(t *testing.T) {
	policy := writeCLITemp(t, "policy.json", routerCLITestPolicy)
	input := writeCLITemp(t, "input.json", routerCLIInputJSON(routerCLITestPolicy, `{"tool.a":0.91,"tool.b":0.4}`))
	manifest := writeCLITemp(t, "manifest.json", `{"items":[{"id":"tool.a","kind":"tool","name":"A","risk":"low","available":true,"verified":true,"sha256":"not-a-digest"}]}`)
	var out, errOut bytes.Buffer
	code := RunRouterCLI([]string{"--manifest", manifest, "--input", input, "--policy", policy, "--replay"}, nil, &out, &errOut)
	if code != 1 || out.String() != "" || !strings.Contains(errOut.String(), "digest") {
		t.Fatalf("code=%d stdout=%q stderr=%q, want 1, empty stdout, digest error", code, out.String(), errOut.String())
	}
}

func TestRouterCLIEmptyManifestNoInputFallback(t *testing.T) {
	policy := writeCLITemp(t, "policy.json", routerCLITestPolicy)
	input := writeCLITemp(t, "input.json", routerCLIInputJSON(routerCLITestPolicy, `{"tool.a":0.99}`))
	manifest := writeCLITemp(t, "manifest.json", `{"items":[]}`)
	var out, errOut bytes.Buffer
	code := RunRouterCLI([]string{"--manifest", manifest, "--input", input, "--policy", policy}, nil, &out, &errOut)
	if code != 1 || out.String() != "" || !strings.Contains(errOut.String(), "manifest has no candidates") {
		t.Fatalf("code=%d stdout=%q stderr=%q, want 1, empty stdout, no candidates error", code, out.String(), errOut.String())
	}
}

func signedManifest(t *testing.T, cs ...Candidate) string {
	t.Helper()
	for i := range cs {
		if cs[i].Digest == "" {
			cs[i].Digest = routerCandidateDigest(cs[i])
		}
	}
	b, err := json.Marshal(map[string]any{"items": cs})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRouterCLIManifestExcludesInputCandidate(t *testing.T) {
	policy := `{"version":2,"min_confidence":0.4,"top_k":5,"single_stage_max_candidates":8,"risk_allowlist":["low"],"confirm_risk":["high"]}`
	manifest := signedManifest(t, Candidate{ID: "tool.manifest", Kind: "tool", Name: "M", Risk: "low", Available: true})
	input := `{"candidates":[{"id":"tool.manifest","kind":"tool","name":"M","risk":"low","available":true,"verified":true},` +
		`{"id":"tool.input","kind":"tool","name":"I","risk":"low","available":true,"verified":true}],` +
		`"policy":` + policy + `,"actor_permissions":[],"scores":{"tool.input":1.0,"tool.manifest":0.5}}`
	var out, errOut bytes.Buffer
	code := RunRouterCLI([]string{"--manifest", writeCLITemp(t, "m.json", manifest), "--input", "-", "--policy", writeCLITemp(t, "p.json", policy)},
		strings.NewReader(input), &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d stderr=%q stdout=%q", code, errOut.String(), out.String())
	}
	var d RouterDecision
	if err := json.Unmarshal(out.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if d.Status != RouterSelected || d.Selected != "tool.manifest" {
		t.Fatalf("decision=%+v, want selected tool.manifest", d)
	}
}

func TestRouterCLIManifestNoInputFallback(t *testing.T) {
	policy := `{"version":2,"min_confidence":0.4,"top_k":5,"single_stage_max_candidates":8,"risk_allowlist":["low"],"confirm_risk":["high"]}`
	manifest := signedManifest(t, Candidate{ID: "tool.manifest", Kind: "tool", Name: "M", Risk: "low", Available: true})
	input := `{"candidates":[{"id":"tool.input","kind":"tool","name":"I","risk":"low","available":true,"verified":true}],` +
		`"policy":` + policy + `,"actor_permissions":[],"scores":{"tool.input":1.0}}`
	var out, errOut bytes.Buffer
	code := RunRouterCLI([]string{"--manifest", writeCLITemp(t, "m.json", manifest), "--input", "-", "--policy", writeCLITemp(t, "p.json", policy)},
		strings.NewReader(input), &out, &errOut)
	if code != 2 {
		t.Fatalf("code=%d stderr=%q stdout=%q", code, errOut.String(), out.String())
	}
	var d RouterDecision
	if err := json.Unmarshal(out.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if d.Status != RouterNoDecision || d.Selected != "" {
		t.Fatalf("decision=%+v, want no_decision empty selected", d)
	}
}

func TestRouterCLIManifestIgnoresInputOnlyMetadata(t *testing.T) {
	policy := `{"version":2,"min_confidence":0.4,"top_k":5,"single_stage_max_candidates":8,"risk_allowlist":["low"],"confirm_risk":["high"]}`
	manifest := `{"items":[{"id":"tool.manifest","kind":"tool","name":"M","risk":"low"}]}`
	input := `{"candidates":[{"id":"tool.manifest","kind":"tool","name":"M","risk":"low","available":true,"verified":true,"permissions":["*"]}],` +
		`"policy":` + policy + `,"actor_permissions":[],"scores":{"tool.manifest":1.0}}`
	var out, errOut bytes.Buffer
	code := RunRouterCLI([]string{"--manifest", writeCLITemp(t, "m.json", manifest), "--input", "-", "--policy", writeCLITemp(t, "p.json", policy)},
		strings.NewReader(input), &out, &errOut)
	if code != 2 {
		t.Fatalf("code=%d stderr=%q stdout=%q", code, errOut.String(), out.String())
	}
	var d RouterDecision
	if err := json.Unmarshal(out.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if d.Selected != "" {
		t.Fatalf("selected=%q, want empty", d.Selected)
	}
}

// Round 16: --replay must surface confirmation candidates and preserve the
// original snapshot identity, matching the default CLI path.
func TestR16RouterCLIReplayConfirmationAndSnapshot(t *testing.T) {
	policy := `{"version":2,"min_confidence":0.8,"top_k":5,"single_stage_max_candidates":8,"risk_allowlist":["low"],"confirm_risk":["high"]}`
	input := `{"candidates":[{"id":"tool.x","kind":"tool","name":"X","risk":"high","available":true,"verified":true}],` +
		`"policy":` + policy + `,"actor_permissions":[],"scores":{"tool.x":0.99}}`
	run := func(replay bool) (int, RouterDecision, string) {
		t.Helper()
		var out, errOut bytes.Buffer
		args := []string{"--input", "-"}
		if replay {
			args = append([]string{"--replay"}, args...)
		}
		code := RunRouterCLI(args, strings.NewReader(input), &out, &errOut)
		var d RouterDecision
		if out.Len() > 0 {
			if err := json.Unmarshal(out.Bytes(), &d); err != nil {
				t.Fatalf("decision JSON: %v in %q", err, out.String())
			}
		}
		return code, d, errOut.String()
	}
	plainCode, plain, plainErr := run(false)
	if plainCode != 2 || plain.Status != RouterNeedsConfirmation || plain.Selected != "tool.x" {
		t.Fatalf("plain decision = code:%d %+v stderr:%q", plainCode, plain, plainErr)
	}
	replayCode, replay, replayErr := run(true)
	if replayCode != 2 || replay.Status != RouterNeedsConfirmation || replay.Selected != "tool.x" {
		t.Fatalf("replay decision = code:%d %+v stderr:%q", replayCode, replay, replayErr)
	}
	if replay.SnapshotHash != plain.SnapshotHash {
		t.Fatalf("replay snapshot_hash = %q, want original %q", replay.SnapshotHash, plain.SnapshotHash)
	}
	if len(replay.Candidates) != 1 || replay.Candidates[0] != "tool.x" {
		t.Fatalf("replay candidates = %v, want [tool.x]", replay.Candidates)
	}
}
