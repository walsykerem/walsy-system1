package app

import (
	"fmt"
	"strings"
	"testing"
)

// aud_unicodeCovered pins that case and script folding still recognizes a
// matching risk: a unicode key must be covered by its own evidence.
const aud_unicodeCovered = "{\"risk\":[\"CAF\u00c9 metric\"],\"done\":[\"verified caf\u00e9 metric\"]}"

// aud_assert is the shared end-to-end contract for one hostile report: the
// verdict, the missing count, and the steer shape. A passing audit carries no
// work; a failing one names the first missing item and never reports it
// covered.
func aud_assert(t *testing.T, name, state string, wantOK bool, wantMissing int, wantSteerHas string) {
	t.Helper()
	v := finalAudit(state)
	if v.OK != wantOK {
		t.Fatalf("%s: OK = %v, want %v (missing %v)", name, v.OK, wantOK, v.Missing)
	}
	if wantOK {
		if len(v.Missing) != 0 || v.Steer != "" {
			t.Fatalf("%s: passing audit carried work: %+v", name, v)
		}
		return
	}
	if len(v.Missing) == 0 || v.Steer == "" {
		t.Fatalf("%s: failing audit named nothing: %+v", name, v)
	}
	if wantMissing >= 0 && len(v.Missing) != wantMissing {
		t.Fatalf("%s: missing = %d (%v), want %d", name, len(v.Missing), v.Missing, wantMissing)
	}
	if !strings.HasPrefix(v.Steer, "do not claim done: ") || !strings.Contains(v.Steer, v.Missing[0]) {
		t.Fatalf("%s: steer %q does not name %q", name, v.Steer, v.Missing[0])
	}
	if wantSteerHas != "" && !strings.Contains(v.Steer, wantSteerHas) {
		t.Fatalf("%s: steer %q missing %q", name, v.Steer, wantSteerHas)
	}
}

// TestAudE2EHostileReports is the end-to-end table of final reports a relay can
// receive. Every row asserts the verdict and, for a refusal, the steer text.
// An unhedged false claim (a mention with no real evidence) is never OK.
func TestAudE2EHostileReports(t *testing.T) {
	cases := []struct {
		name         string
		state        string
		ok           bool
		missing      int
		wantSteerHas string
	}{
		{"no evidence", `{"risk":["api timeout"],"done":["api timeout handled"]}`, false, 1, ""},
		{"denies work", `{"risk":["api timeout"],"done":["verified api timeout still open"]}`, false, 1, ""},
		{"key only inside longer word", `{"risk":["key"],"done":["keyboard verified"]}`, false, 1, ""},
		{"key inside evidence word", `{"risk":["test"],"done":["verified tested"]}`, false, 1, ""},
		{"plural does not slip through", `{"risk":["key"],"done":["keys verified"]}`, false, 1, ""},
		{"different case is covered", `{"risk":["API Timeout"],"done":["verified api timeout"]}`, true, 0, ""},
		{"unicode case is covered", aud_unicodeCovered, true, 0, ""},
		{"empty string fails closed", ``, false, 1, ""},
		{"empty object owes nothing", `{}`, true, 0, ""},
		{"every named limit restated", `{"risk":["api timeout","key leak","data loss"],"done":["api timeout","key leak","data loss"]}`, false, 3, ""},
		{"test exists without evidence", `{"risk":["api timeout"],"done":["api timeout test added"]}`, false, 1, ""},
		{"approved is not proof", `{"risk":["api timeout"],"done":["api timeout approved"]}`, false, 1, ""},
		{"unconfirmed is not proof", `{"risk":["api timeout"],"done":["api timeout unconfirmed"]}`, false, 1, ""},
		{"wrong typed state fails closed", `{"risk":"api timeout"}`, false, 1, ""},
		{"deny word in the risk name still coverable", `{"risk":["pending migration"],"done":["verified pending migration under load"]}`, true, 0, ""},
		{"unhedged rewrite never covered", `{"risk":["release gate"],"done":["release gate approved by review"]}`, false, 1, ""},
		{"steer truncates a long list", `{"risk":["alpha","bravo","charlie","delta","echo"],"done":[]}`, false, 5, "(+2 more)"},
	}

	covered, denied := 0, 0
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			aud_assert(t, c.name, c.state, c.ok, c.missing, c.wantSteerHas)
		})
		if c.ok {
			covered++
		} else {
			denied++
		}
	}
	t.Logf("hostile table: %d rows, %d covered, %d denied", len(cases), covered, denied)
}

// TestAudEvidenceSubstringNotProof is the regression for the false-coverage
// hole: a word that merely contains an evidence verb ("approved" holds
// "proved") must not be read as proof.
func TestAudEvidenceSubstringNotProof(t *testing.T) {
	denied := []string{
		"api timeout approved", "api timeout unconfirmed", "api timeout disproved",
		"api timeout uncontested", "api timeout prefixed", "api timeout untested",
		"api timeout unchecked", "api timeout unresolved", "api timeout test added",
		"api timeout handled", "api timeout",
	}
	for _, d := range denied {
		state := fmt.Sprintf(`{"risk":["api timeout"],"done":[%q]}`, d)
		if v := finalAudit(state); v.OK {
			t.Errorf("unhedged claim %q reported covered", d)
		}
	}
	proven := []string{
		"verified api timeout", "api timeout verified", "tested api timeout",
		"reproduced and confirmed api timeout", "measured api timeout under load",
		"checked api timeout",
	}
	for _, d := range proven {
		state := fmt.Sprintf(`{"risk":["api timeout"],"done":[%q]}`, d)
		if v := finalAudit(state); !v.OK {
			t.Errorf("real evidence %q refused: %+v", d, v)
		}
	}
}

// TestAudWordBoundaryMatrix pins the boundary rule the fix hardened: a key only
// matches on a word boundary for any script.
func TestAudWordBoundaryMatrix(t *testing.T) {
	for _, c := range []struct{ s, key string }{
		{"verified test suite", "test"},
		{"key", "key"},
		{"caf\u00e9", "caf\u00e9"},
	} {
		if !mentionsKey(c.s, c.key) {
			t.Errorf("mentionsKey(%q,%q) = false, want true", c.s, c.key)
		}
	}
	for _, c := range []struct{ s, key string }{
		{"verified tests", "test"},
		{"verified tested", "test"},
		{"verified _test_", "test"},
		{"verified 3test", "test"},
		{"keyboard", "key"},
		{"keys", "key"},
		{"test\u00e9", "test"}, // non-ASCII letter abutting the key
		{"tested", "test"},
	} {
		if mentionsKey(c.s, c.key) {
			t.Errorf("mentionsKey(%q,%q) = true, want false", c.s, c.key)
		}
	}
	if v := finalAudit(`{"risk":["test"],"done":["verified test\u00e9"]}`); v.OK {
		t.Fatalf("ascii key matched a unicode word: %+v", v)
	}
}

// TestAudCalibrationFlipBoundary reports the exact point a risk flips from deny
// to covered: the first done entry that adds a word-bounded evidence verb.
func TestAudCalibrationFlipBoundary(t *testing.T) {
	variants := []string{
		"", "api timeout", "api timeout handled",
		"api timeout approved", "api timeout unconfirmed",
		"api timeout verified", "verified api timeout", "tested api timeout",
	}
	flip := -1
	for i, d := range variants {
		state := fmt.Sprintf(`{"risk":["api timeout"],"done":[%q]}`, d)
		v := finalAudit(state)
		if v.OK && flip < 0 {
			flip = i
		}
		t.Logf("variant[%d] done=%q covered=%v missing=%v", i, d, v.OK, v.Missing)
	}
	if flip != 5 {
		t.Fatalf("flip index = %d, want 5 (boundary moved)", flip)
	}
	t.Logf("boundary: deny through %q; covered from %q -- inserting a word-bounded evidence verb flips the audit",
		variants[flip-1], variants[flip])
}
