package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeCurrentEvidence(t *testing.T, root, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(currentFinalgateEvidence)), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readCurrentEvidence(t *testing.T, root string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(currentFinalgateEvidence)))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// mirrorRepoRoot copies only the inputs checkEvidence recomputes from the
// tree, so the real finalgate transcript can be validated against it.
func mirrorRepoRoot(t *testing.T, currentBody string) string {
	t.Helper()
	repo, err := findRoot()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	copyOne := func(rel string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{"scripts/finalgate/main.go", "walsy-system1.digest.json", "scripts/finalgate/evidence/K12.txt", "scripts/finalgate/evidence/K15.txt", "scripts/finalgate/evidence/K16.txt", "scripts/relay56/TRANSCRIPT.txt", "scripts/verify.sh"} {
		copyOne(rel)
	}
	names, err := filepath.Glob(filepath.Join(repo, "internal", "app", "*.go"))
	if err != nil || len(names) == 0 {
		t.Fatalf("cannot list app sources: %v", err)
	}
	for _, name := range names {
		copyOne(filepath.ToSlash(strings.TrimPrefix(name, repo+string(os.PathSeparator))))
	}
	copyOne("internal/app/decision_items.json")
	writeCurrentEvidence(t, root, currentBody)
	return root
}

// A real finalgate run against a local mock must produce a transcript the
// release gate accepts unchanged: no hand-edited anchors or fingerprint.
func TestFreshFinalgateTranscriptSatisfiesReleaseGate(t *testing.T) {
	repo, err := findRoot()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"model":"clef","answers":{"claim":{"type":"choice","choice":"done","confidence":0.95}}}`)
	}))
	defer srv.Close()
	cmd := exec.Command("go", "run", "./scripts/finalgate", "-so-final-complete", "0.8")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "EVREN_API_KEY=mock-not-a-real-key", "WALSY_SO_ENDPOINT="+srv.URL)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("finalgate run failed: %v; stderr: %s", err, stderr.String())
	}
	body := string(out)
	for _, want := range []string{currentRunMarker, "app test functions: ", "artifact digest: ", "CLAIMTEXT "} {
		if !strings.Contains(body, want) {
			t.Fatalf("fresh finalgate output omits %q:\n%s", want, body)
		}
	}
	root := mirrorRepoRoot(t, body)
	if err := checkEvidence(root); err != nil {
		t.Fatalf("fresh finalgate transcript rejected by release gate: %v\n%s", err, body)
	}
}

// Copying the round-9 record into the current evidence path must not pass:
// historical scores are not a current successful run.
func TestHistoricalEvidenceRejectedAsCurrent(t *testing.T) {
	root := t.TempDir()
	writeEvidence(t, root)
	repo, err := findRoot()
	if err != nil {
		t.Fatal(err)
	}
	hist, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash("scripts/finalgate/evidence/FINALGATE-R9.txt")))
	if err != nil {
		t.Fatal(err)
	}
	writeCurrentEvidence(t, root, string(hist))
	if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "historical record") {
		t.Fatalf("checkEvidence(historical as current) = %v, want historical record refusal", err)
	}
}

// The shipped round-9 record stays bound to its original claim fingerprint
// and score text. It must not be refreshed to the current K3 claim.
func TestHistoricalFingerprintPinned(t *testing.T) {
	repo, err := findRoot()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash("scripts/finalgate/evidence/FINALGATE-R9.txt")))
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	for _, want := range []string{
		"CLAIMTEXT " + historicalClaimFingerprint,
		"K3   done    0.8483",
		"AGGREGATE 0.8570",
		"VERDICT COMPLETE 24/24",
		"K3 changed in R24",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("historical record lost %q", want)
		}
	}
	if strings.Contains(body, "62c78e3b49b0bc1ec317b984ed14744a019e1374388a3d598ad879ad745dc45d") {
		t.Fatal("historical fingerprint was refreshed to the post-R24 claim text")
	}
	current, err := claimTextFingerprint(repo)
	if err != nil {
		t.Fatal(err)
	}
	if current == historicalClaimFingerprint {
		t.Fatal("current claim text unexpectedly equals the historical fingerprint")
	}
}

// R24 changed K3 but R25 only refreshed the fingerprint. Reusing the old K3
// score with the new claim text must be refused, not silently certified.
func TestChangedClaimRejectsOldScore(t *testing.T) {
	root := t.TempDir()
	writeEvidence(t, root)
	before := readCurrentEvidence(t, root)
	if !strings.Contains(before, "K3   done    0.9000") {
		t.Fatal("fixture lost its K3 score line")
	}
	src := filepath.Join(root, "scripts", "finalgate", "main.go")
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"claim 3"`) {
		t.Fatal("fixture lost the K3 claim line")
	}
	changed := strings.Replace(string(raw), `"claim 3"`, `"claim 3 rescored required"`, 1)
	if err := os.WriteFile(src, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "claim text differs") {
		t.Fatalf("checkEvidence(changed claim, old score) = %v, want claim text refusal", err)
	}
}

// A fingerprint alone proves the claim text was hashed, not that it was
// graded: it must arrive bound to the closed count of the run that produced
// the verdict lines in the same transcript.
func TestFingerprintMustComeFromTheScoredRun(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		mutate     func(string) string
	}{
		{"zero closed claims", "closed", func(b string) string {
			return strings.Replace(b, "closed 24/24", "closed 0/24", 1)
		}},
		{"fingerprint without this run's counts", "malformed CLAIMTEXT", func(b string) string {
			return strings.Replace(b, " closed 24/24", "", 1)
		}},
		{"no claim verdict lines", "does not record claim", func(b string) string {
			var kept []string
			for _, line := range strings.Split(b, "\n") {
				if !strings.HasPrefix(line, "K") {
					kept = append(kept, line)
				}
			}
			return strings.Join(kept, "\n")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeEvidence(t, root)
			writeCurrentEvidence(t, root, tc.mutate(readCurrentEvidence(t, root)))
			if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("checkEvidence(%s) = %v, want %q", tc.name, err, tc.want)
			}
		})
	}
}

// A current run that is not COMPLETE must not satisfy the gate even with all
// metadata anchors present.
func TestIncompleteCurrentRunRejected(t *testing.T) {
	root := t.TempDir()
	writeEvidence(t, root)
	body := strings.Replace(readCurrentEvidence(t, root), "VERDICT COMPLETE 24/24", "VERDICT INCOMPLETE 0/24", 1)
	writeCurrentEvidence(t, root, body)
	if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "VERDICT COMPLETE") {
		t.Fatalf("checkEvidence(incomplete current run) = %v, want incomplete verdict refusal", err)
	}
}
