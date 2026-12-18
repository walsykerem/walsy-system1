// Command evidencecheck verifies that recorded finalgate evidence is pinned to
// the claim text currently in scripts/finalgate/main.go. It is read-only and
// never calls System One.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"walsy-system1/scripts/verifykit"
)

var (
	currentPin   = regexp.MustCompile(`(?m)^CLAIMTEXT ([0-9a-f]{64}) closed ([0-9]+)/([0-9]+)$`)
	historyPin   = regexp.MustCompile(`(?m)^# CLAIMTEXT ([0-9a-f]{64})`)
	doneLine     = regexp.MustCompile(`(?m)^K([0-9]+)[ \t]+done[ \t]+([0-9]+\.[0-9]+)$`)
	doneLineLike = regexp.MustCompile(`^K[0-9]+[ \t]`)
	citedLine    = regexp.MustCompile(`(?m)^cited sha256: ([0-9a-f]{64})$`)
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: evidencecheck")
		return 2
	}
	claims, err := verifykit.ReadClaims(filepath.Join("scripts", "finalgate", "main.go"))
	if err != nil {
		fmt.Fprintf(stderr, "evidence pins: BLOCKED: %v\n", err)
		return 2
	}
	fp := verifykit.FingerprintClaims(claims)
	if err := verifykit.ValidateClaimFacts(".", claims); err != nil {
		fmt.Fprintf(stderr, "STALE PIN: %v\n", err)
		return 1
	}
	dir := filepath.Join("scripts", "finalgate", "evidence")
	if err := checkCurrent(filepath.Join(dir, "FINALGATE-CURRENT.txt"), claims, fp, "."); err != nil {
		fmt.Fprintf(stderr, "STALE PIN: %v\n", err)
		return 1
	}
	if err := checkHistory(filepath.Join(dir, "FINALGATE-R9.txt"), fp); err != nil {
		fmt.Fprintf(stderr, "STALE PIN: %v\n", err)
		return 1
	}
	if err := checkTranscript(filepath.Join(dir, "K12.txt")); err != nil {
		fmt.Fprintf(stderr, "STALE PIN: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "evidence pins: OK (%d claims, fingerprint %s)\n", len(claims), fp)
	return 0
}

func checkCurrent(path string, claims []verifykit.Claim, fp, root string) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%s unreadable: %w", path, err)
	}
	if strings.Contains(string(body), "HISTORICAL RECORD") {
		return fmt.Errorf("%s is marked historical but must hold the current pin", path)
	}
	var pin []string
	for _, line := range strings.Split(string(body), "\n") {
		if !strings.Contains(line, "CLAIMTEXT") {
			continue
		}
		m := currentPin.FindStringSubmatch(line)
		if m == nil {
			return fmt.Errorf("%s has a malformed CLAIMTEXT line", path)
		}
		if pin != nil {
			return fmt.Errorf("%s has more than one CLAIMTEXT pin line", path)
		}
		pin = m
	}
	if pin == nil {
		return fmt.Errorf("%s has no CLAIMTEXT <hash> closed <n>/<n> line", path)
	}
	if pin[1] != fp {
		return fmt.Errorf("%s records CLAIMTEXT %s, current claim text hashes to %s; re-run finalgate and re-pin evidence, do not hand-edit scores", path, pin[1], fp)
	}
	closed, err1 := strconv.Atoi(pin[2])
	total, err2 := strconv.Atoi(pin[3])
	if err1 != nil || err2 != nil || closed != len(claims) || total != len(claims) {
		return fmt.Errorf("%s records %s/%s closed, current claim list has %d claims", path, pin[2], pin[3], len(claims))
	}
	var malformedDone error
	for _, line := range strings.Split(string(body), "\n") {
		if doneLineLike.MatchString(line) && doneLine.FindStringSubmatch(line) == nil {
			malformedDone = fmt.Errorf("%s has a malformed done line", path)
			break
		}
	}
	seen := map[string]bool{}
	for _, hit := range doneLine.FindAllStringSubmatch(string(body), -1) {
		confidence, err := strconv.ParseFloat(hit[2], 64)
		if err != nil || confidence < 0 || confidence > 1 {
			return fmt.Errorf("%s records out-of-range confidence %s for K%s", path, hit[2], hit[1])
		}
		if confidence < 0.8 {
			return fmt.Errorf("%s records confidence %s for K%s below the 0.8 close threshold", path, hit[2], hit[1])
		}
		seen["K"+hit[1]] = true
	}
	for _, c := range claims {
		if !seen[c.ID] {
			return fmt.Errorf("%s has no done score for %s", path, c.ID)
		}
	}
	if n := doneLine.FindAllStringSubmatchIndex(string(body), -1); len(n) != len(claims) {
		return fmt.Errorf("%s has %d done scores, current claim list has %d", path, len(n), len(claims))
	}
	if malformedDone != nil {
		return malformedDone
	}
	cited := citedLine.FindStringSubmatch(string(body))
	if cited == nil {
		return fmt.Errorf("%s has no cited sha256 line", path)
	}
	want, err := verifykit.CitedDigest(root, claims)
	if err != nil {
		return fmt.Errorf("%s: cannot hash cited files: %w", path, err)
	}
	if cited[1] != want {
		return fmt.Errorf("%s records cited sha256 %s, current tree hashes to %s; re-run finalgate and re-pin evidence", path, cited[1], want)
	}
	return nil
}

func checkHistory(path, current string) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%s unreadable: %w", path, err)
	}
	if !strings.Contains(string(body), "HISTORICAL RECORD") {
		return fmt.Errorf("%s must stay marked historical", path)
	}
	var pin []string
	for _, line := range strings.Split(string(body), "\n") {
		if !strings.HasPrefix(line, "# CLAIMTEXT") {
			continue
		}
		m := historyPin.FindStringSubmatch(line)
		if m == nil {
			return fmt.Errorf("%s has a malformed historical CLAIMTEXT pin", path)
		}
		if pin != nil {
			return fmt.Errorf("%s has more than one historical CLAIMTEXT pin", path)
		}
		pin = m
	}
	if pin == nil {
		return fmt.Errorf("%s has no historical CLAIMTEXT pin", path)
	}
	if pin[1] == current {
		return fmt.Errorf("%s was re-pinned to current claims; its scores were measured against the original text and must keep their own fingerprint", path)
	}
	return nil
}

func checkTranscript(path string) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%s unreadable: %w", path, err)
	}
	if err := verifykit.VerifyVerdict(string(body)); err != nil {
		return fmt.Errorf("%s verdict is invalid: %w", path, err)
	}
	return nil
}
