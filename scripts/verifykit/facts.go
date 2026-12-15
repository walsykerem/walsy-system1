package verifykit

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	factHex64 = regexp.MustCompile(`[0-9a-fA-F]{64,}`)
	factTests = regexp.MustCompile(`app test functions: ([0-9]+)`)
	factASCII = regexp.MustCompile(`ascii clean: ([0-9]+) files`)
)

// ValidateClaimFacts keeps quoted mechanical facts in finalgate claims tied to
// the current checkout, so re-pinning prose cannot bless stale counts/digests.
func ValidateClaimFacts(root string, claims []Claim) error {
	if _, err := os.Stat(filepath.Join(root, "go.mod")); os.IsNotExist(err) {
		return nil
	}
	manifest, err := ManifestDigest(filepath.Join(root, "walsy-system1.digest.json"))
	if err != nil {
		return fmt.Errorf("claim facts: %w", err)
	}
	liveTests, err := countTestFuncs(filepath.Join(root, "internal", "app"))
	if err != nil {
		return fmt.Errorf("claim facts: count tests: %w", err)
	}
	liveASCII, err := countASCIIFiles(root)
	if err != nil {
		return fmt.Errorf("claim facts: count ascii files: %w", err)
	}
	for _, c := range claims {
		for _, h := range factHex64.FindAllString(c.Text, -1) {
			if len(h) != 64 {
				return fmt.Errorf("claim %s quotes hex token of length %d, digests are 64 hex", c.ID, len(h))
			}
			if !strings.EqualFold(h, manifest) {
				return fmt.Errorf("claim %s quotes digest %s, manifest has %s", c.ID, h, manifest)
			}
		}
		for _, m := range factTests.FindAllStringSubmatch(c.Text, -1) {
			if m[1] != strconv.Itoa(liveTests) {
				return fmt.Errorf("claim %s quotes %s app test functions, tree has %d", c.ID, m[1], liveTests)
			}
		}
		for _, m := range factASCII.FindAllStringSubmatch(c.Text, -1) {
			if m[1] != strconv.Itoa(liveASCII) {
				return fmt.Errorf("claim %s quotes %s ascii files, tree has %d", c.ID, m[1], liveASCII)
			}
		}
	}
	return nil
}

func countTestFuncs(dir string) (int, error) {
	names, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
	if err != nil {
		return 0, err
	}
	n := 0
	for _, name := range names {
		raw, err := os.ReadFile(name)
		if err != nil {
			return 0, err
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "func Test") {
				n++
			}
		}
	}
	return n, nil
}

func countASCIIFiles(root string) (int, error) {
	n := 0
	count := func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			n++
		}
		return nil
	}
	top, err := os.ReadDir(filepath.Join(root, "internal", "app"))
	if err != nil {
		return 0, err
	}
	for _, e := range top {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") {
			n++
		}
	}
	if err := filepath.WalkDir(filepath.Join(root, "internal", "app", "web"), count); err != nil {
		return 0, err
	}
	for _, dir := range []string{filepath.Join(root, "cmd"), filepath.Join(root, "scripts")} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			parts := strings.Split(filepath.ToSlash(rel), "/")
			if dir == filepath.Join(root, "cmd") {
				if len(parts) >= 3 && strings.HasSuffix(path, ".go") {
					n++
				}
				return nil
			}
			if strings.HasSuffix(path, ".go") {
				n++
			}
			return nil
		})
		if err != nil {
			return 0, err
		}
	}
	return n, nil
}
