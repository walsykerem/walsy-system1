package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func receiptTestLine(t *testing.T, rec routerReceipt) []byte {
	t.Helper()
	hash, err := routerReceiptHash(rec.Prev, rec)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	body, err := canonicalJSON(routerReceiptEntry{routerReceipt: rec, Hash: hash})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return append(body, '\n')
}

func TestRouterReceiptPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	want := filepath.Join(home, ".walsy-system1", "router-decisions.jsonl")
	if got := RouterReceiptPath(); got != want {
		t.Fatalf("RouterReceiptPath = %q, want %q", got, want)
	}
}

func TestRouterReceiptAppendVerify(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state", "router-decisions.jsonl")
	first := RouterDecision{
		Status:       RouterSelected,
		Selected:     "tool.a",
		Reason:       "highest",
		Candidates:   []string{"tool.a", "tool.b"},
		SnapshotHash: "snap",
		PolicyHash:   "pol",
		Stage:        "test",
	}
	second := RouterDecision{Status: RouterNoDecision, Reason: "none"}
	if err := AppendRouterReceipt(path, first); err != nil {
		t.Fatalf("append first: %v", err)
	}
	if err := AppendRouterReceipt(path, second); err != nil {
		t.Fatalf("append second: %v", err)
	}
	if err := VerifyRouterReceipts(path); err != nil {
		t.Fatalf("verify: %v", err)
	}
	dirInfo, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0700 {
		t.Fatalf("dir perm = %o, want 0700", perm)
	}
	fileInfo, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fileInfo.Mode().Perm(); perm != 0600 {
		t.Fatalf("file perm = %o, want 0600", perm)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines = %d, want 2", len(lines))
	}
	if !strings.Contains(lines[0], `"seq":0`) || !strings.Contains(lines[0], `"prev":""`) {
		t.Fatalf("genesis line malformed: %s", lines[0])
	}
}

func TestVerifyRouterReceiptsReportsCountAndHead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state", "router-decisions.jsonl")
	for i := 0; i < 2; i++ {
		if err := AppendRouterReceipt(path, RouterDecision{Status: RouterNoDecision, Reason: "none"}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	count, head, err := verifyRouterReceipts(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if count != 2 || head == "" {
		t.Fatalf("count, head = %d, %q; want 2 and a hash", count, head)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	var last routerReceiptEntry
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil {
		t.Fatal(err)
	}
	if head != last.Hash {
		t.Fatalf("head = %q, want last hash %q", head, last.Hash)
	}

	// Tampering the middle line breaks the chain: the count stops there and
	// the error names the receipt, never its payload.
	tampered := strings.Replace(lines[0], `"reason":"none"`, `"reason":"edit"`, 1)
	if err := os.WriteFile(path, []byte(tampered+"\n"+lines[1]+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	count, head, err = verifyRouterReceipts(path)
	if err == nil || !strings.Contains(err.Error(), "router receipt:") {
		t.Fatalf("tampered verify err = %v, want a chain error", err)
	}
	if count != 0 || head != "" {
		t.Fatalf("tampered count, head = %d, %q; want 0 and empty", count, head)
	}
}

func TestRouterReceiptTamperDetected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "router-decisions.jsonl")
	if err := AppendRouterReceipt(path, RouterDecision{Status: RouterSelected, Selected: "tool.a"}); err != nil {
		t.Fatal(err)
	}
	if err := AppendRouterReceipt(path, RouterDecision{Status: RouterNoDecision, Reason: "none"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tampered := strings.Replace(string(raw), `"status":"no_decision"`, `"status":"selected"`, 1)
	if tampered == string(raw) {
		t.Fatal("tamper target not found")
	}
	if err := os.WriteFile(path, []byte(tampered), 0600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyRouterReceipts(path); err == nil {
		t.Fatal("tampered chain verified")
	}
}

func TestRouterReceiptGapDetected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "router-decisions.jsonl")
	first := routerReceipt{Seq: 0, Status: string(RouterSelected), Selected: "tool.a"}
	line0 := receiptTestLine(t, first)
	hash0, err := routerReceiptHash(first.Prev, first)
	if err != nil {
		t.Fatal(err)
	}
	second := routerReceipt{Seq: 2, Prev: hash0, Status: string(RouterNoDecision)}
	raw := append(append([]byte{}, line0...), receiptTestLine(t, second)...)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyRouterReceipts(path); err == nil || !strings.Contains(err.Error(), "gap") {
		t.Fatalf("verify err = %v, want sequence gap", err)
	}
}

func TestRouterReceiptSymlinkRejected(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.jsonl")
	path := filepath.Join(dir, "router-decisions.jsonl")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if err := AppendRouterReceipt(path, RouterDecision{Status: RouterSelected}); err == nil {
		t.Fatal("append through symlink was allowed")
	}
	if err := VerifyRouterReceipts(path); err == nil {
		t.Fatal("verify through symlink was allowed")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("symlink target touched: %v", err)
	}
}

func TestRouterDecisionJEVHashMatchesDecisionFields(t *testing.T) {
	d := RouterDecision{Status: RouterSelected, Selected: "tool.a", JEVChoice: "tool.a", Stage: "final"}
	sum := sha256.Sum256([]byte("selected\x00tool.a\x00tool.a\x00final"))
	want := hex.EncodeToString(sum[:])
	if got := routerDecisionJEVHash(d); got != want {
		t.Fatalf("hash = %q, want %q", got, want)
	}
	if len(routerDecisionJEVHash(d)) != 64 {
		t.Fatalf("hash length = %d, want 64", len(routerDecisionJEVHash(d)))
	}
}

func TestRouterV2DoesNotWriteRawTraceFile(t *testing.T) {
	t.Setenv("WALSY_ROUTER_RAW", "on")
	t.Setenv("HOME", t.TempDir())
	set := NewCandidateSet("test", []Candidate{
		{ID: "tool.a", Kind: "tool", Name: "A", Risk: "low", Available: true, Verified: true},
	})
	ask := func(string, soQuestion) soDecision {
		return soDecision{Choice: "tool.a", Conf: 0.95, Probabilities: map[string]float64{"tool.a": 0.95}}
	}
	res, ok := routeV2("pick", stateEnvelope{}, set, DefaultRouterPolicy(), ask)
	if !ok {
		t.Fatal("routeV2 failed")
	}
	_ = res
	dir := filepath.Join(os.Getenv("HOME"), routerDir)
	if _, err := os.Stat(filepath.Join(dir, "raw-jev.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("raw-jev.jsonl stat err = %v, want not exist", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Type().IsRegular() {
			t.Fatalf("unexpected regular file %s", e.Name())
		}
	}
}

func TestRouterReceiptCarriesOutcomeFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "router-decisions.jsonl")
	first := RouterDecision{
		Status: RouterSelected, Selected: "tool.a", Reason: "post_check:low_quality",
		Outcome: "low_quality", LatencyMS: 42, Cost: 3, Feedback: "timeout",
		Escalated: true, NextCandidate: "tool.b",
	}
	// A pre-outcome row has none of the new fields. Its canonical body must
	// still hash the same, so an old chain keeps verifying after the upgrade.
	second := RouterDecision{Status: RouterNoDecision, Reason: "none"}
	if err := AppendRouterReceipt(path, first); err != nil {
		t.Fatal(err)
	}
	if err := AppendRouterReceipt(path, second); err != nil {
		t.Fatal(err)
	}
	if err := VerifyRouterReceipts(path); err != nil {
		t.Fatalf("verify: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{`"outcome":"low_quality"`, `"latency_ms":42`, `"cost":3`, `"feedback":"timeout"`, `"escalated":true`, `"next_candidate":"tool.b"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("receipt missing %s: %s", want, text)
		}
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if strings.Contains(lines[1], `"outcome"`) || strings.Contains(lines[1], `"next_candidate"`) {
		t.Fatalf("zero fields must stay omitted: %s", lines[1])
	}
}
