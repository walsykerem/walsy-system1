package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"walsy-system1/scripts/verifykit"
)

func TestCheckCurrentRejectsStalePin(t *testing.T) {
	claims := []verifykit.Claim{{ID: "K1", Text: "current claim"}}
	fp := verifykit.FingerprintClaims(claims)
	path := filepath.Join(t.TempDir(), "FINALGATE-CURRENT.txt")
	body := fmt.Sprintf("CLAIMTEXT %064d closed 1/1\nK1   done    0.5000\n", 0)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	err := checkCurrent(path, claims, fp, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "current claim text hashes to "+fp) {
		t.Fatalf("stale pin error = %v, want a clear current-fingerprint message", err)
	}
}

func TestCheckCurrentRejectsOutOfRangeConfidence(t *testing.T) {
	claims := []verifykit.Claim{{ID: "K1", Text: "current claim"}}
	fp := verifykit.FingerprintClaims(claims)
	path := filepath.Join(t.TempDir(), "FINALGATE-CURRENT.txt")
	body := fmt.Sprintf("CLAIMTEXT %s closed 1/1\nK1   done    1.0001\n", fp)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	err := checkCurrent(path, claims, fp, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "out-of-range confidence 1.0001") {
		t.Fatalf("out-of-range error = %v, want a clear confidence message", err)
	}
	body = fmt.Sprintf("CLAIMTEXT %s closed 1/1\nK1   done    0.7900\n", fp)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkCurrent(path, claims, fp, t.TempDir()); err == nil || !strings.Contains(err.Error(), "below the 0.8 close threshold") {
		t.Fatalf("low-confidence error = %v, want a threshold message", err)
	}
}

func TestCheckCurrentRejectsInconsistentVerdictAndAggregate(t *testing.T) {
	claims := []verifykit.Claim{{ID: "K1", Text: "current claim"}}
	fp := verifykit.FingerprintClaims(claims)
	root := t.TempDir()
	cited, err := verifykit.CitedDigest(root, claims)
	if err != nil {
		t.Fatal(err)
	}
	valid := fmt.Sprintf("CLAIMTEXT %s closed 1/1\nK1   done    0.9000\ncited sha256: %s\nVERDICT COMPLETE 1/1\nAGGREGATE 0.9000 mean over 1 closed claims, min 0.9000, open 0\n", fp, cited)
	for _, tc := range []struct{ name, body, want string }{
		{"missing verdict", strings.Replace(valid, "VERDICT COMPLETE 1/1\n", "", 1), "lacks a VERDICT COMPLETE"},
		{"wrong verdict", strings.Replace(valid, "VERDICT COMPLETE 1/1", "VERDICT INCOMPLETE 0/1", 1), "malformed VERDICT"},
		{"missing aggregate", strings.Replace(valid, "AGGREGATE 0.9000 mean over 1 closed claims, min 0.9000, open 0\n", "", 1), "lacks an AGGREGATE"},
		{"wrong aggregate", strings.Replace(valid, "AGGREGATE 0.9000", "AGGREGATE 0.8000", 1), "does not follow"},
		{"open claims", strings.Replace(valid, "open 0", "open 1", 1), "open claims"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(root, "FINALGATE-CURRENT.txt")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := checkCurrent(path, claims, fp, root); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("checkCurrent = %v, want %q", err, tc.want)
			}
		})
	}
	path := filepath.Join(root, "FINALGATE-CURRENT.txt")
	if err := os.WriteFile(path, []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkCurrent(path, claims, fp, root); err != nil {
		t.Fatalf("valid current evidence rejected: %v", err)
	}
}

func k12Root(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	digest := strings.Repeat("a", 64)
	for name, body := range map[string]string{
		"walsy-system1.digest.json":        `{"target":{"file_sha256":"` + digest + `","size":1},"names":"pclntab:1"}`,
		"go.mod":                           "module fixture\n",
		"internal/app/app.go":              "package app\n",
		"internal/app/app_test.go":         "package app\nfunc TestOne(t *testing.T) {}\n",
		"internal/app/web/index.html":      "<html></html>\n",
		"internal/app/web/style.css":       "body{}\n",
		"internal/app/decision_items.json": "{}\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestCheckTranscriptRejectsStaleK12Freshness(t *testing.T) {
	root := k12Root(t)
	digest := strings.Repeat("a", 64)
	inputs, err := verifykit.AppInputDigest(root)
	if err != nil {
		t.Fatal(err)
	}
	valid := "== 4/10 go test -race ==\napp test functions: 1\ninputs sha256: " + inputs + "\n== 5/10 artifact digest ==\nartifact digest: " + digest + "\nPASS 10/10\nEXIT=0\n"
	path := filepath.Join(root, "K12.txt")
	if err := os.WriteFile(path, []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkTranscript(root, path); err != nil {
		t.Fatalf("valid K12 rejected: %v", err)
	}
	for _, tc := range []struct{ name, old, new, want string }{
		{"digest", digest, strings.Repeat("b", 64), "evidence stale: K12.txt digest"},
		{"test count", "app test functions: 1", "app test functions: 2", "evidence stale: K12.txt records 2 app test functions"},
		{"inputs", inputs, strings.Repeat("c", 64), "evidence stale: K12.txt inputs sha256"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stale := strings.Replace(valid, tc.old, tc.new, 1)
			if err := os.WriteFile(path, []byte(stale), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := checkTranscript(root, path); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("checkTranscript = %v, want %q", err, tc.want)
			}
		})
	}
}
