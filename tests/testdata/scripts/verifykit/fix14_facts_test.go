package verifykit

import (
	"strings"
	"testing"
)

func TestValidateClaimFactsMissingGoModFailsClosed(t *testing.T) {
	root := t.TempDir()
	err := ValidateClaimFacts(root, []Claim{{ID: "K1", Text: "claim"}})
	if err == nil || !strings.Contains(err.Error(), "go.mod") {
		t.Fatalf("ValidateClaimFacts without go.mod = %v, want go.mod refusal", err)
	}
}
