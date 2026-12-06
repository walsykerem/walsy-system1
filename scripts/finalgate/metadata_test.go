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
