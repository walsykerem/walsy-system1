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
	docHex64         = regexp.MustCompile(`[0-9a-f]{64}`)
	evidenceDone     = regexp.MustCompile(`(?m)^K([0-9]+)[ \t]+done[ \t]+([0-9]+\.[0-9]+)$`)
	evidenceDoneLike = regexp.MustCompile(`^K[0-9]+[ \t]`)
	evidenceVerdict  = regexp.MustCompile(`(?m)^VERDICT COMPLETE ([0-9]+)/([0-9]+)$`)
	evidenceAgg      = regexp.MustCompile(`(?m)^AGGREGATE ([0-9]\.[0-9]{4}) mean over ([0-9]+) closed claims, min ([0-9]\.[0-9]{4}), open ([0-9]+)$`)
	k12Digest        = regexp.MustCompile(`(?m)^artifact digest: ([0-9a-f]{64})$`)
	k12Tests         = regexp.MustCompile(`(?m)^app test functions: ([0-9]+)$`)
	k12Inputs        = regexp.MustCompile(`(?m)^inputs sha256: ([0-9a-f]{64})$`)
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
	digest, err := ManifestDigest(filepath.Join(root, "walsy-system1.digest.json"))
	if err != nil {
		return fmt.Errorf("verify doc manifest: %w", err)
	}
	doc, err := os.ReadFile(filepath.Join(root, "docs", "VERIFY.md"))
	if err != nil {
		return fmt.Errorf("verify doc manifest: %w", err)
	}
	docText := string(doc)
	sizes, pclns := 0, 0
	for _, m := range docManifestFacts.FindAllStringSubmatch(docText, -1) {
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
	section := docText
	if i := strings.Index(section, "## Records to fill after the full run"); i >= 0 {
		section = section[i:]
		if j := strings.Index(section, "\n## "); j >= 0 {
			section = section[:j]
		}
	}
	currentDigests := 0
	for _, loc := range docHex64.FindAllStringIndex(section, -1) {
		before, after := section[:loc[0]], section[loc[1]:]
		if strings.HasSuffix(before, "CLAIMTEXT ") || strings.HasSuffix(before, "fingerprint ") || strings.HasPrefix(after, "` (fix") {
			continue
		}
		if section[loc[0]:loc[1]] != digest {
			return fmt.Errorf("docs/VERIFY.md records digest %s, manifest has %s", section[loc[0]:loc[1]], digest)
		}
		currentDigests++
	}
	if currentDigests == 0 {
		return fmt.Errorf("docs/VERIFY.md records no current artifact digest, manifest has %s", digest)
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

// CountAppTests counts the top-level Test functions in a package directory,
// matching the app test-function fact recorded in verify transcripts.
func CountAppTests(dir string) (int, error) { return countTestFuncs(dir) }

// ValidateFinalgateScores checks that a recorded finalgate transcript closes
// exactly the current claims, and that its verdict and aggregate follow from
// the recorded per-claim confidences.
func ValidateFinalgateScores(body string, claims []Claim) error {
	for _, line := range strings.Split(body, "\n") {
		if evidenceDoneLike.MatchString(line) && evidenceDone.FindStringSubmatch(line) == nil {
			return fmt.Errorf("evidence has a malformed done line")
		}
	}
	seen := map[string]bool{}
	scores := map[string]float64{}
	for _, m := range evidenceDone.FindAllStringSubmatch(body, -1) {
		id := "K" + m[1]
		if seen[id] {
			return fmt.Errorf("evidence records claim %s twice", id)
		}
		confidence, err := strconv.ParseFloat(m[2], 64)
		if err != nil || confidence < 0 || confidence > 1 {
			return fmt.Errorf("evidence records out-of-range confidence %s for %s outside [0.8, 1]", m[2], id)
		}
		if confidence < 0.8 {
			return fmt.Errorf("evidence records confidence %s for %s below the 0.8 close threshold", m[2], id)
		}
		seen[id] = true
		scores[id] = confidence
	}
	for _, c := range claims {
		if !seen[c.ID] {
			return fmt.Errorf("evidence does not record claim %s (no done score for %s)", c.ID, c.ID)
		}
	}
	if len(scores) != len(claims) {
		return fmt.Errorf("evidence has %d done scores, current claim list has %d", len(scores), len(claims))
	}
	var verdicts [][]string
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "VERDICT ") {
			continue
		}
		v := evidenceVerdict.FindStringSubmatch(line)
		if v == nil {
			return fmt.Errorf("evidence has a malformed VERDICT line")
		}
		verdicts = append(verdicts, v)
	}
	if len(verdicts) != 1 {
		return fmt.Errorf("evidence lacks a VERDICT COMPLETE n/n line")
	}
	v := verdicts[0]
	if v[1] != v[2] || v[1] != strconv.Itoa(len(claims)) {
		return fmt.Errorf("evidence verdict %s/%s does not close %d claims", v[1], v[2], len(claims))
	}
	var aggregates [][]string
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "AGGREGATE ") {
			continue
		}
		a := evidenceAgg.FindStringSubmatch(line)
		if a == nil {
			return fmt.Errorf("evidence has a malformed AGGREGATE line")
		}
		aggregates = append(aggregates, a)
	}
	if len(aggregates) != 1 {
		return fmt.Errorf("evidence lacks an AGGREGATE ... open n line")
	}
	a := aggregates[0]
	if a[4] != "0" {
		return fmt.Errorf("evidence records %s open claims", a[4])
	}
	if a[2] != strconv.Itoa(len(claims)) {
		return fmt.Errorf("evidence aggregate covers %s claims, current claim list has %d", a[2], len(claims))
	}
	sum, low := 0.0, 1.0
	for _, id := range ClaimIDs(claims) {
		sum += scores["K"+id]
		if scores["K"+id] < low {
			low = scores["K"+id]
		}
	}
	mean := sum / float64(len(claims))
	if fmt.Sprintf("%.4f", mean) != a[1] || fmt.Sprintf("%.4f", low) != a[3] {
		return fmt.Errorf("evidence aggregate mean %s min %s does not follow from the recorded claim confidences (mean %.4f, min %.4f)", a[1], a[3], mean, low)
	}
	return nil
}

// ValidateK12Freshness ties a verify transcript to the current checkout: the
// artifact digest, app test count and app inputs digest must all match.
func ValidateK12Freshness(root, body string) error {
	if strings.Contains(body, "EXIT=1") || strings.Contains(body, "release gate failed") {
		return fmt.Errorf("evidence K12.txt records a failed run")
	}
	for _, marker := range []struct {
		label string
		re    *regexp.Regexp
	}{
		{"artifact digest", k12Digest},
		{"app test functions", k12Tests},
		{"inputs sha256", k12Inputs},
	} {
		found := 0
		for _, line := range strings.Split(body, "\n") {
			if !strings.Contains(line, marker.label+":") {
				continue
			}
			found++
			if marker.re.FindStringSubmatch(line) == nil {
				return fmt.Errorf("evidence K12.txt has malformed %s line", marker.label)
			}
		}
		if found != 1 {
			return fmt.Errorf("evidence K12.txt has %d %s lines, want one", found, marker.label)
		}
	}
	digest, err := ManifestDigest(filepath.Join(root, "walsy-system1.digest.json"))
	if err != nil {
		return fmt.Errorf("evidence K12.txt: cannot read manifest: %w", err)
	}
	if got := k12Digest.FindStringSubmatch(body)[1]; got != digest {
		return fmt.Errorf("evidence stale: K12.txt digest %s, manifest %s", got, digest)
	}
	live, err := CountAppTests(filepath.Join(root, "internal", "app"))
	if err != nil {
		return fmt.Errorf("evidence K12.txt: cannot count app tests: %w", err)
	}
	if got := k12Tests.FindStringSubmatch(body)[1]; got != strconv.Itoa(live) {
		return fmt.Errorf("evidence stale: K12.txt records %s app test functions, tree has %d", got, live)
	}
	inputs, err := AppInputDigest(root)
	if err != nil {
		return fmt.Errorf("evidence K12.txt: cannot hash app inputs: %w", err)
	}
	if got := k12Inputs.FindStringSubmatch(body)[1]; got != inputs {
		return fmt.Errorf("evidence stale: K12.txt inputs sha256 %s, tree has %s", got, inputs)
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
