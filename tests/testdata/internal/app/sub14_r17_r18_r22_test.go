package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// R17-1: a typo in the policy key must be an error, not a silent allow-all.
func TestLoadRouterPolicyRejectsUnknownKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, []byte(`{"version":2,"mcp_server":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRouterPolicy(path); err == nil {
		t.Fatal("unknown policy key accepted")
	}
}

// R17-1: an explicitly empty MCP map denies, while an absent map keeps V1.
func TestEmptyMCPMapDeniesInsteadOfAllowing(t *testing.T) {
	p := DefaultRouterPolicy()
	p.MCPServers = map[string]MCPPolicy{}
	if err := ValidateRouterPolicy(p); err == nil {
		t.Fatal("empty mcp_servers accepted")
	}
	if ok, _ := p.MCPAllowed("github", "read_file"); ok {
		t.Fatal("empty mcp_servers allowed every tool")
	}
	if ok, _ := DefaultRouterPolicy().MCPAllowed("github", "read_file"); !ok {
		t.Fatal("absent mcp_servers must keep V1 allow")
	}
}

// R17-2: the live policy reader follows the state-file trust boundary.
func TestLiveRouterPolicyRejectsSymlinkAndWideMode(t *testing.T) {
	defer InvalidateLiveRouterPolicy()
	dir := t.TempDir()
	raw, err := json.Marshal(func() RouterPolicy {
		p := DefaultRouterPolicy()
		p.MCPServers = map[string]MCPPolicy{"github": {AllowedTools: []string{"read_file"}}}
		return p
	}())
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "target.json")
	if err := os.WriteFile(target, raw, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WALSY_ROUTER_POLICY", link)
	InvalidateLiveRouterPolicy()
	if got := LiveRouterPolicy(); len(got.MCPServers) != 0 {
		t.Fatal("symlinked policy was followed")
	}
	wide := filepath.Join(dir, "wide.json")
	if err := os.WriteFile(wide, raw, 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WALSY_ROUTER_POLICY", wide)
	InvalidateLiveRouterPolicy()
	if got := LiveRouterPolicy(); len(got.MCPServers) != 0 {
		t.Fatal("0644 policy was accepted")
	}
	good := filepath.Join(dir, "good.json")
	if err := os.WriteFile(good, raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WALSY_ROUTER_POLICY", good)
	if got := LiveRouterPolicy(); len(got.MCPServers) != 1 {
		t.Fatal("0600 policy was not loaded")
	}
}

// R17-3: an empty env value must not shadow the config file.
func TestEmptyEnvDoesNotShadowConfigFile(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, routerDir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.txt"), []byte("router_token_budget=1234\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("WALSY_ROUTER_TOKEN_BUDGET", "")
	if got := routerIntConfig("token_budget", 0, 0, 1<<30); got != 1234 {
		t.Fatalf("token budget = %d, want 1234 from config.txt", got)
	}
}

// R17-6: NaN, Inf and negative settings fall back to the defaults.
func TestAdmitRateRejectsNonFiniteValues(t *testing.T) {
	for _, raw := range []string{"nan", "NaN", "+Inf", "-Inf", "-0.5", "2"} {
		if got := admitRateFloat(raw, 0.8, 0, 1); got != 0.8 {
			t.Fatalf("admit_baseline %q = %v, want 0.8", raw, got)
		}
	}
	if got := admitRateFloat("0.7", 0.8, 0, 1); got != 0.7 {
		t.Fatalf("decent baseline = %v, want 0.7", got)
	}
	if got := admitRateFloat("nan", 0.1, 0, 1); got != 0.1 {
		t.Fatalf("tolerance nan = %v, want 0.1", got)
	}
	if !admitRateDrifted(0, 100, 0.8, 0.1) {
		t.Fatal("zero admits against the default baseline must alarm")
	}
	if admitRateDrifted(80, 100, 0.8, 0.1) {
		t.Fatal("on-baseline window must not alarm")
	}
}

// R18-1: a blocked rotation target must not erase the existing audit log.
func TestAuditRotationFailureKeepsLog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.jsonl")
	old := bytes.Repeat([]byte("x"), routerAuditMaxBytes+1)
	if err := os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".1", 0700); err != nil {
		t.Fatal(err)
	}
	if err := appendAuditLine(path, []byte("new row\n")); err == nil {
		t.Fatal("blocked rotation reported success")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(old) {
		t.Fatalf("audit log shrank from %d to %d bytes", len(old), len(got))
	}
}

// R22-2: server identity never comes from the client tool name or arguments.
func TestMCPCallTargetIgnoresClientServerFields(t *testing.T) {
	cases := map[string]string{
		`{"name":"db:query"}`:                                     "db:query",
		`{"name":"github/read_file"}`:                             "github/read_file",
		`{"name":"read_file","arguments":{"server":"prod-db"}}`:   "read_file",
		`{"name":"read_file","arguments":{"mcp_server":"other"}}`: "read_file",
	}
	for params, wantTool := range cases {
		server, tool, ok := mcpCallTarget(json.RawMessage(params))
		if !ok || server != "" || tool != wantTool {
			t.Fatalf("mcpCallTarget(%s) = %q, %q, %v", params, server, tool, ok)
		}
	}
}
