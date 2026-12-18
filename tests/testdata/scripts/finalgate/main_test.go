package main

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// excerpt inlines the cited bytes, so the resolver can prove a cited line
// exists rather than trusting plausible prose.
func TestExcerptInlinesCitedArtifact(t *testing.T) {
	t.Chdir("../..")
	// Find the cited line by content: production edits move `decide: ` between
	// line numbers; the invariant is that those exact bytes get inlined.
	b, err := os.ReadFile("internal/app/decision_bridge.go")
	if err != nil {
		t.Fatal(err)
	}
	line := 0
	for i, l := range strings.Split(string(b), "\n") {
		if strings.Contains(l, `"decide: "`) {
			line = i + 1
			break
		}
	}
	if line == 0 {
		t.Fatal(`internal/app/decision_bridge.go: no line contains "decide: "`)
	}
	ex, err := excerpt(citation{"internal/app/decision_bridge.go", line, line})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ex, "decide: ") {
		t.Fatalf("cited line not inlined:\n%s", ex)
	}
}

// Every shipped claim must resolve the artifacts it cites; a drift (moved file
// or line) fails here instead of silently marking the claim OPEN at run time.
func TestAllClaimsResolve(t *testing.T) {
	t.Chdir("../..")
	for _, c := range claims {
		if err := resolve(c); err != nil {
			t.Errorf("%s: %v", c.id, err)
		}
	}
}

// A missing citation, path or out-of-range line must fail closed: resolve
// returns an error so the claim is counted OPEN instead of scored.
func TestResolveFailsClosed(t *testing.T) {
	t.Chdir("../..")
	if err := resolve(claim{"K", "no path named here"}); err == nil {
		t.Fatal("missing citation did not fail closed")
	}
	if err := resolve(claim{"K", "see no_such_file.go:1"}); err == nil {
		t.Fatal("missing cited path did not fail closed")
	}
	if err := resolve(claim{"K", "see internal/app/decision_bridge.go:99999"}); err == nil {
		t.Fatal("out-of-range cited line did not fail closed")
	}
	if err := resolve(claim{"K", "see internal/app/decision_bridge.go:0"}); err == nil {
		t.Fatal("zero cited line did not fail closed")
	}
	if err := resolve(claim{"K", "see internal/app/decision_bridge.go:0-1"}); err == nil {
		t.Fatal("zero-start cited range did not fail closed")
	}
	// A real file and a real line are not evidence: the window around the cited
	// line has to name something the claim names. A blank window must fail.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "blank.txt"), []byte("\n\n\n\n\n\n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "named.txt"), []byte("first\nzzznamedproof line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	if err := resolve(claim{"K", "the zzznamedproof holds; see blank.txt:3"}); err == nil {
		t.Fatal("cited blank window did not fail closed")
	}
	if err := resolve(claim{"K", "the zzznamedproof holds; see named.txt:2"}); err != nil {
		t.Fatalf("cited positive control did not resolve: %v", err)
	}
}

// A citation that lands on a comment above the code, or one that only matches
// because a neighbouring line says it, does not cite the proof it claims.
func TestResolveRejectsCommentOnlyCitation(t *testing.T) {
	t.Chdir("../..")
	c := citation{path: "internal/app/final_audit.go", from: 96, to: 96}
	text, err := span(c)
	if err != nil {
		t.Fatal(err)
	}
	if !commentOnly(text) {
		t.Fatalf("fixture line is not a comment: %q", text)
	}
	err = resolve(claim{"K", "riskCovered is not coverage from a done entry naming the risk; see internal/app/final_audit.go:96"})
	if err == nil || !strings.Contains(err.Error(), "only a comment") {
		t.Fatalf("comment-only citation error = %v, want only-a-comment failure", err)
	}
}

// A K12 claim that says the transcript digest equals the manifest must fail
// when the cited transcript still records an older binary.
func TestResolveRejectsStaleK12Digest(t *testing.T) {
	dir := t.TempDir()
	evdir := filepath.Join(dir, "scripts", "finalgate", "evidence")
	if err := os.MkdirAll(evdir, 0o755); err != nil {
		t.Fatal(err)
	}
	live := strings.Repeat("b", 64)
	stale := strings.Repeat("a", 64)
	manifest := []byte(`{"target":{"file_sha256":"` + live + `"}}`)
	if err := os.WriteFile(filepath.Join(dir, "walsy-system1.digest.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	k12 := filepath.Join(evdir, "K12.txt")
	write := func(digest string) {
		body := "FINALGATE RUN CURRENT\napp test functions: 886\nartifact digest: " + digest + "\nPASS 9/10, skipped: 9\nEXIT=0\n"
		if err := os.WriteFile(k12, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	claimText := "artifact digest equal to walsy-system1.digest.json:1; cited scripts/finalgate/evidence/K12.txt"
	write(stale)
	t.Chdir(dir)
	if err := resolve(claim{"K12", claimText}); err == nil || !strings.Contains(err.Error(), "evidence stale") {
		t.Fatalf("stale K12 digest error = %v, want evidence stale", err)
	}
	write(live)
	if err := resolve(claim{"K12", claimText}); err != nil {
		t.Fatalf("matching K12 digest did not resolve: %v", err)
	}
}

// The digest fixture is the SHA source for shipped claim evidence. Checking its
// shape here keeps a malformed target.file_sha256 from passing a claim in
// main.go; this test does not edit or re-score the claims themselves.
func TestDigestFileSHAIs64Hex(t *testing.T) {
	t.Chdir("../..")
	b, err := os.ReadFile("walsy-system1.digest.json")
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Target struct {
			FileSHA256 string `json:"file_sha256"`
		} `json:"target"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	s := d.Target.FileSHA256
	if len(s) != 64 || strings.ToLower(s) != s {
		t.Fatalf("target.file_sha256 must be 64 lowercase hex chars, got %q", s)
	}
	if _, err := hex.DecodeString(s); err != nil {
		t.Fatalf("target.file_sha256 is not hex: %v", err)
	}
}

// The K12 claim quotes the test-function count that scripts/verify.sh prints;
// a stale number would let the recorded verdict describe another tree.
func TestK12ClaimQuotesLiveTestCount(t *testing.T) {
	t.Chdir("../..")
	files, err := filepath.Glob("internal/app/*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	live := 0
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "func Test") {
				live++
			}
		}
	}
	want := "app test functions: " + strconv.Itoa(live)
	for _, c := range claims {
		if c.id == "K12" && !strings.Contains(c.text, want) {
			t.Errorf("K12 claim does not quote %q", want)
		}
	}
	ev, err := os.ReadFile("scripts/finalgate/evidence/K12.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ev), want) {
		t.Errorf("K12.txt does not record %q", want)
	}
}

// A `(:line)` shorthand continues the path a claim named just before it, so a
// second citation to the same file is checked rather than silently ignored.
func TestCitationsExpandShorthand(t *testing.T) {
	t.Chdir("../..")
	got := citations("internal/app/write_guard.go:105 plus (:130) and (:399-400)")
	// splitCite leaves hi 0 for a single-line cite; window/span treat hi < lo as
	// lo, so the shorthand only has to carry the right path and line.
	want := []citation{
		{"internal/app/write_guard.go", 105, 0},
		{"internal/app/write_guard.go", 130, 0},
		{"internal/app/write_guard.go", 399, 400},
	}
	if len(got) != len(want) {
		t.Fatalf("citations = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("citations[%d] = %v, want %v", i, got[i], want[i])
		}
	}
	if got := citations("see (:12) only"); len(got) != 0 {
		t.Fatalf("shorthand with no earlier path became a citation: %v", got)
	}
}
