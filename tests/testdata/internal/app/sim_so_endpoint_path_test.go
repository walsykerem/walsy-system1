//go:build archive

package app

import "testing"

// A stored SO endpoint that gains or loses a trailing slash is the same
// endpoint; scheme, host, port and the rest of the path still distinguish.
func TestSameSOEndpointTrailingSlash(t *testing.T) {
	same := [][2]string{
		{"https://h.example/v1/systemone", "https://h.example/v1/systemone/"},
		{"https://h.example/v1/systemone/", "https://h.example/v1/systemone"},
		{"https://h.example/v1/systemone//", "https://h.example/v1/systemone"},
		{"https://h.example", "https://h.example/"},
	}
	for _, p := range same {
		if !sameSOEndpoint(p[0], p[1]) {
			t.Errorf("sameSOEndpoint(%q, %q) = false, want true", p[0], p[1])
		}
	}

	different := [][2]string{
		{"https://h.example/v1/systemone", "https://h.example/v2/systemone"},
		{"https://h.example/v1/systemone", "https://h.example/v1/systemone/extra"},
		{"https://h.example:8443/v1/systemone", "https://h.example/v1/systemone"},
		{"http://h.example/v1/systemone", "https://h.example/v1/systemone"},
		{"https://a.example/v1/systemone", "https://b.example/v1/systemone"},
	}
	for _, p := range different {
		if sameSOEndpoint(p[0], p[1]) {
			t.Errorf("sameSOEndpoint(%q, %q) = true, want false", p[0], p[1])
		}
	}
}

// Enforcing must canonicalize a baked-equivalent spelling: soPool compares the
// resolved endpoint byte-for-byte when deciding whether the oracle is pinned.
func TestSOEndpointEnforcingCanonicalizesEquivalentSpelling(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "enforcing")
	t.Setenv("WALSY_SO_ENDPOINT", "https://EVren-llmapi.ssyz.org.tr/v1/systemone/")
	t.Setenv("EVREN_API_KEY", "sim-endpoint-key")

	got := soEndpointDefault()
	if got != soEndpointDefaultBase {
		t.Fatalf("soEndpointDefault() = %q, want %q", got, soEndpointDefaultBase)
	}
	orig := soEndpoint
	soEndpoint = got
	t.Cleanup(func() { soEndpoint = orig })
	if cands := soPool(); len(cands) == 0 {
		t.Fatal("soPool() empty for canonicalized baked endpoint")
	}
}
