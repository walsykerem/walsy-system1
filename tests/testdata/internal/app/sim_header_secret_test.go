//go:build archive

package app

import "testing"

// Authorization/Cookie headers carry credentials; the file-write scan must
// name them like any other secret-assignment key, while env refs still pass.
func TestHeaderSecretAssignment(t *testing.T) {
	bad := []string{
		`Authorization: Bearer sk_live_abcdef123456`,
		`authorization: "abcdef123456"`,
		`Proxy-Authorization: Basic dXNlcjpwYXNz`,
		`Cookie: session=abcdef123456`,
		`Set-Cookie: token=abcdef123456; Path=/`,
	}
	for _, line := range bad {
		if kind := diffSecretKind(line); kind == "" {
			t.Errorf("diffSecretKind(%q) = %q, want a refusal", line, kind)
		}
	}

	good := []string{
		`Authorization: ${AUTH_TOKEN}`,
		`Cookie: $SESSION`,
		`authorization = os.Getenv("AUTH")`,
	}
	for _, line := range good {
		if kind := diffSecretKind(line); kind != "" {
			t.Errorf("diffSecretKind(%q) = %q, want no refusal", line, kind)
		}
	}
}
