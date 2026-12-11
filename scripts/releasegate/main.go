// Command releasegate is the final stable-release gate. It talks to System One
// directly with the standard library only and never writes to the repository.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"walsy-system1/internal/app"
)

const defaultEndpoint = "https://evren-llmapi.ssyz.org.tr/v1/systemone"

// refuseRedirect keeps the provider from redirecting the caller's key to a
// host the operator never approved; Go forwards x-api-key across a hop.
func refuseRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

type soAnswer struct {
	Type          string             `json:"type"`
	Choice        string             `json:"choice"`
	Score         float64            `json:"score"`
	Confidence    float64            `json:"confidence"`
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
	flag.Parse()
	if err := run(*thr); err != nil {
		fmt.Fprintln(os.Stderr, "release gate failed:", redactKey(err.Error()))
		os.Exit(1)
	}
	fmt.Println("release gate: PASS")
}

// redactKey keeps a trusted endpoint that echoes x-api-key out of gate errors;
// SO-derived strings can re-enter an error after the response body is parsed.
func redactKey(s string) string {
	for _, k := range []string{os.Getenv("EVREN_API_KEY"), configValue("evren_api_key")} {
		if k == "" {
			continue
		}
		s = strings.ReplaceAll(s, k, "[REDACTED]")
		// A key echoed back through %q or a JSON body carries escapes the raw
		// spelling does not, so redact those forms too.
		if q := strconv.Quote(k); len(q) > 2 {
			s = strings.ReplaceAll(s, q[1:len(q)-1], "[REDACTED]")
		}
		s = strings.ReplaceAll(s, base64.StdEncoding.EncodeToString([]byte(k)), "[REDACTED]")
		s = strings.ReplaceAll(s, base64.RawStdEncoding.EncodeToString([]byte(k)), "[REDACTED]")
		s = strings.ReplaceAll(s, base64.URLEncoding.EncodeToString([]byte(k)), "[REDACTED]")
		s = strings.ReplaceAll(s, base64.RawURLEncoding.EncodeToString([]byte(k)), "[REDACTED]")
		// A key echoed through JSON can spell each character as \uXXXX (or
		// escape / as \/), so a raw ReplaceAll misses it. Match each key
		// character as its raw or escaped spelling.
		s = redactKeyEcho(s, k)
		// A key split by arbitrary whitespace (line-wrapped echo) still leaks the live credential.
		s = redactBrokenKey(s, k)
	}
	return s
}

// redactBrokenKey removes k from s even when whitespace is interleaved between
// its characters (a line-wrapped or indented echo). It is O(n*m) on strings
// this size and never matches ordinary text: the compaction must equal k.
// redactKeyEcho removes k from s when a JSON encoder spelled its characters
// with \uXXXX escapes (or escaped a slash as \/). Each key character may be
// raw or escaped, so mixed echoes are covered without over-matching pixels of
// ordinary text: the full key pattern must match in order.
func redactKeyEcho(s, k string) string {
	if k == "" {
		return s
	}
	var b strings.Builder
	b.WriteString("(?i)")
	for _, r := range k {
		lit := regexp.QuoteMeta(string(r))
		esc := fmt.Sprintf("\\\\u%04x", r)
		if r == '/' {
			b.WriteString("(?:" + lit + "|" + esc + "|\\\\/)")
		} else {
			b.WriteString("(?:" + lit + "|" + esc + ")")
		}
	}
	re, err := regexp.Compile(b.String())
	if err != nil {
		return s
	}
	return re.ReplaceAllString(s, "[REDACTED]")
}

func redactBrokenKey(s, k string) string {
	if len(k) == 0 {
		return s
	}
	isWS := func(c byte) bool { return c == ' ' || c == '\n' || c == '\r' || c == '\t' }
	for {
		found := -1
		for i := 0; i < len(s) && found < 0; i++ {
			j, m := i, 0
			for j < len(s) && m < len(k) {
				if isWS(s[j]) {
					j++
					continue
				}
				if s[j] != k[m] {
					break
				}
				j++
				m++
			}
			if m == len(k) {
				found = i
				_ = j
				// span is [i, end) where end re-walks to the same match
				end := i
				mm := 0
				for end < len(s) && mm < len(k) {
					if isWS(s[end]) {
						end++
						continue
					}
					end++
					mm++
				}
				s = s[:i] + "[REDACTED]" + s[end:]
				break
			}
		}
		if found < 0 {
			return s
		}
	}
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
		// The digest line is what ties the transcript to the current binary.
		if !recordedDigest.MatchString(body) {
			return fmt.Errorf("evidence %s lacks a 64-hex lrecon digest line", rel)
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
	want, err := finalgateClaimIDs(root)
	if err != nil {
		return err
	}
	got := map[string]bool{}
	for _, m := range recordedClaim.FindAllStringSubmatch(body, -1) {
		if got[m[1]] {
			return fmt.Errorf("evidence FINALGATE-CURRENT.txt records claim K%s twice", m[1])
		}
		score, err := strconv.ParseFloat(m[2], 64)
		if err != nil || score < minClaimConfidence {
			return fmt.Errorf("evidence FINALGATE-CURRENT.txt claim K%s confidence %s is below %v", m[1], m[2], minClaimConfidence)
		}
		got[m[1]] = true
	}
	for _, id := range want {
		if !got[id] {
			return fmt.Errorf("evidence FINALGATE-CURRENT.txt does not record claim K%s", id)
		}
	}
	if len(got) != len(want) {
		return fmt.Errorf("evidence FINALGATE-CURRENT.txt records %d claims, the final gate asserts %d", len(got), len(want))
	}
	v := recordedVerdict.FindStringSubmatch(body)
	if v == nil {
		return errors.New("evidence FINALGATE-CURRENT.txt lacks a VERDICT COMPLETE n/n line")
	}
	if v[1] != v[2] || v[1] != strconv.Itoa(len(want)) {
		return fmt.Errorf("evidence FINALGATE-CURRENT.txt verdict %s/%s does not close %d claims", v[1], v[2], len(want))
	}
	a := recordedAggregate.FindStringSubmatch(body)
	if a == nil {
		return errors.New("evidence FINALGATE-CURRENT.txt lacks an AGGREGATE ... open n line")
	}
	if a[1] != "0" {
		return fmt.Errorf("evidence FINALGATE-CURRENT.txt records %s open claims", a[1])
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
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash("scripts/finalgate/main.go")))
	if err != nil {
		return nil, fmt.Errorf("cannot read the final gate claims: %w", err)
	}
	m := claimID.FindAllStringSubmatch(string(raw), -1)
	if len(m) == 0 {
		return nil, errors.New("no final gate claim list in scripts/finalgate/main.go")
	}
	ids := make([]string, 0, len(m))
	for _, hit := range m {
		ids = append(ids, hit[1])
	}
	return ids, nil
}

// claimTextFingerprint hashes the claim text as well as its id, so a recorded
// verdict cannot be reused after the claim it was asked about changes.
func claimTextFingerprint(root string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash("scripts/finalgate/main.go")))
	if err != nil {
		return "", fmt.Errorf("cannot read the final gate claims: %w", err)
	}
	texts := map[string]string{}
	for _, hit := range claimTextLine.FindAllStringSubmatch(string(raw), -1) {
		text, err := strconv.Unquote(hit[2])
		if err != nil {
			return "", fmt.Errorf("cannot read claim K%s text: %w", hit[1], err)
		}
		texts[hit[1]] = text
	}
	if len(texts) == 0 {
		return "", errors.New("no final gate claim list in scripts/finalgate/main.go")
	}
	ids := make([]string, 0, len(texts))
	for id := range texts {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, _ := strconv.Atoi(ids[i])
		b, _ := strconv.Atoi(ids[j])
		return a < b
	})
	h := sha256.New()
	for _, id := range ids {
		fmt.Fprintf(h, "%s\x00%s\n", id, texts[id])
	}
	return hex.EncodeToString(h.Sum(nil)), nil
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
	currentFinalgateEvidence:             {"FINALGATE RUN CURRENT", "app test functions: ", "lrecon digest: ", "CLAIMTEXT ", "AGGREGATE ", "VERDICT COMPLETE"},
	"scripts/finalgate/evidence/K12.txt": {"app test functions:", "lrecon digest:", "EXIT="},
	"scripts/finalgate/evidence/K15.txt": {"--- PASS: TestEveryDecisionPointSteers"},
	"scripts/finalgate/evidence/K16.txt": {"--- PASS: TestEveryDecisionPointLive"},
}

var (
	recordedTests     = regexp.MustCompile(`(?m)^app test functions: ([0-9]+)$`)
	recordedDigest    = regexp.MustCompile(`(?m)^lrecon digest: ([0-9a-f]{64})$`)
	recordedExit      = regexp.MustCompile(`(?m)^EXIT=[0-9]+$`)
	recordedPass      = regexp.MustCompile(`(?m)^PASS (?:10|([0-9]))/10(?:, skipped: ([0-9 ]+))?$`)
	recordedSkip      = regexp.MustCompile(`(?m)^SKIP ([0-9]+)/10:`)
	recordedClaim     = regexp.MustCompile(`(?m)^K([0-9]+)\s+done\s+([0-9]\.[0-9]{4})$`)
	recordedClaimText = regexp.MustCompile(`^CLAIMTEXT ([0-9a-f]{64}) closed ([0-9]+)/([0-9]+)$`)
	recordedVerdict   = regexp.MustCompile(`(?m)^VERDICT COMPLETE ([0-9]+)/([0-9]+)$`)
	recordedAggregate = regexp.MustCompile(`(?m)^AGGREGATE .* open ([0-9]+)$`)
	recordedOK        = regexp.MustCompile(`(?m)^ok\s+\S+\s+\S+$`)
	claimID           = regexp.MustCompile(`(?m)^\t\{"K([0-9]+)",`)
	claimTextLine     = regexp.MustCompile(`(?m)^\t\{"K([0-9]+)",\s*("(?:\\.|[^"\\])*")\},?$`)
)

// transcriptVerdict checks the lines verify.sh prints about itself: the last
// line is the EXIT status it exited with, it is the only EXIT line, and the
// PASS verdict counts exactly the stages the transcript recorded as skipped.
// A verdict the script never printed, or one that claims stages it also
// recorded as skipped, is not evidence of a pass.
func transcriptVerdict(body string) error {
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	if n := len(lines); n < 2 || lines[n-1] != "EXIT=0" || !recordedPass.MatchString(lines[n-2]) {
		tail := ""
		if n >= 2 {
			tail = strings.Join(lines[n-2:], "\n")
		}
		return fmt.Errorf("last lines are %q, want a PASS n/10 verdict then EXIT=0", tail)
	}
	if len(recordedExit.FindAllString(body, -1)) != 1 {
		return errors.New("want exactly one EXIT line")
	}
	p := recordedPass.FindAllStringSubmatch(body, -1)
	if len(p) != 1 {
		return errors.New("want exactly one PASS n/10 verdict line")
	}
	passed := 10
	if p[0][1] != "" {
		passed, _ = strconv.Atoi(p[0][1])
	}
	listed := strings.Fields(p[0][2])
	skips := recordedSkip.FindAllStringSubmatch(body, -1)
	skipped := map[string]bool{}
	for _, s := range skips {
		// verify.sh prints one SKIP line per stage; a duplicate is a
		// hand-edited verdict even if the arithmetic still balances.
		if skipped[s[1]] {
			return fmt.Errorf("SKIP %s/10 recorded more than once", s[1])
		}
		skipped[s[1]] = true
		// verify.sh prints a SKIP line only for its two opt-in stages; a
		// transcript claiming any other stage was skipped is fabricated.
		if s[1] != "5" && s[1] != "9" {
			return fmt.Errorf("SKIP %s/10: verify.sh only skips stages 5 and 9", s[1])
		}
	}
	for _, n := range listed {
		if !skipped[n] {
			return fmt.Errorf("verdict lists skipped stage %s but no SKIP %s/10 line recorded it", n, n)
		}
		delete(skipped, n)
	}
	if len(skips) != len(listed) || passed+len(skips) != 10 {
		return fmt.Errorf("PASS %d/10 with %d skip lines and %d skipped stages does not add up", passed, len(skips), len(listed))
	}
	for n := range skipped {
		return fmt.Errorf("SKIP %s/10 recorded but the verdict does not list it", n)
	}
	return nil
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
		{"lrecon digest:", recordedDigest},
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
	if m := recordedDigest.FindStringSubmatch(body); m != nil {
		if want := manifestDigest(root); want != "" && want != m[1] {
			return fmt.Errorf("evidence stale: %s digest %s, manifest %s", rel, m[1], want)
		}
	}
	return nil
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
	raw, err := os.ReadFile(filepath.Join(root, "walsy-system1.digest.json"))
	if err != nil {
		return ""
	}
	var file struct {
		Target struct {
			FileSHA256 string `json:"file_sha256"`
		} `json:"target"`
	}
	if json.Unmarshal(raw, &file) != nil {
		return ""
	}
	return file.Target.FileSHA256
}

// binaryDigest hashes the bytes that would actually ship: a manifest string
// alone cannot bind an approval to a binary rebuilt after the approval.
func binaryDigest(root string) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, "walsy-system1"))
	if err != nil {
		return "", fmt.Errorf("release binary unreadable: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// changelogHasHeading requires the tag to start a Markdown heading line, so a
// release tag merely mentioned in prose cannot satisfy the gate.
func changelogHasHeading(changelog, version string) bool {
	for _, line := range strings.Split(changelog, "\n") {
		if !strings.HasPrefix(line, "#") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimLeft(line, "#"))
		if rest == version || strings.HasPrefix(rest, version+" ") {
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
		"state": fmt.Sprintf(finalStateFmt, version, localEvidence(root), owner, approvalConfigAsserted(version, manifestDigest(root))),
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
	resp, err := (&http.Client{CheckRedirect: refuseRedirect}).Do(req)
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
	if a.Choice != "complete" || a.Confidence < thr || a.Confidence > 1 {
		return fmt.Errorf("final label %q confidence %.3f is not complete at >= %.3f", a.Choice, a.Confidence, thr)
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
	b, err := app.ReadStateFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		name, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && name == key {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
