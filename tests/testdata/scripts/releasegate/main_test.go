package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"walsy-system1/internal/app"
	"walsy-system1/scripts/verifykit"
)

func TestVerdict(t *testing.T) {
	cases := []struct {
		name    string
		a       soAnswer
		wantErr bool
	}{
		{"complete high", soAnswer{Type: "choice", Choice: "complete", Confidence: 0.95}, false},
		{"missing type", soAnswer{Choice: "complete", Confidence: 0.95}, true},
		{"wrong type", soAnswer{Type: "score", Choice: "complete", Confidence: 0.95}, true},
		{"incomplete high", soAnswer{Type: "choice", Choice: "incomplete", Confidence: 0.95}, true},
		{"complete low", soAnswer{Type: "choice", Choice: "complete", Confidence: 0.5}, true},
		{"complete probabilities", soAnswer{Type: "choice", Choice: "complete", Confidence: 0.95,
			Probabilities: map[string]float64{"complete": 0.9, "incomplete": 0.1}}, false},
		{"conflicting probabilities", soAnswer{Type: "choice", Choice: "complete", Confidence: 0.95,
			Probabilities: map[string]float64{"complete": 0.2, "incomplete": 0.8}}, true},
		{"bad probability sum", soAnswer{Type: "choice", Choice: "complete", Confidence: 0.95,
			Probabilities: map[string]float64{"complete": 0.9, "incomplete": 0.9}}, true},
		{"noul abstain", soAnswer{Type: "choice", Choice: "complete", Confidence: 0.95, Noul: true}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := verdict(tc.a, 0.8)
			if got := err != nil; got != tc.wantErr {
				t.Fatalf("verdict() error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestFinalStateClaimsOnlyLocalVerification(t *testing.T) {
	for _, want := range []string{"PENDING", "NOT a release decision", "recorded outputs, NOT re-run", "all four local evidence files are required"} {
		if !strings.Contains(finalStateFmt, want) {
			t.Fatalf("finalStateFmt omits %q; do not restore an evidence-free release claim", want)
		}
	}
}

func TestDecodeResponseWithRoutedModel(t *testing.T) {
	const raw = `{"model":"clef","routed_model":"Cloudflare/clef","answers":{"final":{"type":"choice","choice":"complete","confidence":0.97}},"usage":{"total_tokens":10}}`
	out, err := decodeResponse(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("decodeResponse: %v", err)
	}
	if out.RoutedModel != "Cloudflare/clef" {
		t.Fatalf("routed_model = %q", out.RoutedModel)
	}
	if out.Answers["final"].Choice != "complete" {
		t.Fatalf("choice = %q", out.Answers["final"].Choice)
	}
	if out, err := decodeResponse(strings.NewReader(`{"model":"clef","answers":{"final":{"type":"choice","choice":"complete","confidence":0.9,"noul":false}}}`)); err != nil || out.Answers["final"].Noul {
		t.Fatalf("noul=false answer rejected or misdecoded: %v %+v", err, out.Answers["final"])
	}
}

func TestCheckModel(t *testing.T) {
	for _, tc := range []struct {
		name string
		out  soResponse
		pass bool
	}{
		{"empty", soResponse{}, false},
		{"clef", soResponse{Model: "clef"}, true},
		{"routed clef only", soResponse{RoutedModel: "Cloudflare/clef"}, true},
		{"bad model", soResponse{Model: "gpt-4"}, false},
		{"bad routed", soResponse{Model: "clef", RoutedModel: "other/model"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkModel(tc.out)
			if (err == nil) != tc.pass {
				t.Fatalf("checkModel(%+v) = %v, want pass %t", tc.out, err, tc.pass)
			}
		})
	}
}

// fixtureTag and fixtureDigest are what the fixture manifest pins; approval
// config must name both for the gate to accept the release.
const fixtureTag = "0.1.0"

var fixtureBinary = []byte("fixture walsy-system1 binary\n")

var fixtureDigest = func() string {
	sum := sha256.Sum256(fixtureBinary)
	return hex.EncodeToString(sum[:])
}()

func writeEvidence(t *testing.T, root string) {
	t.Helper()
	dir := filepath.Join(root, "scripts", "finalgate", "evidence")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"target":{"file_sha256":"` + fixtureDigest + `","size":123},"names":"pclntab:7"}`
	if err := os.WriteFile(filepath.Join(root, "walsy-system1.digest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "VERIFY.md"), []byte("## Records to fill after the full run\n- size 123 `pclntab:7`, digest `"+fixtureDigest+"`\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "walsy-system1"), fixtureBinary, 0o600); err != nil {
		t.Fatal(err)
	}
	// The claim ids the final gate asserts today; the recorded transcript has
	// to close exactly these.
	var src, transcript strings.Builder
	for i := 1; i <= 24; i++ {
		id := "K" + strconv.Itoa(i)
		fmt.Fprintf(&src, "\t{%q, \"claim %d\"},\n", id, i)
		fmt.Fprintf(&transcript, "%s   done    0.9000\n", id)
	}
	if err := os.WriteFile(filepath.Join(root, "scripts", "finalgate", "main.go"),
		[]byte("package main\n\nvar claims = []claim{\n"+src.String()+"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	appDir := filepath.Join(root, "internal", "app")
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "app.go"), []byte("package app\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "decision_items.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(appDir, "web"), filepath.Join(root, "cmd")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Every cited file carries the anchors and the shape checkEvidence
	// requires, so a fixture is a plausible transcript rather than a stub.
	digest, err := claimTextFingerprint(root)
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := appInputDigest(root)
	if err != nil {
		t.Fatal(err)
	}
	fixtureClaims, err := verifykit.ReadClaims(filepath.Join(root, filepath.FromSlash("scripts/finalgate/main.go")))
	if err != nil {
		t.Fatal(err)
	}
	cited, err := verifykit.CitedDigest(root, fixtureClaims)
	if err != nil {
		t.Fatal(err)
	}
	bodies := []string{
		currentRunMarker + "\napp test functions: 0\nartifact digest: " + fixtureDigest + "\ncited sha256: " + cited + "\nCLAIMTEXT " + digest + " closed 24/24\n" +
			transcript.String() + "AGGREGATE 0.9000 mean over 24 closed claims, min 0.9000, open 0\nVERDICT COMPLETE 24/24\n",
		"== 1/10 gofmt ==\napp test functions: 0\nartifact digest: " + fixtureDigest + "\ninputs sha256: " + inputs + "\nPASS 10/10\nEXIT=0\n",
		"=== RUN   TestEveryDecisionPointSteers\n--- PASS: TestEveryDecisionPointSteers (0.12s)\nPASS\nok  \twalsy-system1\t0.513s\ninputs sha256: " + inputs + "\n",
		"=== RUN   TestEveryDecisionPointLive\n--- PASS: TestEveryDecisionPointLive (10.02s)\nPASS\nok  \twalsy-system1\t10.430s\ninputs sha256: " + historicalK16Inputs + "\n",
	}
	for i, rel := range evidenceFiles {
		body := bodies[i]
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRunRequiresCitedEvidence(t *testing.T) {
	root := t.TempDir()
	if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "evidence missing") {
		t.Fatalf("checkEvidence(empty) = %v, want evidence missing", err)
	}
	writeEvidence(t, root)
	if err := checkEvidence(root); err != nil {
		t.Fatalf("checkEvidence(complete) = %v", err)
	}
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(evidenceFiles[0]))); err != nil {
		t.Fatal(err)
	}
	if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "evidence missing") {
		t.Fatalf("checkEvidence(one missing) = %v, want evidence missing", err)
	}
}

func TestFinalgateEvidenceUnreadableTreeFailsClosed(t *testing.T) {
	root := t.TempDir()
	writeEvidence(t, root)
	appDir := filepath.Join(root, "internal", "app")
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(appDir, "unreadable_test.go")
	if err := os.WriteFile(path, []byte("package app\nfunc TestUnreadable(){}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	err := checkEvidence(root)
	if err == nil || !strings.Contains(err.Error(), "count tests") {
		t.Fatalf("checkEvidence(unreadable test tree) = %v, want fail-closed count error", err)
	}
}

func setFinalgateAnchors(t *testing.T, root, count, digest string) {
	t.Helper()
	rel := filepath.Join(root, filepath.FromSlash(evidenceFiles[0]))
	b, err := os.ReadFile(rel)
	if err != nil {
		t.Fatal(err)
	}
	r := strings.NewReplacer("app test functions: 0", "app test functions: "+count,
		"artifact digest: "+fixtureDigest, "artifact digest: "+digest)
	if err := os.WriteFile(rel, []byte(r.Replace(string(b))), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestFinalgateEvidenceFreshness(t *testing.T) {
	root := t.TempDir()
	rel := filepath.Join(root, filepath.FromSlash(evidenceFiles[0]))
	for _, tc := range []struct{ name, old, new string }{
		{"test count", "app test functions: 0", "app test functions: 1"},
		{"digest", "artifact digest: " + fixtureDigest, "artifact digest: " + strings.Repeat("d", 64)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeEvidence(t, root)
			b, err := os.ReadFile(rel)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(b), tc.old) {
				t.Fatalf("fixture lacks %q", tc.old)
			}
			stale := strings.Replace(string(b), tc.old, tc.new, 1)
			if err := os.WriteFile(rel, []byte(stale), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "evidence stale") {
				t.Fatalf("checkEvidence(stale %s) = %v, want evidence stale", tc.name, err)
			}
		})
	}
}

func TestAppEvidenceFreshnessBindsInputs(t *testing.T) {
	root := t.TempDir()
	writeEvidence(t, root)
	rel := filepath.Join(root, filepath.FromSlash("scripts/finalgate/evidence/K15.txt"))
	raw, err := os.ReadFile(rel)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	old := "inputs sha256: "
	i := strings.Index(body, old)
	if i < 0 {
		t.Fatalf("fixture lacks %q", old)
	}
	stale := body[:i] + "inputs sha256: " + strings.Repeat("b", 64) + "\n"
	if err := os.WriteFile(rel, []byte(stale), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "evidence stale") {
		t.Fatalf("checkEvidence(stale app inputs) = %v, want evidence stale", err)
	}
	if err := os.WriteFile(rel, []byte(body[:i]), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "lacks inputs sha256") {
		t.Fatalf("checkEvidence(missing app inputs) = %v, want missing inputs sha256", err)
	}
	writeEvidence(t, root)
	k16 := filepath.Join(root, filepath.FromSlash("scripts/finalgate/evidence/K16.txt"))
	raw, err = os.ReadFile(k16)
	if err != nil {
		t.Fatal(err)
	}
	body = string(raw)
	i = strings.Index(body, old)
	if i < 0 {
		t.Fatalf("fixture lacks %q in K16", old)
	}
	if err := os.WriteFile(k16, []byte(body[:i]+"inputs sha256: "+strings.Repeat("c", 64)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "evidence stale") {
		t.Fatalf("checkEvidence(stale K16 app inputs) = %v, want evidence stale", err)
	}
	inputs, err := appInputDigest(root)
	if err != nil {
		t.Fatal(err)
	}
	if inputs == historicalK16Inputs {
		t.Fatal("fixture input digest unexpectedly equals the pinned historical K16 digest")
	}
	if err := os.WriteFile(k16, []byte(body[:i]+"inputs sha256: "+inputs+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "evidence stale") {
		t.Fatalf("checkEvidence(K16 hand-edited to current inputs) = %v, want evidence stale", err)
	}
	writeEvidence(t, root)
	if err := os.WriteFile(filepath.Join(root, "internal", "app", "app.go"), []byte("package app\n// changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "evidence stale") {
		t.Fatalf("checkEvidence(changed app source) = %v, want evidence stale", err)
	}
}

func TestFinalgateEvidenceRejectsMalformedFreshnessLines(t *testing.T) {
	root := t.TempDir()
	rel := filepath.Join(root, filepath.FromSlash(evidenceFiles[0]))
	for _, tc := range []struct{ name, old, new string }{
		{"test count", "app test functions: 0", "app test functions: 0 (old)"},
		{"digest", "artifact digest: " + fixtureDigest, "artifact digest: " + fixtureDigest + " (old)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeEvidence(t, root)
			b, err := os.ReadFile(rel)
			if err != nil {
				t.Fatal(err)
			}
			malformed := strings.Replace(string(b), tc.old, tc.new, 1)
			if malformed == string(b) {
				t.Fatalf("fixture lacks %q", tc.old)
			}
			if err := os.WriteFile(rel, []byte(malformed), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "malformed") {
				t.Fatalf("checkEvidence(malformed %s) = %v, want malformed", tc.name, err)
			}
		})
	}
}

func TestFinalgateEvidenceRejectsDuplicateFreshnessLines(t *testing.T) {
	root := t.TempDir()
	rel := filepath.Join(root, filepath.FromSlash(evidenceFiles[0]))
	writeEvidence(t, root)
	b, err := os.ReadFile(rel)
	if err != nil {
		t.Fatal(err)
	}
	duplicate := string(b) + "\napp test functions: 0 (old)\n"
	if err := os.WriteFile(rel, []byte(duplicate), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "malformed") {
		t.Fatalf("checkEvidence(duplicate marker) = %v, want malformed", err)
	}
}

func TestConfigValueFromRejectsUnsafeFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.txt")
	if err := os.WriteFile(path, []byte("evren_api_key=secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := configValueFrom(path, "evren_api_key"); got != "secret" {
		t.Fatalf("configValueFrom(0600) = %q, want secret", got)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := configValueFrom(path, "evren_api_key"); got != "" {
		t.Fatalf("configValueFrom(0644) = %q, want empty", got)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if got := configValueFrom(link, "evren_api_key"); got != "" {
		t.Fatalf("configValueFrom(symlink) = %q, want empty", got)
	}
	big := filepath.Join(dir, "big.txt")
	if err := os.WriteFile(big, []byte(strings.Repeat("x", (1<<20)+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := configValueFrom(big, "evren_api_key"); got != "" {
		t.Fatalf("configValueFrom(oversize) = %q, want empty", got)
	}
}

func TestConfigValueFromMatchesStateReader(t *testing.T) {
	parent := t.TempDir()
	if err := os.Chmod(parent, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, "config.txt")
	body := strings.Join([]string{
		"# comment",
		" so_mode = enforcing ",
		"dup=first",
		"dup= second ",
		"value=a=b=c",
		"blank=   ",
		strings.Repeat("k", 65) + "=dropped",
		"noequals",
	}, "\r\n")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"so_mode", "dup", "value", "blank", "missing"} {
		got := configValueFrom(path, key)
		want := app.ReadSOConfigValue(path, key)
		if got != want {
			t.Fatalf("configValueFrom(%s) = %q, app.ReadSOConfigValue = %q", key, got, want)
		}
	}
	if got := configValueFrom(path, "so_mode"); got != "enforcing" {
		t.Fatalf("configValueFrom(so_mode) = %q, want enforcing", got)
	}
	if got := configValueFrom(path, "dup"); got != "second" {
		t.Fatalf("configValueFrom(dup) = %q, want second", got)
	}
	if err := os.Chmod(parent, 0755); err != nil {
		t.Fatal(err)
	}
	if got := configValueFrom(path, "dup"); got != "" {
		t.Fatalf("configValueFrom on permissive parent = %q, want empty", got)
	}
	if err := os.Chmod(parent, 0700); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyDoesNotGateOnRecordedEvidence(t *testing.T) {
	root, err := findRoot()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "scripts", "verify.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "evidence-refresh.sh") {
		t.Fatal("verify.sh still gates on recorded evidence pins")
	}
	evRoot := t.TempDir()
	writeEvidence(t, evRoot)
	inputs, err := appInputDigest(evRoot)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(evRoot, filepath.FromSlash(evidenceFiles[1]))
	write := func(count string) {
		t.Helper()
		body := k12Body("app test functions: " + count + "\ninputs sha256: " + inputs + "\nartifact digest: " + fixtureDigest)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("0")
	if err := checkEvidence(evRoot); err != nil {
		t.Fatalf("transcript without evidence pins rejected: %v", err)
	}
	write("1")
	if err := checkEvidence(evRoot); err == nil || !strings.Contains(err.Error(), "evidence stale") {
		t.Fatalf("checkEvidence(stale K12) = %v, want evidence stale", err)
	}
}

// k12Body renders the transcript lines verify.sh prints after a real run.
func k12Body(head string) string {
	return head + "\nPASS 10/10\nEXIT=0\n"
}

func TestCheckEvidenceRejectsStaleTranscript(t *testing.T) {
	staleTree := func(t *testing.T, root string) {
		t.Helper()
		dir := filepath.Join(root, "internal", "app")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		src := "package app\n\nfunc TestOne(t *testing.T) {}\n\nfunc TestTwo(t *testing.T) {}\n"
		if err := os.WriteFile(filepath.Join(dir, "x_test.go"), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	k12 := func(t *testing.T, root, body string) {
		t.Helper()
		if !strings.Contains(body, "inputs sha256: ") {
			inputs, err := appInputDigest(root)
			if err != nil {
				t.Fatal(err)
			}
			body = strings.Replace(body, "artifact digest: ", "inputs sha256: "+inputs+"\nartifact digest: ", 1)
		}
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(evidenceFiles[1])), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("test count drift", func(t *testing.T) {
		root := t.TempDir()
		writeEvidence(t, root)
		staleTree(t, root)
		inputs, err := appInputDigest(root)
		if err != nil {
			t.Fatal(err)
		}
		for _, rel := range []string{"scripts/finalgate/evidence/K15.txt"} {
			path := filepath.Join(root, filepath.FromSlash(rel))
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			body := string(raw)
			i := strings.LastIndex(body, "inputs sha256: ")
			if i < 0 {
				t.Fatalf("fixture %s lacks inputs sha256 line", rel)
			}
			if err := os.WriteFile(path, []byte(body[:i]+"inputs sha256: "+inputs+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		setFinalgateAnchors(t, root, "2", fixtureDigest)
		k12(t, root, k12Body("app test functions: 1\nartifact digest: "+fixtureDigest+""))
		if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "evidence stale") {
			t.Fatalf("checkEvidence(stale count) = %v, want evidence stale", err)
		}
		k12(t, root, k12Body("app test functions: 2\nartifact digest: "+fixtureDigest+""))
		if err := checkEvidence(root); err != nil {
			t.Fatalf("checkEvidence(current count) = %v", err)
		}
	})

	t.Run("recorded count with no test tree at all", func(t *testing.T) {
		root := t.TempDir()
		writeEvidence(t, root)
		// No internal/app at all: countAppTests sees 0, so a recorded 758 can
		// only mean the evidence and this tree describe different code.
		k12(t, root, k12Body("app test functions: 758\nartifact digest: "+fixtureDigest))
		if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "evidence stale") {
			t.Fatalf("checkEvidence(no test tree) = %v, want evidence stale", err)
		}
	})

	t.Run("failed run recorded", func(t *testing.T) {
		root := t.TempDir()
		writeEvidence(t, root)
		k12(t, root, "app test functions: 0\nartifact digest: "+fixtureDigest+"\nPASS 10/10\nEXIT=1\n")
		if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "evidence records a failed run") {
			t.Fatalf("checkEvidence(failed run) = %v, want failed run", err)
		}
	})

	t.Run("digest drift", func(t *testing.T) {
		root := t.TempDir()
		writeEvidence(t, root)
		manifest := `{"target":{"file_sha256":"` + strings.Repeat("a", 64) + `","size":123},"names":"pclntab:7"}`
		if err := os.WriteFile(filepath.Join(root, "walsy-system1.digest.json"), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
		doc := "## Records to fill after the full run\n- size 123 `pclntab:7`, digest `" + strings.Repeat("a", 64) + "`\n"
		if err := os.WriteFile(filepath.Join(root, "docs", "VERIFY.md"), []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
		setFinalgateAnchors(t, root, "0", strings.Repeat("a", 64))
		k12(t, root, k12Body("app test functions: 0\nartifact digest: "+strings.Repeat("b", 64)))
		if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "evidence stale") {
			t.Fatalf("checkEvidence(stale digest) = %v, want evidence stale", err)
		}
		k12(t, root, k12Body("app test functions: 0\nartifact digest: "+strings.Repeat("a", 64)))
		if err := checkEvidence(root); err != nil {
			t.Fatalf("checkEvidence(current digest) = %v", err)
		}
	})
	t.Run("hand-written exit line", func(t *testing.T) {
		root := t.TempDir()
		writeEvidence(t, root)
		k12(t, root, "app test functions: 0\nartifact digest: "+fixtureDigest+"\nEXIT=0\n")
		if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "want a PASS n/10 verdict then EXIT=0") {
			t.Fatalf("checkEvidence(no verdict) = %v, want refusal of a bare EXIT line", err)
		}
	})

	t.Run("verdict claims a stage it skipped", func(t *testing.T) {
		root := t.TempDir()
		writeEvidence(t, root)
		k12(t, root, "app test functions: 0\nartifact digest: "+fixtureDigest+"\nSKIP 9/10: M1 approval pending\nPASS 10/10\nEXIT=0\n")
		if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "does not add up") {
			t.Fatalf("checkEvidence(skip hidden in verdict) = %v, want does not add up", err)
		}
	})

	t.Run("verdict hides one of two skips", func(t *testing.T) {
		root := t.TempDir()
		writeEvidence(t, root)
		k12(t, root, "app test functions: 0\nartifact digest: "+fixtureDigest+"\nSKIP 5/10: artifact stage 5\nSKIP 9/10: M1 approval pending\nPASS 9/10, skipped: 9\nEXIT=0\n")
		if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "does not add up") {
			t.Fatalf("checkEvidence(short skip list) = %v, want does not add up", err)
		}
	})

	t.Run("verdict lists a stage with no skip line", func(t *testing.T) {
		root := t.TempDir()
		writeEvidence(t, root)
		k12(t, root, "app test functions: 0\nartifact digest: "+fixtureDigest+"\nPASS 9/10, skipped: 9\nEXIT=0\n")
		if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "no SKIP 9/10 line") {
			t.Fatalf("checkEvidence(unrecorded skip) = %v, want no SKIP line refusal", err)
		}
	})

	// verify.sh prints a SKIP line only for its opt-in stages 5 and 9; a
	// transcript that fabricates nine skipped stages must not add up to a pass.
	t.Run("verdict claims stages verify.sh cannot skip", func(t *testing.T) {
		root := t.TempDir()
		writeEvidence(t, root)
		var b strings.Builder
		b.WriteString("app test functions: 0\nartifact digest: " + fixtureDigest + "\n")
		var listed []string
		for i := 1; i <= 9; i++ {
			fmt.Fprintf(&b, "SKIP %d/10: fabricated\n", i)
			listed = append(listed, strconv.Itoa(i))
		}
		b.WriteString("PASS 1/10, skipped: " + strings.Join(listed, " ") + "\nEXIT=0\n")
		k12(t, root, b.String())
		if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "only skips stages 5 and 9") {
			t.Fatalf("checkEvidence(fabricated skips) = %v, want opt-in-stage refusal", err)
		}
	})

	t.Run("single opt-in skip accepted", func(t *testing.T) {
		root := t.TempDir()
		writeEvidence(t, root)
		k12(t, root, "app test functions: 0\nartifact digest: "+fixtureDigest+"\nSKIP 9/10: M1 approval pending\nPASS 9/10, skipped: 9\nEXIT=0\n")
		if err := checkEvidence(root); err != nil {
			t.Fatalf("checkEvidence(opt-in skip) = %v", err)
		}
	})
}

// TestCheckEvidenceRejectsSummaries proves a file that carries the anchors
// but not the run is refused: the release gate must not accept a summary of a
// run as the run itself.
func TestCheckEvidenceRejectsSummaries(t *testing.T) {
	t.Run("final gate summary instead of the transcript", func(t *testing.T) {
		root := t.TempDir()
		writeEvidence(t, root)
		claimDigest, err := claimTextFingerprint(root)
		if err != nil {
			t.Fatal(err)
		}
		fixtureClaims, err := verifykit.ReadClaims(filepath.Join(root, filepath.FromSlash("scripts/finalgate/main.go")))
		if err != nil {
			t.Fatal(err)
		}
		cited, err := verifykit.CitedDigest(root, fixtureClaims)
		if err != nil {
			t.Fatal(err)
		}
		summary := currentRunMarker + "\napp test functions: 0\nartifact digest: " + fixtureDigest + "\ncited sha256: " + cited + "\nCLAIMTEXT " + claimDigest + "\nK1 done 0.9000\nAGGREGATE 0.9000 mean over 1 closed claims, min 0.9000, open 0\nVERDICT COMPLETE 1/1\n"
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(evidenceFiles[0])), []byte(summary), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "does not record claim") {
			t.Fatalf("checkEvidence(summary) = %v, want refusal", err)
		}
	})
	t.Run("test transcript without the package result", func(t *testing.T) {
		root := t.TempDir()
		writeEvidence(t, root)
		partial := "=== RUN   TestEveryDecisionPointSteers\n--- PASS: TestEveryDecisionPointSteers (0.12s)\n"
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(evidenceFiles[2])), []byte(partial), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "package result line") {
			t.Fatalf("checkEvidence(test summary) = %v, want refusal", err)
		}
	})
	t.Run("verify transcript without the digest", func(t *testing.T) {
		root := t.TempDir()
		writeEvidence(t, root)
		noDigest := "app test functions: 0\nartifact digest: nil\nPASS 10/10\nEXIT=0\n"
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(evidenceFiles[1])), []byte(noDigest), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "64-hex artifact digest") {
			t.Fatalf("checkEvidence(no digest) = %v, want refusal", err)
		}
	})
	// A per-claim score is the source of the aggregate. Editing one up while
	// leaving the mean untouched must not close the gate.
	t.Run("claim score that the aggregate does not follow", func(t *testing.T) {
		root := t.TempDir()
		writeEvidence(t, root)
		p := filepath.Join(root, filepath.FromSlash(evidenceFiles[0]))
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		edited := strings.Replace(string(raw), "K1   done    0.9000", "K1   done    0.9999", 1)
		if edited == string(raw) {
			t.Fatal("fixture has no K1 score to edit")
		}
		if err := os.WriteFile(p, []byte(edited), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "does not follow from the recorded claim confidences") {
			t.Fatalf("checkEvidence(edited score) = %v, want aggregate refusal", err)
		}
	})

}

func writeConfig(t *testing.T, home, owner string) {
	t.Helper()
	dir := filepath.Join(home, ".walsy-system1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := "m1_approval_owner=" + owner + "\n"
	if owner != "" {
		// The gate binds approval to this tag and binary digest.
		body += "m1_approval_tag=" + fixtureTag + "\nm1_approval_digest=" + fixtureDigest + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "config.txt"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestApprovalOwnerBinding(t *testing.T) {
	for _, tc := range []struct {
		name, env, cfg, want string
	}{
		{"both same", "alice", "alice", "alice"},
		{"env only", "alice", "", ""},
		{"config only", "", "alice", ""},
		{"mismatch", "alice", "bob", ""},
		{"empty", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			writeConfig(t, home, tc.cfg)
			t.Setenv("RELEASE_APPROVAL", tc.env)
			got, err := approvalOwner(fixtureTag, fixtureDigest)
			if got != tc.want || (err == nil) != (tc.want != "") {
				t.Fatalf("approvalOwner() = %q, %v, want %q", got, err, tc.want)
			}
		})
	}
	// An approval recorded for another build must not authorise this one.
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeConfig(t, home, "alice")
	t.Setenv("RELEASE_APPROVAL", "alice")
	for _, tc := range []struct{ name, tag, digest, want string }{
		{"other tag", "0.2.0", fixtureDigest, "approval is for tag"},
		{"other binary", fixtureTag, strings.Repeat("d", 64), "approval is for binary"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := approvalOwner(tc.tag, tc.digest); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("approvalOwner(%q, %q) = %v, want %q", tc.tag, tc.digest, err, tc.want)
			}
		})
	}
}

func TestLocalEvidenceAndRunState(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "release.tag"), []byte("0.1.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "CHANGELOG.md"), []byte("# 0.1.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeEvidence(t, root)
	if !strings.Contains(localEvidence(root), "== 1/10 gofmt ==") {
		t.Fatal("localEvidence omitted recorded evidence")
	}
	if got := localEvidence(t.TempDir()); !strings.Contains(got, "no local evidence") {
		t.Fatalf("empty evidence = %q", got)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	writeConfig(t, home, "alice")
	t.Setenv("RELEASE_APPROVAL", "alice")
	t.Setenv("EVREN_API_KEY", "dummy-key-not-a-secret")
	var gotState string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body struct {
			State string `json:"state"`
		}
		_ = json.Unmarshal(b, &body)
		gotState = body.State
		_, _ = io.WriteString(w, `{"model":"clef","routed_model":"Cloudflare/clef","answers":{"final":{"type":"choice","choice":"complete","confidence":0.9}}}`)
	}))
	defer srv.Close()
	t.Setenv("WALSY_SO_ENDPOINT", srv.URL)
	t.Chdir(root)
	if err := run(0.8); err != nil {
		t.Fatalf("run: %v", err)
	}
	for _, want := range []string{"0.1.0", "scripts/finalgate/evidence/K12.txt", "== 1/10 gofmt ==", "M1 approval owner: alice", "approval config-asserted", "NOT signature-verified"} {
		if !strings.Contains(gotState, want) {
			t.Fatalf("state %q omits %q", gotState, want)
		}
	}
	for _, stale := range []string{"70/70", "MANIFEST", "race suite green", "ascii clean", "recon digest current", "stages 1-8 green"} {
		if strings.Contains(gotState, stale) {
			t.Fatalf("state %q still claims unverified %q", gotState, stale)
		}
	}
}

func TestRunRejectsApprovalBypass(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "release.tag"), []byte("0.1.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "CHANGELOG.md"), []byte("# 0.1.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeEvidence(t, root)
	t.Chdir(root)
	t.Setenv("EVREN_API_KEY", "dummy-key-not-a-secret")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"model":"clef","answers":{"final":{"type":"choice","choice":"complete","confidence":0.9}}}`)
	}))
	defer srv.Close()
	t.Setenv("WALSY_SO_ENDPOINT", srv.URL)
	for _, tc := range []struct {
		name, env, cfg, want string
	}{
		{"env only bypass", "alice", "", "approval requires both"},
		{"config only bypass", "", "alice", "approval requires both"},
		{"mismatch", "alice", "bob", "approval mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			writeConfig(t, home, tc.cfg)
			t.Setenv("RELEASE_APPROVAL", tc.env)
			if err := run(0.8); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("run error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestRunRejectsBadVerdictSchemaAndModel(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "release.tag"), []byte("0.1.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "CHANGELOG.md"), []byte("# 0.1.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeEvidence(t, root)
	t.Chdir(root)
	t.Setenv("EVREN_API_KEY", "dummy-key-not-a-secret")
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeConfig(t, home, "alice")
	t.Setenv("RELEASE_APPROVAL", "alice")
	for _, tc := range []struct {
		name, reply, want string
	}{
		{"missing type", `{"model":"clef","answers":{"final":{"choice":"complete","confidence":0.9}}}`, "not choice"},
		{"wrong type", `{"model":"clef","answers":{"final":{"type":"score","choice":"complete","confidence":0.9}}}`, "not choice"},
		{"wrong model", `{"model":"gpt-4","answers":{"final":{"type":"choice","choice":"complete","confidence":0.9}}}`, "not clef"},
		{"correct", `{"model":"clef","routed_model":"Cloudflare/clef","answers":{"final":{"type":"choice","choice":"complete","confidence":0.9}}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, tc.reply)
			}))
			defer srv.Close()
			t.Setenv("WALSY_SO_ENDPOINT", srv.URL)
			err := run(0.8)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("run: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("run error = %v, want %q", err, tc.want)
			}
		})
	}
}

// The transcript files the repo carries must be present, non-empty and current.
// checkEvidence applies its anchor/shape/freshness checks to the shipped files;
// this test also pins the historical record so a later run cannot overwrite it.
func TestShippedEvidencePresentAndCurrent(t *testing.T) {
	root, err := findRoot()
	if err != nil {
		t.Fatalf("repo root not found: %v", err)
	}
	hist, err := os.ReadFile(filepath.Join(root, filepath.FromSlash("scripts/finalgate/evidence/FINALGATE-R9.txt")))
	if err != nil {
		t.Fatal(err)
	}
	if err := checkEvidence(root); err != nil {
		t.Fatalf("checkEvidence(root): %v", err)
	}
	after, err := os.ReadFile(filepath.Join(root, filepath.FromSlash("scripts/finalgate/evidence/FINALGATE-R9.txt")))
	if err != nil {
		t.Fatal(err)
	}
	if string(hist) != string(after) {
		t.Fatal("shipped historical evidence was modified")
	}
}

func TestRunRejectsBinaryThatDiffersFromManifest(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "release.tag"), []byte("0.1.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "CHANGELOG.md"), []byte("# 0.1.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeEvidence(t, root)
	if err := os.WriteFile(filepath.Join(root, "walsy-system1"), []byte("rebuilt after approval\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeConfig(t, home, "alice")
	t.Setenv("RELEASE_APPROVAL", "alice")
	t.Setenv("EVREN_API_KEY", "dummy-key-not-a-secret")
	var called bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		_, _ = io.WriteString(w, `{"model":"clef","answers":{"final":{"type":"choice","choice":"complete","confidence":0.9}}}`)
	}))
	defer srv.Close()
	t.Setenv("WALSY_SO_ENDPOINT", srv.URL)
	t.Chdir(root)
	if err := run(0.8); err == nil || !strings.Contains(err.Error(), "release binary sha256") {
		t.Fatalf("run error = %v, want release binary sha256 mismatch", err)
	}
	if called {
		t.Fatal("System One called despite binary mismatch")
	}
}
