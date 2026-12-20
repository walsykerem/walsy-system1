package app

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRouterAdmissionQuota(t *testing.T) {
	a := NewRouterAdmission()
	now := time.Unix(1000, 0)
	q := RouterQuota{MaxConcurrency: 1, RPM: 2, TPM: 100, WindowSeconds: 60}
	lease, reason := a.Admit("a", "", 10, q, now)
	if reason != "" {
		t.Fatalf("first admit denied: %s", reason)
	}
	if _, reason := a.Admit("a", "", 10, q, now); reason != "concurrency" {
		t.Fatalf("second admit reason = %q, want concurrency", reason)
	}
	lease.Release()
	lease.Release()
	lease2, reason := a.Admit("a", "", 10, q, now.Add(time.Second))
	if reason != "" {
		t.Fatalf("after release denied: %s", reason)
	}
	lease2.Release()
	if _, reason := a.Admit("a", "", 10, q, now.Add(2*time.Second)); reason != "rpm" {
		t.Fatalf("third admit reason = %q, want rpm", reason)
	}
	if _, reason := a.Admit("a", "", 10, q, now.Add(61*time.Second)); reason != "" {
		t.Fatalf("window did not expire: %s", reason)
	}
}

func TestRouterAdmissionTPMAndPublic(t *testing.T) {
	a := NewRouterAdmission()
	now := time.Unix(2000, 0)
	q := RouterQuota{TPM: 25, PublicRPM: 2, WindowSeconds: 60}
	if _, r := a.Admit("a", "", 20, q, now); r != "" {
		t.Fatalf("first: %s", r)
	}
	if _, r := a.Admit("a", "", 10, q, now); r != "tpm" {
		t.Fatalf("tpm reason = %q", r)
	}
	if _, r := a.Admit("b", "", 1, q, now); r != "" {
		t.Fatalf("public first: %s", r)
	}
	if _, r := a.Admit("c", "", 1, q, now); r != "public_rpm" {
		t.Fatalf("public reason = %q", r)
	}
}

func TestRouterAdmissionFairnessAndPin(t *testing.T) {
	a := NewRouterAdmission()
	now := time.Unix(3000, 0)
	q := RouterQuota{RPM: 4, PublicRPM: 100, FairShare: true, WindowSeconds: 60}
	for i := 0; i < 2; i++ {
		if _, r := a.Admit("a", "", 1, q, now); r != "" {
			t.Fatalf("a/%d denied: %s", i, r)
		}
		if _, r := a.Admit("b", "", 1, q, now); r != "" {
			t.Fatalf("b/%d denied: %s", i, r)
		}
	}
	if _, r := a.Admit("a", "", 1, q, now); r != "fairness" {
		t.Fatalf("over-share a reason = %q, want fairness", r)
	}
	if _, r := a.Admit("a", "a", 1, q, now); r != "pin_self" {
		t.Fatalf("self pin reason = %q, want pin_self", r)
	}
	if _, r := a.Admit("../x", "", 1, q, now); r != "scope" {
		t.Fatalf("bad scope reason = %q", r)
	}
}

func TestRouterKeyRefStrictAndScopedBurn(t *testing.T) {
	ref, err := ParseRouterKeyRef("team_a.slot-1")
	if err != nil || ref.Scope != "team_a" || ref.Slot != "slot-1" {
		t.Fatalf("parse = %+v, %v", ref, err)
	}
	for _, bad := range []string{"", "a", "a.b.c", "A.b", "a.b,c", " a.b", "a.b ", "a..b", "a.b=c"} {
		if _, err := ParseRouterKeyRef(bad); err == nil {
			t.Fatalf("accepted malformed ref %q", bad)
		}
	}
	h := http.Header{}
	h.Add(RouterKeyRefHeader, "a.b")
	h.Add(RouterKeyRefHeader, "a.c")
	if _, seen, err := RouterKeyRefFromHeaders(h); !seen || err == nil {
		t.Fatalf("duplicate header accepted")
	}
	pool := NewRouterKeyRefPool()
	now := time.Unix(4000, 0)
	pool.Burn("a", "0", now)
	if slot, ok := pool.Select("a", routerKeySlots(2), now); !ok || slot != "1" {
		t.Fatalf("a select = %q,%v", slot, ok)
	}
	if slot, ok := pool.Select("b", routerKeySlots(2), now); !ok || slot != "0" {
		t.Fatalf("burn leaked across scope: %q,%v", slot, ok)
	}
	pool.Burn("a", "1", now)
	if _, ok := pool.Select("a", routerKeySlots(2), now); ok {
		t.Fatal("all slots burned but select succeeded")
	}
}

func TestRouterPIIMinimization(t *testing.T) {
	cases := map[string]string{
		"mail kerem@example.com now":         "mail [pii:email] now",
		"tel +90 532 123 45 67":              "tel [pii:phone]",
		"iban TR330006100519786457841326":    "iban [pii:iban]",
		"tckn: 12345678901":                  "tckn: [pii:id]",
		"card 4111 1111 1111 1111":           "card [pii:card]",
		"build 202612211234567 (not a card)": "build 202612211234567 (not a card)",
	}
	for in, want := range cases {
		if got := minimizePII(in); got != want {
			t.Fatalf("minimizePII(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRouterPIIReceiptRedaction(t *testing.T) {
	path := t.TempDir() + "/receipts.jsonl"
	dec := RouterDecision{Status: RouterNoDecision, Reason: "contact kerem@example.com",
		Selected: "call +90 532 123 45 67", SnapshotHash: "abc", PolicyHash: "def"}
	if err := AppendRouterReceipt(path, dec); err != nil {
		t.Fatal(err)
	}
	bodyBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body := string(bodyBytes)
	if strings.Contains(body, "kerem@example.com") || strings.Contains(body, "532 123 45 67") {
		t.Fatalf("receipt leaked PII: %s", body)
	}
	if !strings.Contains(body, "[pii:email]") {
		t.Fatalf("receipt missing redaction marker: %s", body)
	}
}
