package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func docfactsRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func trackedGo(t *testing.T, root string) []string {
	t.Helper()
	cmd := exec.Command("git", "ls-files", "-s", "-z")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, rec := range bytes.Split(out, []byte{0}) {
		head, path, ok := bytes.Cut(rec, []byte{'\t'})
		if !ok || !bytes.HasSuffix(path, []byte(".go")) {
			continue
		}
		fields := strings.Fields(string(head))
		if len(fields) == 0 || fields[0] == "120000" {
			continue
		}
		paths = append(paths, string(path))
	}
	return paths
}

func grouped(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "." + s[i:]
	}
	return s
}

func TestDocsMatchDerivedFacts(t *testing.T) {
	root := docfactsRoot(t)
	var testFiles, testLines, testFuncs, prodLines, prodFiles int
	funcRe := regexp.MustCompile(`(?m)^func Test`)
	for _, path := range trackedGo(t, root) {
		b, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(path, "_test.go") || strings.HasPrefix(path, "tests/") {
			testFiles++
			testLines += bytes.Count(b, []byte("\n"))
			testFuncs += len(funcRe.FindAll(b, -1))
			continue
		}
		prodFiles++
		prodLines += bytes.Count(b, []byte("\n"))
	}

	all := exec.Command("git", "ls-files", "-z")
	all.Dir = root
	allOut, err := all.Output()
	if err != nil {
		t.Fatal(err)
	}
	var simFiles, simLines, fixFiles, fixLines int
	for _, raw := range bytes.Split(allOut, []byte{0}) {
		path := string(raw)
		if path == "" {
			continue
		}
		base := filepath.Base(path)
		if !strings.HasPrefix(base, "sim_") && !strings.HasPrefix(base, "fix") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(base, "sim_") {
			simFiles++
			simLines += bytes.Count(b, []byte("\n"))
			continue
		}
		fixFiles++
		fixLines += bytes.Count(b, []byte("\n"))
	}

	evidence, err := os.ReadFile(filepath.Join(root, "scripts/finalgate/evidence/FINALGATE-CURRENT.txt"))
	if err != nil {
		t.Fatal(err)
	}
	aggregate := regexp.MustCompile(`(?m)^AGGREGATE ([0-9.]+) mean over 24 closed claims, min ([0-9.]+), open 0$`).FindSubmatch(evidence)
	if aggregate == nil {
		t.Fatal("FINALGATE-CURRENT.txt has no AGGREGATE line")
	}
	mean, minScore := string(aggregate[1]), string(aggregate[2])

	mainGo, err := os.ReadFile(filepath.Join(root, "scripts/finalgate/main.go"))
	if err != nil {
		t.Fatal(err)
	}
	mainLines := strings.Split(string(mainGo), "\n")
	k16Line, claimsStart, claimsEnd := -1, -1, -1
	for i, line := range mainLines {
		if strings.Contains(line, `{"K16",`) {
			k16Line = i + 1
		}
		if strings.Contains(line, "var claims = []claim{") {
			claimsStart = i + 1
			for j := i + 1; j < len(mainLines); j++ {
				if mainLines[j] == "}" {
					claimsEnd = j + 1
					break
				}
			}
		}
	}
	if k16Line < 0 || claimsEnd < 0 {
		t.Fatalf("claim locations not found: K16=%d claims=%d-%d", k16Line, claimsStart, claimsEnd)
	}

	mapDoc, err := os.ReadFile(filepath.Join(root, "docs/IMPROVEMENT_MAP.md"))
	if err != nil {
		t.Fatal(err)
	}
	verifyDoc, err := os.ReadFile(filepath.Join(root, "docs/VERIFY.md"))
	if err != nil {
		t.Fatal(err)
	}

	checks := []struct {
		name, doc, want string
	}{
		{"test files", string(mapDoc), fmt.Sprintf("%d dosya", testFiles)},
		{"test lines", string(mapDoc), fmt.Sprintf("%s sat\u0131r", grouped(testLines))},
		{"test funcs", string(mapDoc), fmt.Sprintf("%d test fonksiyonu", testFuncs)},
		{"prod lines", string(mapDoc), fmt.Sprintf("%s sat\u0131r", grouped(prodLines))},
		{"prod files", string(mapDoc), fmt.Sprintf("%d production Go files", prodFiles)},
		{"prod files tr", string(mapDoc), fmt.Sprintf("%d \u00fcretim Go dosyas\u0131n\u0131n", prodFiles)},
		{"sim files", string(mapDoc), fmt.Sprintf("%d sim_* files are %d LOC", simFiles, simLines)},
		{"fix files", string(mapDoc), fmt.Sprintf("%d fix* files are %d LOC", fixFiles, fixLines)},
		{"model", string(mapDoc), "modeli `clef`"},
		{"aggregate", string(mapDoc), fmt.Sprintf("aggregate %s and minimum score %s", mean, minScore)},
		{"verify aggregate", string(verifyDoc), fmt.Sprintf("AGGREGATE %s mean over 24 closed claims, min %s", mean, minScore)},
		{"K16 line", string(verifyDoc), fmt.Sprintf("main.go:%d", k16Line)},
		{"claims slice", string(verifyDoc), fmt.Sprintf("main.go:%d-%d", claimsStart, claimsEnd)},
	}
	for _, c := range checks {
		if !strings.Contains(c.doc, c.want) {
			t.Errorf("%s: docs do not contain %q", c.name, c.want)
		}
	}
	combined := string(mapDoc) + string(verifyDoc)
	for _, stale := range []string{
		"Cloudflare/clef", "evren/laya-tr-v5", "aggregate 0.8581", "minimum score 0.8011",
		"AGGREGATE 0.8581", "min 0.8011", "main.go:63", "main.go:48-72",
		"59297", "1056 test fonksiyonu", "921 app testi", "79 sim_*", "33 fix*",
		"58-production-file", "1850 sat\u0131r", "2432 sat\u0131r", "1135 lines",
	} {
		if strings.Contains(combined, stale) {
			t.Errorf("stale fact %q is still documented", stale)
		}
	}
}

func TestImprovementMapF10HelpersResolve(t *testing.T) {
	root := docfactsRoot(t)
	doc, err := os.ReadFile(filepath.Join(root, "docs", "IMPROVEMENT_MAP.md"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(root, "internal", "app", "textnorm.go"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(src), "\n")
	for _, want := range []struct {
		name string
		line int
	}{
		{"validKey", 16}, {"foldKeyState", 38},
		{"stripInvisibles", 119}, {"readBoundedRegular", 257},
	} {
		got := strings.TrimSpace(lines[want.line-1])
		if !strings.HasPrefix(got, "func "+want.name+"(") {
			t.Errorf("textnorm.go:%d = %q, want func %s", want.line, got, want.name)
		}
		pin := fmt.Sprintf("%s at textnorm.go:%d", want.name, want.line)
		if !strings.Contains(string(doc), pin) {
			t.Errorf("IMPROVEMENT_MAP.md missing %q", pin)
		}
	}
	if !strings.Contains(string(doc), "Four normalization helpers are centralized in internal/app/textnorm.go and callers are updated.") {
		t.Error("IMPROVEMENT_MAP.md still presents F10 as pending")
	}
}
