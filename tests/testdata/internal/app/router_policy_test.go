package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func resetRouterForTest(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	// E1 promotion preconditions are granted by default so gate tests reach
	// their own guard. A test that pins the refusal overrides HOME again.
	writeRouterConfig(t, home, "m1_approval_owner=sim-suite\nso_go_confidence=0.9\n")
	// routerReset drains advisory SO work (transport_http.go) before it clears
	// policy state, so a late routerRecord cannot land in the next test.
	t.Cleanup(routerReset)
	routerReset()
}

func clearRouterEnv(t *testing.T, key string) {
	t.Helper()
	old, ok := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if ok {
			_ = os.Setenv(key, old)
			return
		}
		_ = os.Unsetenv(key)
	})
}

func writeRouterConfig(t *testing.T, home, body string) {
	t.Helper()
	// E1 promotion preconditions are granted by default so gate tests reach
	// their own guard. A test that pins the refusal passes its own HOME.
	if !strings.Contains(body, "m1_approval_owner") {
		body += "m1_approval_owner=sim-suite\nso_go_confidence=0.9\n"
	}
	dir := filepath.Join(home, routerDir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.txt"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRouterAllowDeny(t *testing.T) {
	resetRouterForTest(t)
	t.Setenv("WALSY_ROUTER_DENY", "read_file,shell")
	routerReset()
	if routerAllow("read_file") || routerAllow("shell") {
		t.Fatal("explicitly denied tool allowed")
	}
	if !routerAllow("fetch") || !routerAllow("") || !routerAllow("bad tool") {
		t.Fatal("default must allow all")
	}

	clearRouterEnv(t, "WALSY_ROUTER_DENY")
	home := os.Getenv("HOME")
	writeRouterConfig(t, home, "so_mode=advisory\nrouter_deny=write_file\n")
	routerReset()
	if routerAllow("write_file") || !routerAllow("read_file") {
		t.Fatal("config deny list ignored")
	}

	// A deny name that fails routerSafeField is kept raw so an explicit denial
	// still holds, and init names it in one warning line.
	if err := os.Remove(filepath.Join(home, routerDir, "config.txt")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WALSY_ROUTER_DENY", "read_file,bad tool")
	routerReset()
	// Policy init is lazy on the first allow/record call; capture that call so
	// the raw-name warning is observed exactly where production emits it.
	_, errOut := gapMainCapture(t, func() { routerAllow("read_file") })
	if !strings.Contains(errOut, "router deny entries kept raw") || !strings.Contains(errOut, "bad tool") {
		t.Fatalf("raw deny entry not reported: %q", errOut)
	}
	if routerAllow("read_file") {
		t.Fatal("safe deny entry lost after a raw deny name")
	}
	if routerAllow("bad tool") {
		t.Fatal("raw deny entry allowed")
	}
}

func TestRouterMirrorURL(t *testing.T) {
	resetRouterForTest(t)
	t.Setenv("WALSY_ROUTER_MIRROR_URL", "http://127.0.0.1:9/canary")
	routerReset()
	if got := routerMirrorURL(); got != "http://127.0.0.1:9/canary" {
		t.Fatalf("mirror = %q", got)
	}
	t.Setenv("WALSY_ROUTER_MIRROR_URL", "not-a-url")
	routerReset()
	if got := routerMirrorURL(); got != "" {
		t.Fatalf("invalid mirror accepted: %q", got)
	}
	t.Setenv("WALSY_ROUTER_MIRROR_URL", "")
	routerReset()
	if got := routerMirrorURL(); got != "" {
		t.Fatalf("disabled mirror = %q", got)
	}

	clearRouterEnv(t, "WALSY_ROUTER_MIRROR_URL")
	writeRouterConfig(t, os.Getenv("HOME"), "router_mirror_url=http://localhost:9/shadow\n")
	routerReset()
	if got := routerMirrorURL(); got != "http://localhost:9/shadow" {
		t.Fatalf("config mirror = %q", got)
	}
}

func TestRouterAuditRedaction(t *testing.T) {
	resetRouterForTest(t)
	secret := "sk-secret-abc123"
	routerAudit("decision", "tool", "read_file", "token", secret, "status", "allow", "dangling")
	path := filepath.Join(os.Getenv("HOME"), routerDir, routerAuditName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	if strings.Contains(body, secret) || strings.Contains(body, `"token"`) {
		t.Fatalf("audit leaked secret: %q", body)
	}
	for _, want := range []string{`"event":"decision"`, `"tool":"read_file"`, `"status":"allow"`, `"bucket":"odd_kv"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("audit missing %s: %q", want, body)
		}
	}
	var record map[string]string
	if err := json.Unmarshal(bytes.TrimSpace(data), &record); err != nil {
		t.Fatalf("audit not JSONL: %v", err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("audit mode = %v err = %v", st, err)
	}

	// A symlink swapped at the audit path must not receive the append.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(os.Getenv("HOME"), routerDir, "audit-target")
	if err := os.WriteFile(target, []byte("foreign"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	routerAudit("call", "tool", "read_file", "status", "OK")
	if raw, err := os.ReadFile(target); err != nil || string(raw) != "foreign" {
		t.Fatalf("audit followed symlink: %q err=%v", raw, err)
	}
}

// The env contract is the only way an operator sets the retry budget, and the
// fail-open rules are part of it: missing/malformed keeps the default, an
// explicit zero means zero.
func TestRouterBudgetSpendTable(t *testing.T) {
	cases := []struct {
		name   string
		budget string
		max    int
	}{
		{"missing uses default", "", routerDefaultBudget},
		{"malformed uses default", "lots", routerDefaultBudget},
		{"explicit zero", "0", 0},
		{"explicit two", "2", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetRouterForTest(t)
			t.Setenv("WALSY_ROUTER_RETRY_BUDGET", tc.budget)
			routerReset()
			for i := 0; i < tc.max; i++ {
				if _, max, spent := routerBudgetSpend(); !spent || max != tc.max {
					t.Fatalf("spend %d failed, max=%d want %d", i, max, tc.max)
				}
			}
			if _, max, spent := routerBudgetSpend(); spent || max != tc.max {
				t.Fatalf("budget not bounded at %d", tc.max)
			}
			if tc.max == 0 {
				return // an explicit zero budget refills to zero
			}
			routerBudgetReset()
			if _, _, spent := routerBudgetSpend(); !spent {
				t.Fatal("reset must refill the budget")
			}
		})
	}
}

// A loop of initialize frames may refill the budget only routerMaxRefills
// times; past that the budget stays spent, so the refill path is bounded.
func TestRouterBudgetRefillsAreBounded(t *testing.T) {
	routerReset()
	defer routerReset()
	spendAll := func() {
		for {
			if _, _, spent := routerBudgetSpend(); !spent {
				return
			}
		}
	}
	for i := 0; i < routerMaxRefills; i++ {
		routerBudgetReset()
		if _, _, spent := routerBudgetSpend(); !spent {
			t.Fatalf("refill %d must restore the budget", i)
		}
		spendAll()
	}
	routerBudgetReset()
	if _, _, spent := routerBudgetSpend(); spent {
		t.Fatal("refill past the cap must not restore the budget")
	}
}
