package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Claims used to be certified by a path and line range alone, so a claim could
// name a test function that was never written. This is the root-cause guard:
// every Test func a claim names must exist in a *_test.go in this tree.
var claimTestName = regexp.MustCompile(`\bTest[A-Za-z0-9_]+`)

func definedTests(t *testing.T) map[string]string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	fn := regexp.MustCompile(`(?m)^func (Test[A-Za-z0-9_]+)\(`)
	defined := map[string]string{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); name == ".git" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		for _, m := range fn.FindAllStringSubmatch(string(src), -1) {
			defined[m[1]] = rel
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(defined) < 100 {
		t.Fatalf("found only %d test funcs under %s; the walk is wrong", len(defined), root)
	}
	return defined
}

func TestClaimsNameOnlyExistingTests(t *testing.T) {
	defined := definedTests(t)
	var missing []string
	named := map[string]bool{}
	for _, c := range claims {
		for _, name := range claimTestName.FindAllString(c.text, -1) {
			named[name] = true
			if _, ok := defined[name]; !ok {
				missing = append(missing, c.id+" cites missing "+name)
			}
		}
	}
	if len(named) < 5 {
		t.Fatalf("claims named only %d tests; the scan is wrong", len(named))
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("claims certify tests that do not exist:\n%s", strings.Join(missing, "\n"))
	}
}

func TestK7SavedTranscriptCitationResolves(t *testing.T) {
	t.Chdir("../..")
	want := claimSaved["K7"]
	if len(want) != 1 || want[0].path != "scripts/relay56/TRANSCRIPT.txt" || want[0].from != 17 || want[0].to != 18 {
		t.Fatalf("K7 saved citation = %+v, want transcript lines 17-18", want)
	}
	text, err := span(want[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "PASS diff-wipe") || !strings.Contains(text, "PASS wipe-kept") {
		t.Fatalf("saved transcript window = %q", text)
	}
	if err := resolve(claim{id: "K7", text: "blocked content disk"}); err != nil {
		t.Fatalf("resolve ignored saved citation: %v", err)
	}
	if err := resolve(claim{id: "KX", text: "blocked content disk"}); err == nil {
		t.Fatal("unknown claim id resolved without a citation")
	}
}
