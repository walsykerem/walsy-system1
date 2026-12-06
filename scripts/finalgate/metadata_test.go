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
	if got := soEndpoint(); got != soEndpointDefault {
		t.Fatalf("soEndpoint() = %q, want %q", got, soEndpointDefault)
	}
	t.Setenv(soEndpointEnv, "http://127.0.0.1:1/mock")
	if got := soEndpoint(); got != "http://127.0.0.1:1/mock" {
		t.Fatalf("soEndpoint() = %q, want mock endpoint", got)
	}
}
