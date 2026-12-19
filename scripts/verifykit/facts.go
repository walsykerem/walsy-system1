package verifykit

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"walsy-system1/internal/app"
)

var (
	factHex64        = regexp.MustCompile(`[0-9a-fA-F]{64,}`)
	factTests        = regexp.MustCompile(`app test functions: ([0-9]+)`)
	factASCII        = regexp.MustCompile(`ascii clean: ([0-9]+) files`)
	docManifestFacts = regexp.MustCompile(`size ([0-9]+)|pclntab:([0-9]+)`)
)

// ValidateVerifyDocManifest ties the artifact size and pclntab count recorded
// in docs/VERIFY.md to walsy-system1.digest.json so stale prose fails the gate.
func ValidateVerifyDocManifest(root string) error {
	raw, err := os.ReadFile(filepath.Join(root, "walsy-system1.digest.json"))
	if err != nil {
		return fmt.Errorf("verify doc manifest: %w", err)
	}
	fields, err := app.StrictSOObject(raw, nil)
	if err != nil {
		return fmt.Errorf("verify doc manifest: %w", err)
	}
	targetRaw, ok := fields["target"]
	if !ok {
		return fmt.Errorf("verify doc manifest: missing target")
	}
	target, err := app.StrictSOObject(targetRaw, nil)
	if err != nil {
		return fmt.Errorf("verify doc manifest: %w", err)
	}
	var size int
	if err := json.Unmarshal(target["size"], &size); err != nil || size <= 0 {
		return fmt.Errorf("verify doc manifest: missing target.size")
	}
	var names string
	if err := json.Unmarshal(fields["names"], &names); err != nil {
		return fmt.Errorf("verify doc manifest: missing names")
	}
	pcln := regexp.MustCompile(`pclntab:([0-9]+)`).FindStringSubmatch(names)
	if pcln == nil {
		return fmt.Errorf("verify doc manifest: names lacks pclntab count")
	}
	doc, err := os.ReadFile(filepath.Join(root, "docs", "VERIFY.md"))
	if err != nil {
		return fmt.Errorf("verify doc manifest: %w", err)
	}
	sizes, pclns := 0, 0
	for _, m := range docManifestFacts.FindAllStringSubmatch(string(doc), -1) {
		if m[1] != "" {
			sizes++
			if m[1] != strconv.Itoa(size) {
				return fmt.Errorf("docs/VERIFY.md records size %s, manifest has %d", m[1], size)
			}
		} else {
			pclns++
			if m[2] != pcln[1] {
				return fmt.Errorf("docs/VERIFY.md records pclntab:%s, manifest has pclntab:%s", m[2], pcln[1])
			}
		}
	}
	if sizes == 0 || pclns == 0 {
		return fmt.Errorf("docs/VERIFY.md records size=%d pclntab=%d facts, both must be present", sizes, pclns)
	}
	return nil
}

// ValidateClaimFacts keeps quoted mechanical facts in finalgate claims tied to
// the current checkout, so re-pinning prose cannot bless stale counts/digests.
func ValidateClaimFacts(root string, claims []Claim) error {
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		return fmt.Errorf("claim facts: go.mod: %w", err)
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
	if err := ValidateVerifyDocManifest(root); err != nil {
		return fmt.Errorf("claim facts: %w", err)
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
	// Mirrors stage 6 of scripts/verify.sh: the quoted count must cover exactly
	// the files the scan opens, no more and no less.
	var files []string
	top := []string{
		filepath.Join(root, "internal", "app"),
		filepath.Join(root, "internal", "app", "web"),
	}
	for i, dir := range top {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return 0, err
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			// The web directory is scanned by its own glob, which has no
			// extension filter, so its assets count the same as the sources.
			if i == 0 && !strings.HasSuffix(e.Name(), ".go") {
				continue
			}
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	cmds, err := os.ReadDir(filepath.Join(root, "cmd"))
	if err != nil {
		return 0, err
	}
	for _, c := range cmds {
		if !c.IsDir() {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(root, "cmd", c.Name()))
		if err != nil {
			return 0, err
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") {
				files = append(files, filepath.Join(root, "cmd", c.Name(), e.Name()))
			}
		}
	}
	err = filepath.WalkDir(filepath.Join(root, "scripts"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(path, ".go") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if len(files) == 0 {
		return 0, fmt.Errorf("ascii scan set is empty")
	}
	return len(files), nil
}
