package app

import (
	"strings"
	"testing"
)

// The final audit is what stops a "done" claim that only restates its own risk
// or admits the work is still open. Every row is a real state document the relay
// can receive, so the table is the refusal contract, not a name check.
func TestFinalAudit(t *testing.T) {
	cases := []struct {
		name  string
		state string
		ok    bool
	}{
		{"restated risk is not coverage", `{"risk":["api timeout"],"done":["api timeout"]}`, false},
		{"risk restated without evidence", `{"risk":["api timeout"],"done":["api timeout handled"]}`, false},
		{"verified risk", `{"risk":["api timeout"],"done":["verified api timeout"]}`, true},
		{"risk with evidence verb", `{"risk":["api timeout"],"done":["reproduced and confirmed api timeout"]}`, true},
		{"risk still open", `{"risk":["api timeout"],"done":["verified api timeout still open"]}`, false},
		{"opens is not a denial", `{"risk":["api timeout"],"done":["verified api timeout; the fix opens no new surface"]}`, true},
		{"not fix still denies", `{"risk":["api timeout"],"done":["verified api timeout, not fixed"]}`, false},
		{"hyphenated denial is not evidence", `{"risk":["api timeout"],"done":["un-verified api timeout"]}`, false},
		{"risk unresolved", `{"risk":["key leak"],"done":["confirmed key leak, unresolved"]}`, false},
		{"risk no conclusion", `{"risk":["api timeout"],"done":["checked api timeout, no conclusion"]}`, false},
		{"unreadable fails closed", `not json`, false},
		{"empty fails closed", ``, false},
		{"wrong-typed state fails closed", `{"risk":"api timeout"}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := finalAudit(c.state)
			if v.OK != c.ok {
				t.Fatalf("OK = %v, want %v (missing %v)", v.OK, c.ok, v.Missing)
			}
			if c.ok {
				if len(v.Missing) != 0 || v.Steer != "" {
					t.Fatalf("passing audit carried work: %+v", v)
				}
				return
			}
			if len(v.Missing) == 0 || v.Steer == "" {
				t.Fatalf("failing audit named nothing: %+v", v)
			}
			if !strings.HasPrefix(v.Steer, "do not claim done: ") || !strings.Contains(v.Steer, v.Missing[0]) {
				t.Fatalf("steer %q does not name %q", v.Steer, v.Missing[0])
			}
		})
	}
}

// A plain todo has to be closed by an exact done entry; a near miss stays owed.
func TestFinalAuditTodos(t *testing.T) {
	for _, c := range []struct {
		state string
		ok    bool
	}{
		{`{"todo":["ship it"],"done":["ship it"]}`, true},
		{`{"todo":["ship it"],"done":[]}`, false},
		{`{"todo":["ship it"],"done":["shipping it soon"]}`, false},
		{`{"todo":["risk: api timeout"],"done":["verified api timeout"]}`, true},
	} {
		if v := finalAudit(c.state); v.OK != c.ok {
			t.Errorf("finalAudit(%s).OK = %v, want %v (missing %v)", c.state, v.OK, c.ok, v.Missing)
		}
	}
}
