//go:build archive

package app

import "testing"

// A leading "$" is not an env reference by itself: bcrypt and argon2 hashes
// start with one, so skipping every "$" value let real credentials through.
func TestLiteralSecretEnvRefsAndHashes(t *testing.T) {
	accepted := []struct{ key, val string }{
		{"api_key", "${HOME}"},
		{"api_key", "$HOME"},
		{"api_key", "os.Getenv(\"API_KEY\")"},
	}
	for _, c := range accepted {
		if got := literalSecretKind(c.key, c.val); got != "" {
			t.Errorf("literalSecretKind(%q,%q) = %q, want pass", c.key, c.val, got)
		}
	}

	refused := []struct{ key, val string }{
		{"password", "$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"},
		{"password", "$argon2id$v=19$m=65536,t=3,p=4$c29tZXNhbHQ$YW5vdGhlcnNhbHQ"},
		{"password", "$upersecret123"},
		{"password", "hunter2$ecret"},
	}
	for _, c := range refused {
		if got := literalSecretKind(c.key, c.val); got == "" {
			t.Errorf("literalSecretKind(%q,%q) = pass, want refusal", c.key, c.val)
		}
	}
}

// The write guard must refuse the same hash literals and still accept env refs.
func TestDiffSecurityCheckDollarHashes(t *testing.T) {
	accepted := []string{
		"api_key = ${HOME}\n",
		"api_key = $HOME\n",
		"api_key = os.Getenv(\"API_KEY\")\n",
	}
	for _, body := range accepted {
		if got := diffSecurityCheck("a.go", "", body); got.Refuse {
			t.Errorf("diffSecurityCheck(%q) refused: %+v", body, got)
		}
	}
	refused := []string{
		"password = \"$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy\"\n",
		"password = \"$argon2id$v=19$m=65536,t=3,p=4$c29tZXNhbHQ$YW5vdGhlcnNhbHQ\"\n",
		"password = \"$upersecret123\"\n",
		"password = \"hunter2$ecret\"\n",
	}
	for _, body := range refused {
		got := diffSecurityCheck("a.go", "", body)
		if !got.Refuse || got.Code != "diff-secret" {
			t.Errorf("diffSecurityCheck(%q) = %+v, want diff-secret", body, got)
		}
	}
}
