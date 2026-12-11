package main

import (
	"strings"
	"testing"
)

func TestClaimTextFingerprintBindsExactText(t *testing.T) {
	base := claimTextFingerprint(claims)
	changed := append([]claim(nil), claims...)
	for i := range changed {
		if changed[i].id == "K3" {
			changed[i].text += " rescored required"
		}
	}
	if len(changed) != len(claims) {
		t.Fatal("claim set changed unexpectedly")
	}
	if claimTextFingerprint(changed) == base {
		t.Fatal("changing K3 text left the claim fingerprint unchanged")
	}
}

func TestK12ClaimNamesReleaseGateGate(t *testing.T) {
	for _, c := range claims {
		if c.id != "K12" {
			continue
		}
		if !strings.Contains(c.text, "Stage 9 is gated by missing M1 approval; release gate must run") {
			t.Fatalf("K12 claim does not name the release-gate gate: %q", c.text)
		}
		if strings.Contains(c.text, "RELEASE_APPROVAL value exists on this machine") {
			t.Fatalf("K12 claim still uses the stale skip reason: %q", c.text)
		}
		return
	}
	t.Fatal("K12 claim missing")
}

func TestRunMetadataFailsClosedOutsideRepo(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := runMetadata(); err == nil || !strings.Contains(err.Error(), "release.tag") {
		t.Fatalf("runMetadata outside repo = %v, want repo-root refusal", err)
	}
}

func TestSOEndpointOverride(t *testing.T) {
	t.Setenv(soEndpointEnv, "")
	if got, trusted, err := soEndpoint(); err != nil || !trusted || got != soEndpointDefault {
		t.Fatalf("soEndpoint() = %q, %v, %v, want %q", got, trusted, err, soEndpointDefault)
	}
	t.Setenv(soEndpointEnv, "http://127.0.0.1:1/mock")
	if got, trusted, err := soEndpoint(); err != nil || trusted || got != "http://127.0.0.1:1/mock" {
		t.Fatalf("soEndpoint() = %q, %v, %v, want keyless mock endpoint", got, trusted, err)
	}
	t.Setenv(soEndpointEnv, "http://evil.example/v1/systemone")
	if _, _, err := soEndpoint(); err == nil {
		t.Fatal("unsafe override accepted")
	}
}
