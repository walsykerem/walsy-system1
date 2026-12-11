//go:build archive

package app

import "testing"

// Two registry providers can share a hostname on different ports; the key must
// follow the exact endpoint (scheme+host+port+path), not just the hostname.
func TestSOKeyScopeProviderPortExact(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EVREN_API_KEY", "")
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	saved := soEndpoint
	t.Cleanup(func() { soEndpoint = saved })

	const (
		other = "http://127.0.0.1:9102/v1/systemone"
		want  = "http://127.0.0.1:9101/v1/systemone"
	)
	if err := writeRegistryLines([]provider{
		{Name: "SIM/SO-OTHER", Base: other, KeyEnv: "SIM_SO_OTHER_KEY"},
		{Name: "SIM/SO-WANT", Base: want, KeyEnv: "SIM_SO_WANT_KEY"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := writeKeyList("SIM/SO-OTHER", []string{"port-other-key"}); err != nil {
		t.Fatal(err)
	}
	if err := writeKeyList("SIM/SO-WANT", []string{"port-want-key"}); err != nil {
		t.Fatal(err)
	}

	if got := soAPIKeyFor(want); got != "port-want-key" {
		t.Fatalf("soAPIKeyFor(%q)=%q, want provider key for the exact endpoint", want, got)
	}
	if got := soAPIKeyFor(other); got != "port-other-key" {
		t.Fatalf("soAPIKeyFor(%q)=%q, want provider key for the exact endpoint", other, got)
	}
	soEndpoint = want
	if got := soAPIKey(); got != "port-want-key" {
		t.Fatalf("soAPIKey()=%q, want key scoped to soEndpoint", got)
	}
}

// An advisory endpoint override must never carry the Evren key to a remote
// candidate: no provider there means no key, not the baked credential.
func TestSOKeyScopeAdvisoryRemoteCandidate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	t.Setenv("EVREN_API_KEY", "evren-secret-key")
	const remote = "https://remote.example/v1/systemone"
	t.Setenv("WALSY_SO_ENDPOINTS", remote)
	saved := soEndpoint
	soEndpoint = remote
	t.Cleanup(func() { soEndpoint = saved })

	pool := soPool()
	if len(pool) != 1 {
		t.Fatalf("soPool()=%d candidates, want 1", len(pool))
	}
	if pool[0].Base != remote {
		t.Fatalf("candidate base=%q, want selected endpoint %q", pool[0].Base, remote)
	}
	if pool[0].Key == "evren-secret-key" {
		t.Fatalf("candidate key leaked the EVREN_API_KEY to %q", pool[0].Base)
	}
}

// The legacy EVREN_API_KEY path keeps working for loopback stubs.
func TestSOKeyScopeEvrenLoopback(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EVREN_API_KEY", "evren-loopback-key")
	const loopback = "http://127.0.0.1:9199/v1/systemone"
	if got := soAPIKeyFor(loopback); got != "evren-loopback-key" {
		t.Fatalf("soAPIKeyFor(%q)=%q, want EVREN_API_KEY for a loopback stub", loopback, got)
	}
}
