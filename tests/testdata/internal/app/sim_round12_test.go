package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestR12HomoglyphSpacedAssignmentScrubsAndRefuses(t *testing.T) {
	in := "classify p\u0430ssword = CytSecret123 please"
	got := scrubUntrustedField(in)
	if strings.Contains(got, "CytSecret123") {
		t.Fatalf("homoglyph spaced assignment leaked: %q", got)
	}
	if !strings.Contains(got, "classify") || !strings.Contains(got, "please") {
		t.Fatalf("ordinary text lost: %q", got)
	}
	if kind := diffSecretKind("p\u0430ssword = \"CytSecret123\""); kind == "" {
		t.Fatal("homoglyph key literal was not refused")
	}
}

func TestR12AuditKeepsResponseIDDropsSecret(t *testing.T) {
	line := []byte(`{"ts":"1","event":"gate","response_id":"deadbeef","approver":"ops","api_key":"leak"}`)
	fields, ok := auditSafeFields(line)
	if !ok {
		t.Fatal("audit line rejected")
	}
	if fields["response_id"] != "deadbeef" || fields["approver"] != "ops" {
		t.Fatalf("audit fields dropped: %v", fields)
	}
	if _, leaked := fields["api_key"]; leaked {
		t.Fatalf("unknown secret field kept: %v", fields)
	}
	var row auditRow
	if err := json.Unmarshal(line, &row); err != nil {
		t.Fatal(err)
	}
	if row.ResponseID != "deadbeef" || row.Approver != "ops" {
		t.Fatalf("audit row dropped fields: %+v", row)
	}
}

func TestR12MixedToolWritePathsUnion(t *testing.T) {
	paths, writes := writePathsForTool("create_script", json.RawMessage(`{"path":"/tmp/out.go","command":"printf x > /tmp/tee.go"}`))
	if !writes {
		t.Fatal("mixed tool write not flagged")
	}
	joined := strings.Join(paths, "\n")
	for _, want := range []string{"/tmp/out.go", "/tmp/tee.go"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing write path %q in %v", want, paths)
		}
	}
	if paths, writes := writePathsForTool("create_script", json.RawMessage(`{"path":"/tmp/out.go","command":"echo hi"}`)); !writes || len(paths) != 1 || paths[0] != "/tmp/out.go" {
		t.Fatalf("mixed write tool lost its path: writes=%v paths=%v", writes, paths)
	}
}
