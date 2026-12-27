package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmptyRolloutModeIsOff(t *testing.T) {
	p := DefaultRouterPolicy()
	p.Rollout.Mode = ""
	if SelectRollout(p.Rollout, "req") {
		t.Fatal("empty rollout mode selected")
	}
	if ValidateRouterPolicy(p) == nil {
		t.Fatal("empty rollout mode validated")
	}
	var legacy RouterPolicy
	if err := json.Unmarshal([]byte(`{"version":2}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Rollout.Mode != "percent" || legacy.Rollout.Percent != 100 {
		t.Fatalf("legacy rollout = %+v, want percent/100", legacy.Rollout)
	}
}

func TestBareMCPToolNameEnforcesAllowlist(t *testing.T) {
	p := DefaultRouterPolicy()
	p.MCPServers = map[string]MCPPolicy{"github": {AllowedTools: []string{"read_file"}}}
	server, tool, ok := mcpCallTarget(json.RawMessage(`{"name":"delete_repo"}`))
	if server != "" || tool != "delete_repo" || !ok {
		t.Fatalf("mcpCallTarget = %q %q %v", server, tool, ok)
	}
	if allowed, _ := p.MCPAllowed("", "delete_repo"); allowed {
		t.Fatal("bare delete_repo allowed")
	}
	if allowed, _ := p.MCPAllowed("", "read_file"); !allowed {
		t.Fatal("bare read_file denied")
	}
}

func TestR10ProviderBreakerKeyedByProvider(t *testing.T) {
	resetRouterForTest(t)
	for i := 0; i < 40; i++ {
		routerRecord(providerBreakerKey("alpha", "m"), false)
	}
	items := []Candidate{
		{ID: "beta", Kind: CandidateModel, Provider: "beta", Model: "m"},
		{ID: "alpha", Kind: CandidateModel, Provider: "alpha", Model: "m"},
	}
	kept, _ := FilterHealthy(items)
	hasBeta := false
	for _, c := range kept {
		if c.ID == "beta" {
			hasBeta = true
		}
		if c.ID == "alpha" {
			t.Fatal("alpha candidate kept after breaker opened")
		}
	}
	if !hasBeta {
		t.Fatal("beta candidate dropped by alpha breaker")
	}
	if providerBreakerKey("alpha", "m") == providerBreakerKey("beta", "m") {
		t.Fatal("provider breaker keys collide")
	}
}

func TestLoadRouterPolicyRejectsUnknownFields(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if _, err := LoadRouterPolicy(write("bad.json", `{"version":2,"mcp_server":{}}`)); err == nil {
		t.Fatal("unknown field accepted")
	}
	if _, err := LoadRouterPolicy(write("good.json", `{"version":2}`)); err != nil {
		t.Fatalf("minimal policy rejected: %v", err)
	}
}

func TestMCPCandidateIdentityUsesConfiguredServer(t *testing.T) {
	resetRouterForTest(t)
	p := DefaultRouterPolicy()
	p.MCPServers = map[string]MCPPolicy{"github": {AllowedTools: []string{"read_file"}}}
	writeMCPPolicy(t, p)
	set := setForEnvelope(stateEnvelope{Item: "gh-alias/read_file"})
	for _, c := range set.Items {
		if c.Kind == CandidateMCP {
			if !strings.Contains(c.ID, "github") || strings.Contains(c.ID, "gh-alias") {
				t.Fatalf("candidate ID = %q, want configured server github only", c.ID)
			}
			return
		}
	}
	t.Fatalf("no MCP candidate built: %+v", set.Items)
}
