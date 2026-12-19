// Command releasegate is the final stable-release gate. It talks to System One
// directly with the standard library only and never writes to the repository.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"walsy-system1/internal/app"
	"walsy-system1/scripts/verifykit"
)

const defaultEndpoint = "https://evren-llmapi.ssyz.org.tr/v1/systemone"

type soAnswer struct {
	Type          string             `json:"type"`
	Choice        string             `json:"choice"`
	Score         float64            `json:"score"`
	Confidence    float64            `json:"confidence"`
	Noul          bool               `json:"noul"`
	Probabilities map[string]float64 `json:"probabilities"`
	Legend        json.RawMessage    `json:"legend"`
}

// Unknown top-level fields are rejected: only documented SO fields decode.
type soResponse struct {
	Model          string              `json:"model"`
	RoutedModel    string              `json:"routed_model"`
	Answers        map[string]soAnswer `json:"answers"`
	Usage          json.RawMessage     `json:"usage"`
	SessionID      string              `json:"session_id"`
	PromptCacheKey string              `json:"prompt_cache_key"`
	ID             string              `json:"id"`
}

const minClaimConfidence = 0.8

func main() {
	thr := flag.Float64("so-final-complete", minClaimConfidence, "minimum System One confidence")
	inputDigestOnly := flag.Bool("app-input-digest", false, "print internal/app inputs sha256 and exit")
	flag.Parse()
	if *inputDigestOnly {
		d, err := appInputDigest(".")
		if err != nil {
			fmt.Fprintln(os.Stderr, "app-input-digest failed:", err)
			os.Exit(1)
		}
		fmt.Println(d)
		return
	}
	if err := run(*thr); err != nil {
		fmt.Fprintln(os.Stderr, "release gate failed:", redactKey(err.Error()))
		os.Exit(1)
	}
	fmt.Println("release gate: PASS")
}

// redactKey keeps a trusted endpoint that echoes x-api-key out of gate errors;
// SO-derived strings can re-enter an error after the response body is parsed.
func redactKey(s string) string {
	return verifykit.RedactKeys(s, os.Getenv("EVREN_API_KEY"), configValue("evren_api_key"))
}

// State quotes recorded local evidence verbatim; it never re-runs or asserts a
// check this process did not perform.
const (
	finalStateFmt = "verify.sh stage 9 gate for %s; all four local evidence files are required and recorded below (recorded outputs, NOT re-run by this gate):\n%s\nM1 approval owner: %s; approval status: %s (PENDING means no tag/digest-bound approval was recorded); this call checks local verification evidence only, NOT a release decision; advisory fail-open"
	// FINALGATE-R9.txt is a round-9 record, not current evidence: its scores
	// were never re-run against later claim text (K3 changed in R24).
	currentFinalgateEvidence   = "scripts/finalgate/evidence/FINALGATE-CURRENT.txt"
	currentRunMarker           = "FINALGATE RUN CURRENT"
	historicalFinalgateMarker  = "# Recorded by the round-9 finalgate run"
	historicalClaimFingerprint = "49ddb0bdfe4f496fca75c695380bda62b8830ed769054baa01c170f5a65fd078"
)

// approvalConfigAsserted names exactly what was established: the same owner
// appears in env and config and that config names this build. It is an
// assertion, not a signature.
func approvalConfigAsserted(tag, digest string) string {
	return fmt.Sprintf("approval config-asserted for tag %s and binary %s, NOT signature-verified", tag, digest)
}

var evidenceFiles = []string{
	currentFinalgateEvidence,
	"scripts/finalgate/evidence/K12.txt",
	"scripts/finalgate/evidence/K15.txt",
	"scripts/finalgate/evidence/K16.txt",
}

func localEvidence(root string) string {
	var b strings.Builder
	for _, rel := range evidenceFiles {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		fmt.Fprintf(&b, "[%s]\n%s\n", rel, strings.TrimSpace(string(raw)))
	}
	if b.Len() == 0 {
		return "(no local evidence files found)"
	}
	return b.String()
}

// checkEvidence fails closed when any cited evidence file is missing,
// unreadable, or describes a tree that is no longer this one: finalStateFmt
// claims all four were verified present and current.
func checkEvidence(root string) error {
	for _, rel := range evidenceFiles {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			if rel == currentFinalgateEvidence {
				return fmt.Errorf("evidence missing: %s (no current successful finalgate run recorded)", rel)
			}
			return fmt.Errorf("evidence missing: %s", rel)
		}
		body := string(raw)
		if len(strings.TrimSpace(body)) == 0 {
			return fmt.Errorf("evidence empty: %s", rel)
		}
		if rel == currentFinalgateEvidence &&
			(strings.Contains(body, historicalFinalgateMarker) || strings.Contains(body, "CLAIMTEXT "+historicalClaimFingerprint)) {
			return errors.New("evidence FINALGATE-CURRENT.txt is a historical record, not a current run")
		}
		// A file that exists but holds a sentence about a run is not the run:
		// every cited file must carry the anchors finalStateFmt claims it does.
		for _, want := range evidenceAnchors[rel] {
			if !strings.Contains(body, want) {
				return fmt.Errorf("evidence %s lacks %q", rel, want)
			}
		}
		if err := evidenceShape(root, rel, body); err != nil {
			return err
		}
		if err := freshEvidence(root, rel, body); err != nil {
			return err
		}
	}
	return nil
}

// evidenceShape is the shape each cited file must have to be that file's run:
// a summary of a run, or a stub with the right anchors, is not evidence of it.
func evidenceShape(root, rel, body string) error {
	switch rel {
	case currentFinalgateEvidence:
		return finalgateShape(root, body)
	case "scripts/finalgate/evidence/K12.txt":
		// The digest line is what ties a verify transcript to the current binary.
		if !recordedDigest.MatchString(body) {
			return fmt.Errorf("evidence %s lacks a 64-hex artifact digest line", rel)
		}
		return nil
	case "scripts/finalgate/evidence/K15.txt":
		return testShape(rel, body, "TestEveryDecisionPointSteers")
	case "scripts/finalgate/evidence/K16.txt":
		return testShape(rel, body, "TestEveryDecisionPointLive")
	}
	return nil
}

// finalgateShape wants the recorded final-gate run to close exactly the claims
// the final gate asserts today: a one-line summary, or a transcript of a
// different claim set, is not evidence of that run.
func finalgateShape(root, body string) error {
	if strings.Contains(body, historicalFinalgateMarker) || strings.Contains(body, "CLAIMTEXT "+historicalClaimFingerprint) {
		return errors.New("evidence FINALGATE-CURRENT.txt is a historical record, not a current run")
	}
	if !strings.Contains(body, currentRunMarker) {
		return errors.New("evidence FINALGATE-CURRENT.txt lacks a FINALGATE RUN CURRENT marker")
	}
	claims, err := verifykit.ReadClaims(filepath.Join(root, filepath.FromSlash("scripts/finalgate/main.go")))
	if err != nil {
		return err
	}
	if err := verifykit.ValidateClaimFacts(root, claims); err != nil {
		return err
	}
	want := verifykit.ClaimIDs(claims)
	got := map[string]bool{}
	scores := map[string]float64{}
	var malformedClaim error
	for _, line := range strings.Split(body, "\n") {
		if recordedClaimLine.MatchString(line) && recordedClaim.FindStringSubmatch(line) == nil {
			malformedClaim = fmt.Errorf("evidence FINALGATE-CURRENT.txt has a malformed claim line: %q", line)
			break
		}
	}
	for _, m := range recordedClaim.FindAllStringSubmatch(body, -1) {
		if got[m[1]] {
			return fmt.Errorf("evidence FINALGATE-CURRENT.txt records claim K%s twice", m[1])
		}
		score, err := strconv.ParseFloat(m[2], 64)
		if err != nil || score < minClaimConfidence || score > 1 {
			return fmt.Errorf("evidence FINALGATE-CURRENT.txt claim K%s confidence %s is outside [%v, 1]", m[1], m[2], minClaimConfidence)
		}
		got[m[1]] = true
		scores[m[1]] = score
	}
	for _, id := range want {
		if !got[id] {
			return fmt.Errorf("evidence FINALGATE-CURRENT.txt does not record claim K%s", id)
		}
	}
	if len(got) != len(want) {
		return fmt.Errorf("evidence FINALGATE-CURRENT.txt records %d claims, the final gate asserts %d", len(got), len(want))
	}
	if malformedClaim != nil {
		return malformedClaim
	}
	var verdictLines [][]string
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "VERDICT ") {
			continue
		}
		v := recordedVerdict.FindStringSubmatch(line)
		if v == nil {
			return errors.New("evidence FINALGATE-CURRENT.txt has a malformed VERDICT line")
		}
		verdictLines = append(verdictLines, v)
	}
	if len(verdictLines) != 1 {
		return errors.New("evidence FINALGATE-CURRENT.txt lacks a VERDICT COMPLETE n/n line")
	}
	v := verdictLines[0]
	if v[1] != v[2] || v[1] != strconv.Itoa(len(want)) {
		return fmt.Errorf("evidence FINALGATE-CURRENT.txt verdict %s/%s does not close %d claims", v[1], v[2], len(want))
	}
	var aggregateLines [][]string
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "AGGREGATE ") {
			continue
		}
		a := recordedAggregate.FindStringSubmatch(line)
		if a == nil {
			return errors.New("evidence FINALGATE-CURRENT.txt has a malformed AGGREGATE line")
		}
		aggregateLines = append(aggregateLines, a)
	}
	if len(aggregateLines) != 1 {
		return errors.New("evidence FINALGATE-CURRENT.txt lacks an AGGREGATE ... open n line")
	}
	a := aggregateLines[0]
	if a[4] != "0" {
		return fmt.Errorf("evidence FINALGATE-CURRENT.txt records %s open claims", a[4])
	}
	if a[2] != strconv.Itoa(len(want)) {
		return fmt.Errorf("evidence FINALGATE-CURRENT.txt aggregate covers %s claims, the final gate asserts %d", a[2], len(want))
	}
	// The per-claim scores are the source of the aggregate. Without this check a
	// single score can be edited into a passing value while the untouched mean
	// still closes the gate.
	sum, low := 0.0, 1.0
	for _, id := range want {
		sum += scores[id]
		if scores[id] < low {
			low = scores[id]
		}
	}
	mean := sum / float64(len(want))
	if fmt.Sprintf("%.4f", mean) != a[1] || fmt.Sprintf("%.4f", low) != a[3] {
		return fmt.Errorf("evidence FINALGATE-CURRENT.txt aggregate mean %s min %s does not follow from the recorded claim confidences (mean %.4f, min %.4f)", a[1], a[3], mean, low)
	}
	digest, err := claimTextFingerprint(root)
	if err != nil {
		return err
	}
	// A fingerprint alone proves the claim text was hashed, not that it was
	// graded: it has to arrive on the same line as this run's own closed
	// count, and that count has to be the one the verdict lines above show.
	var bound [][]string
	for _, line := range strings.Split(body, "\n") {
		if !strings.Contains(line, "CLAIMTEXT") {
			continue
		}
		m := recordedClaimText.FindStringSubmatch(line)
		if m == nil {
			return errors.New("evidence FINALGATE-CURRENT.txt has a malformed CLAIMTEXT line, want \"CLAIMTEXT <fingerprint> closed n/n\"")
		}
		bound = append(bound, m)
	}
	if len(bound) != 1 {
		return fmt.Errorf("evidence FINALGATE-CURRENT.txt has %d CLAIMTEXT lines, want one binding the fingerprint to this run's verdicts", len(bound))
	}
	if bound[0][1] != digest {
		return errors.New("evidence FINALGATE-CURRENT.txt claim text differs from scripts/finalgate/main.go; a changed claim needs a current rescoring run")
	}
	if bound[0][2] != bound[0][3] || bound[0][2] != strconv.Itoa(len(got)) {
		return fmt.Errorf("evidence FINALGATE-CURRENT.txt records %s/%s closed claims from the run that hashed this text, the transcript grades %d", bound[0][2], bound[0][3], len(got))
	}
	return nil
}

// finalgateClaimIDs reads the claim ids the final gate asserts, so a recorded
// transcript that closed a different claim set cannot pass this gate.
func finalgateClaimIDs(root string) ([]string, error) {
	claims, err := verifykit.ReadClaims(filepath.Join(root, filepath.FromSlash("scripts/finalgate/main.go")))
	if err != nil {
		return nil, err
	}
	return verifykit.ClaimIDs(claims), nil
}

// claimTextFingerprint hashes the claim text as well as its id, so a recorded
// verdict cannot be reused after the claim it was asked about changes.
func claimTextFingerprint(root string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash("scripts/finalgate/main.go")))
	if err != nil {
		return "", fmt.Errorf("cannot read the final gate claims: %w", err)
	}
	return verifykit.FingerprintSource(string(raw))
}

// testShape wants the recorded go test output of one named test: the run
// line, the PASS line and the package result line the test run prints.
func testShape(rel, body, test string) error {
	if !regexp.MustCompile(`(?m)^=== RUN\s+` + regexp.QuoteMeta(test) + `\s*$`).MatchString(body) {
		return fmt.Errorf("evidence %s lacks the %s run line", rel, test)
	}
	if !regexp.MustCompile(`(?m)^--- PASS:\s+` + regexp.QuoteMeta(test) + `\s*(\(|$)`).MatchString(body) {
		return fmt.Errorf("evidence %s lacks the %s PASS line", rel, test)
	}
	if !recordedOK.MatchString(body) {
		return fmt.Errorf("evidence %s lacks a go test package result line", rel)
	}
	return nil
}

// evidenceAnchors is what each cited file must contain to be that file's proof.
var evidenceAnchors = map[string][]string{
	currentFinalgateEvidence:             {"FINALGATE RUN CURRENT", "app test functions: ", "artifact digest: ", "cited sha256: ", "CLAIMTEXT ", "AGGREGATE ", "VERDICT COMPLETE"},
	"scripts/finalgate/evidence/K12.txt": {"app test functions:", "EXIT="},
	"scripts/finalgate/evidence/K15.txt": {"--- PASS: TestEveryDecisionPointSteers"},
	"scripts/finalgate/evidence/K16.txt": {"--- PASS: TestEveryDecisionPointLive"},
}

var (
	recordedTests        = regexp.MustCompile(`(?m)^app test functions: ([0-9]+)$`)
	recordedDigest       = regexp.MustCompile(`(?m)^artifact digest: ([0-9a-f]{64})$`)
	recordedClaim        = regexp.MustCompile(`(?m)^K([0-9]+)[ \t]+done[ \t]+([0-9]\.[0-9]{4})$`)
	recordedClaimLine    = regexp.MustCompile(`^K[0-9]+[ \t]`)
	recordedClaimText    = regexp.MustCompile(`^CLAIMTEXT ([0-9a-f]{64}) closed ([0-9]+)/([0-9]+)$`)
	recordedVerdict      = regexp.MustCompile(`(?m)^VERDICT COMPLETE ([0-9]+)/([0-9]+)$`)
	recordedAggregate    = regexp.MustCompile(`(?m)^AGGREGATE ([0-9]\.[0-9]{4}) mean over ([0-9]+) closed claims, min ([0-9]\.[0-9]{4}), open ([0-9]+)$`)
	recordedEvidencePins = regexp.MustCompile(`(?m)^evidence pins: OK \(([0-9]+) claims, fingerprint ([0-9a-f]{64})\)$`)
	recordedCited        = regexp.MustCompile(`(?m)^cited sha256: ([0-9a-f]{64})$`)
	recordedOK           = regexp.MustCompile(`(?m)^ok\s+\S+\s+\S+$`)
	recordedInputs       = regexp.MustCompile(`(?m)^inputs sha256: ([0-9a-f]{64})$`)
)

// transcriptVerdict checks the lines verify.sh prints about itself: the last
// line is the EXIT status it exited with, it is the only EXIT line, and the
// PASS verdict counts exactly the stages the transcript recorded as skipped.
// A verdict the script never printed, or one that claims stages it also
// recorded as skipped, is not evidence of a pass.
func transcriptVerdict(body string) error {
	return verifykit.VerifyVerdict(body)
}

// freshEvidence fails a recorded transcript that no longer matches this
// checkout. The digest alone cannot catch staleness (a transcript copied before
// a source change still carries the digest its manifest holds), so the recorded
// app test-function count is compared with the live tree as well. Absent lines
// or an absent manifest leave the fixture alone.
func freshEvidence(root, rel, body string) error {
	// A transcript that records a failed stage is not evidence of a pass, no
	// matter how current its counts and digest are.
	if strings.Contains(body, "EXIT=1") || strings.Contains(body, "release gate failed") {
		return fmt.Errorf("evidence records a failed run: %s", rel)
	}
	// A transcript that carries verify.sh's own EXIT line must be
	// self-consistent: the script prints that line, so a PASS it would not have
	// printed, or a skip it did not record, is not evidence of a pass.
	if strings.Contains(body, "EXIT=") {
		if err := transcriptVerdict(body); err != nil {
			return fmt.Errorf("evidence transcript %s: %w", rel, err)
		}
	}
	// A marker with trailing text is still a marker: a line that cannot be
	// parsed must fail closed instead of silently skipping the freshness check.
	// Check each line separately: a regex hit on a different valid line must not
	// hide a malformed duplicate.
	for _, line := range []struct {
		marker string
		re     *regexp.Regexp
	}{
		{"app test functions:", recordedTests},
		{"artifact digest:", recordedDigest},
		{"evidence pins:", recordedEvidencePins},
		{"inputs sha256:", recordedInputs},
		{"cited sha256:", recordedCited},
	} {
		found := 0
		for _, text := range strings.Split(body, "\n") {
			if !strings.Contains(text, line.marker) {
				continue
			}
			found++
			if line.re.FindStringSubmatch(text) == nil {
				return fmt.Errorf("evidence %s has malformed %s line", rel, strings.TrimSuffix(line.marker, ":"))
			}
		}
		if found > 1 {
			return fmt.Errorf("evidence %s has %d %s lines, want one", rel, found, strings.TrimSuffix(line.marker, ":"))
		}
	}
	if m := recordedTests.FindStringSubmatch(body); m != nil {
		live, err := countAppTests(filepath.Join(root, "internal", "app"))
		if err != nil {
			return fmt.Errorf("evidence %s: cannot count app tests: %w", rel, err)
		}
		if m[1] != strconv.Itoa(live) {
			return fmt.Errorf("evidence stale: %s records %s app test functions, tree has %d", rel, m[1], live)
		}
	}
	if m := recordedEvidencePins.FindStringSubmatch(body); m != nil {
		claimIDs, err := finalgateClaimIDs(root)
		if err != nil {
			return fmt.Errorf("evidence %s: cannot read claim ids: %w", rel, err)
		}
		if m[1] != strconv.Itoa(len(claimIDs)) {
			return fmt.Errorf("evidence stale: %s pins %s claims, final gate has %d", rel, m[1], len(claimIDs))
		}
		fp, err := claimTextFingerprint(root)
		if err != nil {
			return fmt.Errorf("evidence %s: cannot fingerprint claim text: %w", rel, err)
		}
		if m[2] != fp {
			return fmt.Errorf("evidence stale: %s pins claim fingerprint %s, current claim text hashes to %s", rel, m[2], fp)
		}
	}
	if m := recordedDigest.FindStringSubmatch(body); m != nil {
		want, err := verifykit.ManifestDigest(filepath.Join(root, "walsy-system1.digest.json"))
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("evidence %s: cannot read manifest: %w", rel, err)
			}
		} else if want != m[1] {
			return fmt.Errorf("evidence stale: %s digest %s, manifest %s", rel, m[1], want)
		}
	}
	if rel == currentFinalgateEvidence {
		m := recordedCited.FindStringSubmatch(body)
		if m == nil {
			return fmt.Errorf("evidence %s lacks cited sha256 line", rel)
		}
		claims, err := verifykit.ReadClaims(filepath.Join(root, filepath.FromSlash("scripts/finalgate/main.go")))
		if err != nil {
			return fmt.Errorf("evidence %s: cannot read claims: %w", rel, err)
		}
		want, err := verifykit.CitedDigest(root, claims)
		if err != nil {
			return fmt.Errorf("evidence %s: cannot hash cited files: %w", rel, err)
		}
		if m[1] != want {
			return fmt.Errorf("evidence stale: %s cited sha256 %s, tree has %s", rel, m[1], want)
		}
	}
	if rel == "scripts/finalgate/evidence/K16.txt" {
		m := recordedInputs.FindStringSubmatch(body)
		if m == nil {
			return fmt.Errorf("evidence %s lacks inputs sha256 line", rel)
		}
		if m[1] != historicalK16Inputs {
			return fmt.Errorf("evidence stale: %s is historical and must keep its recorded inputs sha256 %s", rel, historicalK16Inputs)
		}
		return nil
	}
	if rel == "scripts/finalgate/evidence/K12.txt" || rel == "scripts/finalgate/evidence/K15.txt" {
		m := recordedInputs.FindStringSubmatch(body)
		if m == nil {
			return fmt.Errorf("evidence %s lacks inputs sha256 line", rel)
		}
		want, err := appInputDigest(root)
		if err != nil {
			return fmt.Errorf("evidence %s: cannot hash app inputs: %w", rel, err)
		}
		if m[1] != want {
			return fmt.Errorf("evidence stale: %s inputs sha256 %s, tree has %s", rel, m[1], want)
		}
	}
	return nil
}

// historicalK16Inputs is the app input digest recorded when the live sweep ran.
// K16 is cited as historical evidence, so it is pinned instead of following
// the current tree; a hand edit to today's digest is rejected.
const historicalK16Inputs = "29292d9a785313bd9fdf81bfc7d11ab0129ad27d88d532dce73cf7c82011a98a"

// appInputDigest binds the app test transcripts to the production and test
// inputs in this checkout. Any source change invalidates them until rerun.
func appInputDigest(root string) (string, error) {
	type digestEntry struct {
		label string
		path  string
	}
	entries := make([]digestEntry, 0, 256)
	_, gitErr := os.Stat(filepath.Join(root, ".git"))
	realCheckout := gitErr == nil
	extra := []struct {
		rel      string
		required bool
	}{
		{"version.go", true},
		{"go.mod", true},
		{"go.sum", false},
		{"decision_items.json.sha256.sig", false},
	}
	for _, item := range extra {
		path := filepath.Join(root, filepath.FromSlash(item.rel))
		if _, err := os.Stat(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				if realCheckout && item.required {
					return "", fmt.Errorf("missing core input %s", item.rel)
				}
				continue
			}
			return "", err
		}
		entries = append(entries, digestEntry{item.rel, path})
	}
	for _, rel := range []string{"internal/app/web/index.html", "internal/app/web/style.css", "internal/app/decision_items.json"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			if errors.Is(err, os.ErrNotExist) && !realCheckout {
				continue
			}
			return "", fmt.Errorf("missing core input %s", rel)
		}
	}
	var appFiles int
	for _, relRoot := range []string{"internal", "cmd", "scripts", "tests/testdata"} {
		dir := filepath.Join(root, filepath.FromSlash(relRoot))
		if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return "", err
		}
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			relSlash := filepath.ToSlash(rel)
			if d.IsDir() {
				if relSlash == "scripts/finalgate/evidence" {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasPrefix(relSlash, "internal/app/") && strings.HasSuffix(relSlash, ".go") {
				appFiles++
			}
			entries = append(entries, digestEntry{relSlash, path})
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	if appFiles == 0 {
		return "", errors.New("internal/app has no Go source files")
	}
	// Production and test inputs that can change verify.sh or app test results
	// all bind the transcripts: app code, cmd, script packages, test mirrors and
	// module pins. Evidence outputs are excluded to avoid a self-referential hash.
	sort.Slice(entries, func(i, j int) bool { return entries[i].label < entries[j].label })
	h := sha256.New()
	for _, entry := range entries {
		raw, err := os.ReadFile(entry.path)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", entry.label, len(raw))
		h.Write(raw)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func countAppTests(dir string) (int, error) {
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

func manifestDigest(root string) string {
	digest, _ := verifykit.ManifestDigest(filepath.Join(root, "walsy-system1.digest.json"))
	return digest
}

// binaryDigest hashes the bytes that would actually ship: a manifest string
// alone cannot bind an approval to a binary rebuilt after the approval.
func binaryDigest(root string) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, "walsy-system1"))
	if err != nil {
		return "", fmt.Errorf("release binary unreadable: %w", err)
	}
	return verifykit.SHA256Hex(b), nil
}

// changelogHasHeading requires the tag to start a Markdown heading line, so a
// release tag merely mentioned in prose cannot satisfy the gate.
func changelogHasHeading(changelog, version string) bool {
	if version == "" {
		return false
	}
	var fenceChar byte
	fenceLen := 0
	for _, line := range strings.Split(changelog, "\n") {
		t := strings.TrimSpace(line)
		if fenceLen > 0 {
			n := 0
			for n < len(t) && t[n] == fenceChar {
				n++
			}
			if n >= fenceLen && strings.TrimSpace(t[n:]) == "" {
				fenceLen = 0
			}
			continue
		}
		if len(t) > 0 && (t[0] == '`' || t[0] == '~') {
			n := 0
			for n < len(t) && t[n] == t[0] {
				n++
			}
			if n >= 3 {
				fenceChar, fenceLen = t[0], n
				continue
			}
		}
		if !strings.HasPrefix(line, "#") {
			continue
		}
		level := 0
		for level < len(line) && line[level] == '#' {
			level++
		}
		if level > 6 || level == len(line) || (line[level] != ' ' && line[level] != '\t') {
			continue
		}
		rest := strings.TrimSpace(line[level:])
		if rest == version || strings.HasPrefix(rest, version+" ") || strings.HasPrefix(rest, version+"\t") {
			return true
		}
	}
	return false
}

func run(thr float64) error {
	// A threshold outside (0,1] would accept a 0.0-confidence answer as complete;
	// NaN fails the comparison too, so the range check is the guard.
	if !(thr > 0 && thr <= 1) {
		return fmt.Errorf("threshold %v outside (0,1]", thr)
	}
	root, err := findRoot()
	if err != nil {
		return err
	}
	if err := checkEvidence(root); err != nil {
		return err
	}
	tag, err := os.ReadFile(filepath.Join(root, "release.tag"))
	if err != nil {
		return err
	}
	version := strings.TrimSpace(string(tag))
	if version == "" {
		// An empty tag would make the Contains check below vacuously true.
		return errors.New("release.tag is empty")
	}
	digest := manifestDigest(root)
	if digest == "" {
		// Without a recorded build hash an approval cannot bind to a binary.
		return errors.New("no target.file_sha256 in walsy-system1.digest.json to bind approval")
	}
	actual, err := binaryDigest(root)
	if err != nil {
		return err
	}
	if actual != digest {
		return fmt.Errorf("release binary sha256 %s != manifest %s", actual, digest)
	}
	changelog, err := os.ReadFile(filepath.Join(root, "CHANGELOG.md"))
	if err != nil {
		return err
	}
	if !changelogHasHeading(string(changelog), version) {
		return fmt.Errorf("release.tag %q absent from CHANGELOG.md", version)
	}

	owner, err := approvalOwner(version, digest)
	if err != nil {
		return err
	}

	endpoint := os.Getenv("WALSY_SO_ENDPOINT")
	trusted := endpoint == ""
	if trusted {
		endpoint = defaultEndpoint
	} else if reason := app.SOEndpointRejectReason(endpoint); reason != "" {
		return fmt.Errorf("refuse SO endpoint: %s", reason)
	} else if !app.SOEndpointIsLoopback(endpoint) {
		return errors.New("refuse SO endpoint: keyless override must be loopback")
	}
	key := ""
	if trusted {
		key = os.Getenv("EVREN_API_KEY")
		if key == "" {
			key = configValue("evren_api_key")
		}
		if key == "" {
			return errors.New("no System One key")
		}
	}
	body := map[string]any{
		"model": "clef",
		"state": fmt.Sprintf(finalStateFmt, version, localEvidence(root), owner, approvalConfigAsserted(version, digest)),
		"questions": map[string]any{
			"final": map[string]any{
				"type":         "choice",
				"instructions": "Are all local verification checks for this source tree complete?",
				"criteria": map[string]string{
					"complete":   "all local verification checks pass and the evidence in state is sufficient",
					"incomplete": "a local verification check failed or is missing",
					"hold":       "evidence insufficient to tell",
				},
			},
		},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("content-type", "application/json")
	if trusted {
		req.Header.Set("x-api-key", key)
	}
	// A redirect would carry the key to a host the operator never approved;
	// Go forwards x-api-key across a hop, so the redirect is refused.
	resp, err := (&http.Client{CheckRedirect: verifykit.RefuseRedirect}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("System One status %d", resp.StatusCode)
	}
	out, err := decodeResponse(resp.Body)
	if err != nil {
		return fmt.Errorf("System One response: %s", redactKey(err.Error()))
	}
	a, ok := out.Answers["final"]
	if !ok {
		return errors.New("no final answer")
	}
	if err := checkModel(out); err != nil {
		return err
	}
	return verdict(a, thr)
}

// approvalOwner requires the same named owner from env and config: a mismatch
// means the release is not approved, not a fallback to either side. The config
// record must also name this exact tag and binary, so an approval for another
// build cannot release this one.
// shortcut: M1 approval config-asserted owner, not signature; upgrade when a
// release signing key exists.
func approvalOwner(tag, digest string) (string, error) {
	envOwner := strings.TrimSpace(os.Getenv("RELEASE_APPROVAL"))
	cfgOwner := strings.TrimSpace(configValue("m1_approval_owner"))
	if envOwner == "" || cfgOwner == "" {
		return "", errors.New("approval requires both RELEASE_APPROVAL and m1_approval_owner")
	}
	if envOwner != cfgOwner {
		return "", errors.New("approval mismatch: RELEASE_APPROVAL and m1_approval_owner differ")
	}
	if got := strings.TrimSpace(configValue("m1_approval_tag")); got != tag {
		return "", fmt.Errorf("approval is for tag %q, release is %q", got, tag)
	}
	if got := strings.TrimSpace(configValue("m1_approval_digest")); digest == "" || got != digest {
		return "", fmt.Errorf("approval is for binary %q, release build is %q", got, digest)
	}
	return envOwner, nil
}

func checkModel(out soResponse) error {
	if out.Model == "" && out.RoutedModel == "" {
		// An absent model lets any stub pass for clef; a real reply names it.
		return errors.New("System One response names no model, cannot confirm clef")
	}
	for _, got := range []string{out.Model, out.RoutedModel} {
		if got == "" {
			continue
		}
		last := got
		if i := strings.LastIndex(got, "/"); i >= 0 {
			last = got[i+1:]
		}
		if last != "clef" {
			return fmt.Errorf("System One model %q is not clef", redactKey(got))
		}
	}
	return nil
}

func decodeResponse(r io.Reader) (soResponse, error) {
	var out soResponse
	raw, err := io.ReadAll(io.LimitReader(r, (1<<20)+1))
	if err != nil {
		return out, err
	}
	// Reject duplicate/case-variant keys, two documents and oversized bodies:
	// encoding/json's last-wins decode can turn a failing verdict into PASS.
	if _, err := app.StrictSOObject(raw, map[string]bool{
		"model": true, "routed_model": true, "answers": true, "usage": true,
		"session_id": true, "prompt_cache_key": true, "id": true,
	}); err != nil {
		return out, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		return out, err
	}
	return out, nil
}

func verdict(a soAnswer, thr float64) error {
	if a.Type != "choice" {
		return fmt.Errorf("final answer type %q is not choice", a.Type)
	}
	v, reason, ok := app.ValidateSOChoiceAnswer(app.SOAnswerCheck{Type: a.Type, Choice: a.Choice,
		Confidence: a.Confidence, Noul: a.Noul, Probabilities: a.Probabilities},
		[]string{"complete", "incomplete", "hold"})
	if !ok {
		return fmt.Errorf("final answer invalid: %s", reason)
	}
	if v.Type != "choice" || v.Noul {
		return fmt.Errorf("final answer type %q is not a choice", v.Type)
	}
	if v.Choice != "complete" || v.Confidence < thr {
		return fmt.Errorf("final label %q confidence %.3f is not complete at >= %.3f", v.Choice, v.Confidence, thr)
	}
	return nil
}

func findRoot() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for d := wd; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "release.tag")); err == nil {
			return d, nil
		}
		if filepath.Dir(d) == d {
			return "", errors.New("release.tag not found")
		}
	}
}

func configValue(key string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return configValueFrom(filepath.Join(home, ".walsy-system1", "config.txt"), key)
}

func configValueFrom(path, key string) string {
	return verifykit.ConfigValueFrom(path, key)
}
