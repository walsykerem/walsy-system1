package app

import "testing"

// Every credential assignment on an added line is scanned: an env ref or
// placeholder in the first assignment must not mask a literal in a later one.
func TestDiffSecretKindAllAssignments(t *testing.T) {
	refuse := []string{
		`cookie='literal123456'; password='literal654321'`,
		`cookie=${SESSION}; password='literal123456'`,
		`password='literal123456'; api_key=${KEY}`,
		`Cookie: ${SESSION}; Set-Cookie: token=literal123456`,
	}
	for _, line := range refuse {
		if kind := diffSecretKind(line); kind == "" {
			t.Errorf("line with a literal assignment: no refusal")
		}
	}

	pass := []string{
		`cookie=${SESSION}; password=${DB_PASSWORD}`,
		`password="placeholder"; api_key="your"`,
	}
	for _, line := range pass {
		if kind := diffSecretKind(line); kind != "" {
			t.Errorf("all-reference line: got refusal %q", kind)
		}
	}
}
