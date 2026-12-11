package verifykit

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	recordedExit = regexp.MustCompile(`(?m)^EXIT=[0-9]+$`)
	recordedPass = regexp.MustCompile(`(?m)^PASS (?:10|([0-9]))/10(?:, skipped: ([0-9 ]+))?$`)
	recordedSkip = regexp.MustCompile(`(?m)^SKIP ([0-9]+)/10:`)
)

// VerifyVerdict checks the lines verify.sh prints about itself: the last line
// is EXIT=0, it is the only EXIT line, and the PASS verdict counts exactly the
// stages the transcript recorded as skipped.
func VerifyVerdict(body string) error {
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
		if skipped[s[1]] {
			return fmt.Errorf("SKIP %s/10 recorded more than once", s[1])
		}
		skipped[s[1]] = true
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
