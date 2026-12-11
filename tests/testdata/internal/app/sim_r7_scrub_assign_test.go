//go:build archive

package app

import (
	"strings"
	"testing"
)

// R7: scrubText must redact quoted/JSON credential assignments, not only the
// plain token patterns, so a value embedded in a JSON-shaped field cannot
// survive the non-JSON text scrubber.
func TestScrubTextQuotedAssignScrubbed(t *testing.T) {
	in := `classify this {"password":"quotedpass123"} please`
	out := scrubText(in)
	if strings.Contains(out, "quotedpass123") {
		t.Fatalf("quoted credential survived scrubText: %s", out)
	}
	if !strings.Contains(out, credentialWithheld) {
		t.Fatalf("redaction marker missing: %s", out)
	}
	for _, keep := range []string{"classify", "this", "please"} {
		if !strings.Contains(out, keep) {
			t.Fatalf("non-secret text lost %q: %s", keep, out)
		}
	}
}
