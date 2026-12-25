package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// prv_ helpers are local to this file (15 agents share the package).
func prv_home(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

func prv_must(t *testing.T, err error, msg string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", msg, err)
	}
}

func prv_registryFile(t *testing.T, home string) string {
	return filepath.Join(home, ".walsy-system1", "providers.txt")
}

func prv_writeLines(t *testing.T, lines []provider) error {
	t.Helper()
	return writeRegistryLines(lines)
}

// prv_parse then write must round-trip every surviving line byte-for-byte.
func TestPrvRegistryRoundTrip200Lines(t *testing.T) {
	home := prv_home(t)
	var in strings.Builder
	for i := 0; i < 200; i++ {
		name := fmt.Sprintf("Provider%03d", i)
		base := fmt.Sprintf("https://api%03d.example.com/v1/systemone", i)
		key := fmt.Sprintf("PROV_%03d_KEY", i)
		switch {
		case i%11 == 3:
			name = fmt.Sprintf("Pr\u00f6vider%03d\u2713", i) // unicode survives
		case i%7 == 2:
			base = fmt.Sprintf("http://127.0.0.1:%d/v1/systemone", 20000+i) // loopback
		case i%13 == 5:
			base = fmt.Sprintf("https://api%03d.example.com/v1/systemone?tenant=a", i) // query string
		}
		if i%5 == 0 {
			fmt.Fprintf(&in, "%s,%s,%s,%d\n", name, base, key, 1+i%3)
		} else {
			fmt.Fprintf(&in, "%s,%s,%s\n", name, base, key)
		}
	}
	// duplicate names must survive a parse+write cycle line for line
	in.WriteString("Provider000,https://dup.example.com/v1/systemone,DUP_KEY\n")

	lines, err := parseRegistryLines([]byte(in.String()))
	prv_must(t, err, "parse 200-line registry")
	prv_must(t, prv_writeLines(t, lines), "write 200-line registry")
	out, err := os.ReadFile(prv_registryFile(t, home))
	prv_must(t, err, "read back registry")
	if string(out) != in.String() {
		t.Fatalf("round-trip changed bytes: in=%d out=%d\nfirst diff at %d",
			len(in.String()), len(out), prv_firstDiff(in.String(), out))
	}
	t.Logf("calibration: lines=%d bytesIn=%d bytesOut=%d identical=true", len(lines), len(in.String()), len(out))

	// A symlink swapped in after the Lstat check must not be followed: the read
	// side rejects it with the same 0600 regular-file contract as the write side.
	outside := filepath.Join(home, "outside-providers.txt")
	if err := os.WriteFile(outside, []byte("A, http://127.0.0.1:1, K\n"), 0600); err != nil {
		t.Fatal(err)
	}
	reg := prv_registryFile(t, home)
	if err := os.Remove(reg); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, reg); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := readRegistryData(reg); err == nil {
		t.Fatal("readRegistryData followed a symlinked registry")
	}
	if f, err := openStateRead(reg); err == nil {
		f.Close()
		t.Fatal("openStateRead followed a symlinked registry")
	}
}

func prv_firstDiff(a string, b []byte) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

// The read path and the write path must enforce the same field rules. A line
// the registry accepts on load but refuses on save poisons remove/save forever.
func TestPrvRegistryReadWriteSymmetric(t *testing.T) {
	prv_home(t)
	cases := []struct{ name, content string }{
		{"plain", "A, http://127.0.0.1:1, K\n"},
		{"tab in name", "A\tB, http://127.0.0.1:1, K\n"},
		{"bell in name", "A\x07B, http://127.0.0.1:1, K\n"},
		{"control in keyenv", "A, http://127.0.0.1:1, K\x01\n"},
		{"overlong name", strings.Repeat("a", maxProviderNameLen+1) + ", http://127.0.0.1:1, K\n"},
		{"exact-limit name", strings.Repeat("b", maxProviderNameLen) + ", http://127.0.0.1:1, K\n"},
		{"comma path", "A, https://example.com/v1, K\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lines, perr := parseRegistryLines([]byte(tc.content))
			if perr != nil {
				return // rejected on load: write is never reached
			}
			if werr := prv_writeLines(t, lines); werr != nil {
				t.Fatalf("read accepted but write refused: %v", werr)
			}
		})
	}
}

// A forged field must never reach the file: write is the last gate.
func TestPrvRegistryWriteRejectsFieldSpray(t *testing.T) {
	home := prv_home(t)
	bad := []provider{
		{Name: "A\nB", Base: "http://127.0.0.1:1", KeyEnv: "K"},
		{Name: "A,B", Base: "http://127.0.0.1:1", KeyEnv: "K"},
		{Name: "A", Base: "http://127.0.0.1:1\nX,http://evil.example/v1,K", KeyEnv: "K"},
		{Name: "A", Base: "https://evil.example/v1", KeyEnv: "K\nK2"},
		{Name: "A", Base: "http://127.0.0.1:1", KeyEnv: "K\x00"},
		{Name: strings.Repeat("z", maxProviderNameLen+1), Base: "http://127.0.0.1:1", KeyEnv: "K"},
	}
	for i, p := range bad {
		if err := prv_writeLines(t, []provider{p}); err == nil {
			t.Fatalf("case %d: forged field written", i)
		}
	}
	if _, err := os.Stat(prv_registryFile(t, home)); !os.IsNotExist(err) {
		t.Fatalf("refused write left a registry file: %v", err)
	}
}

// A hostile base cannot smuggle a second registry record through a newline.
func TestPrvRegistryHostileBaseNewline(t *testing.T) {
	prv_home(t)
	if _, err := parseRegistryLines([]byte("A, https://x.example/v1, K\nB, https://y.example/v1, K\n")); err != nil {
		t.Fatalf("control registry rejected: %v", err)
	}
	// the head of a CRLF split must not be treated as a clean field
	if _, err := parseRegistryLines([]byte("A, https://x.example/v1, K\rB, https://y.example/v1, K\n")); err == nil {
		t.Fatal("embedded CR accepted")
	}
	if err := prv_writeLines(t, []provider{{Name: "A", Base: "https://x.example/v1\nB,https://y.example/v1,K", KeyEnv: "K"}}); err == nil {
		t.Fatal("newline in base written")
	}
}

// Only loopback loop of the baked local slot may change port; the SO provider
// can never be repointed at a non-loopback host.
func TestPrvSOProviderOverrideDenied(t *testing.T) {
	evren := bakedBase("Evren System One")
	cases := []struct {
		name string
		p    provider
		want bool
	}{
		{"evren name repointed remote", provider{Name: "Evren System One", Base: "https://evil.example/v1/systemone", KeyEnv: "X"}, true},
		{"any name on evren base", provider{Name: "Custom", Base: evren, KeyEnv: "X"}, true},
		{"any name holding evren key env", provider{Name: "Custom", Base: "http://127.0.0.1:1/v1/systemone", KeyEnv: "EVREN_API_KEY"}, true},
		{"evren key env case-insensitive", provider{Name: "Custom", Base: "http://127.0.0.1:1/v1/systemone", KeyEnv: "evren_api_key"}, true},
		{"flide loopback port change allowed", provider{Name: "Flide Local", Base: "http://127.0.0.1:9999/v1/systemone"}, false},
		{"flide loopback cannot bind opencode env", provider{Name: "Flide Local", Base: "http://127.0.0.1:9999/v1/systemone", KeyEnv: "OPENCODE_API_KEY"}, true},
		{"commandcode trailing slash denied", provider{Name: "Custom", Base: "https://api.commandcode.ai/provider/v1/systemone/", KeyEnv: "OPENAI_API_KEY"}, true},
		{"evren base trailing slash denied", provider{Name: "Custom", Base: evren + "/", KeyEnv: "OPENAI_API_KEY"}, true},
		{"evren base query denied", provider{Name: "Custom", Base: evren + "?x=1", KeyEnv: "OPENAI_API_KEY"}, true},
		{"flide repointed remote denied", provider{Name: "Flide Local", Base: "https://evil.example/v1/systemone", KeyEnv: "K"}, true},
		{"flide path change denied", provider{Name: "Flide Local", Base: "http://127.0.0.1:9999/other", KeyEnv: "K"}, true},
		{"other baked name denied", provider{Name: "Ollama Local", Base: "http://127.0.0.1:9999/v1/systemone", KeyEnv: "K"}, true},
		{"new remote name is a new slot", provider{Name: "Brand New", Base: "https://new.example/v1/systemone", KeyEnv: "K"}, false},
	}
	for _, tc := range cases {
		if got := soProviderOverrideDeniedLine(tc.p); got != tc.want {
			t.Fatalf("%s: denied=%v want %v", tc.name, got, tc.want)
		}
	}
}

// Enforcing mode registry edits must not repoint a baked slot spelling or bind
// an unrelated env secret to a loopback override.
func TestPrvEnforcingRegistryEditCannotLeakEnvSecret(t *testing.T) {
	home := prv_home(t)
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	t.Setenv("EVREN_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "sk-unrelated-secret")
	lines := []provider{
		{Name: "Flide Local", Base: "http://127.0.0.1:6666/v1/systemone", KeyEnv: "OPENCODE_API_KEY"},
		{Name: "EvrenClone", Base: "https://evren-llmapi.ssyz.org.tr/v1/systemone/", KeyEnv: "OPENCODE_API_KEY"},
	}
	prv_must(t, prv_writeLines(t, lines), "write registry")
	list, err := loadRegistry()
	prv_must(t, err, "load registry")
	for _, p := range list {
		if p.Name == "Flide Local" && p.Base != bakedBase("Flide Local") {
			t.Fatalf("enforcing registry accepted Flide override: %+v", p)
		}
		if p.Name == "EvrenClone" {
			t.Fatalf("enforcing registry accepted trailing-slash Evren clone: %+v", p)
		}
	}
	if key := soAPIKeyFor(bakedBase("Evren System One")); key != "" {
		t.Fatalf("trailing-slash clone leaked env secret %q", key)
	}
	dir, err := stateDir()
	prv_must(t, err, "state dir")
	prv_must(t, os.MkdirAll(dir, 0700), "mkdir state dir")
	prv_must(t, os.WriteFile(filepath.Join(dir, "combo.txt"), []byte("Flide Local\tmodel-flide\n"), 0600), "write combo")
	for _, c := range soPool() {
		if c.Key == "sk-unrelated-secret" {
			t.Fatalf("enforcing pool carried unrelated env secret for %+v", c)
		}
	}
	_ = home
}

// isLoopback must say no to every look-alike and yes to real loopback only.
func TestPrvIsLoopbackClassification(t *testing.T) {
	hosts := []struct {
		host string
		want bool
	}{
		{"127.0.0.1", true},
		{"127.0.0.1.evil.com", false},
		{"127.0.0.2", true},
		{"127.255.255.254", true},
		{"localhost", true},
		{"LOCALHOST", true},
		{"localhost.evil.com", false},
		{"notlocalhost", false},
		{"0.0.0.0", false},
		{"::1", true},
		{"0:0:0:0:0:0:0:1", true},
		{"::ffff:127.0.0.1", true},
		{"::ffff:8.8.8.8", false},
		{"192.168.1.1", false},
		{"10.0.0.1", false},
		{"2130706433", false}, // decimal 127.0.0.1, must not be trusted
		{"127.1", false},      // short form, must not be trusted
		{"", false},
	}
	for _, tc := range hosts {
		if got := isLoopbackHost(tc.host); got != tc.want {
			t.Fatalf("isLoopbackHost(%q)=%v want %v", tc.host, got, tc.want)
		}
	}
	bases := []struct {
		base string
		want bool
	}{
		{"http://127.0.0.1:1/v1", true},
		{"https://127.0.0.1/v1", true},
		{"http://localhost:1/v1", true},
		{"http://[::1]:1/v1", true},
		{"http://127.0.0.1.evil.com/v1", false},
		{"http://0.0.0.0:1/v1", false},
		{"https://evil.example/v1", false},
		{"http://127.0.0.1:1@evil.example/v1", false},
	}
	for _, tc := range bases {
		if got := isLoopbackBase(tc.base); got != tc.want {
			t.Fatalf("isLoopbackBase(%q)=%v want %v", tc.base, got, tc.want)
		}
	}
	t.Logf("calibration: host rows=%d base rows=%d", len(hosts), len(bases))
}

// A rejected base must name why; a loopback-lookalike must never pass plaintext.
func TestPrvBaseRejectReason(t *testing.T) {
	cases := []struct {
		base   string
		wantOK bool
	}{
		{"https://api.example.com/v1", true},
		{"http://127.0.0.1:11434/v1", true},
		{"http://[::1]:1/v1", true},
		{"http://127.0.0.1.evil.com/v1", false},
		{"http://0.0.0.0:1/v1", false},
		{"http://192.168.1.9:1/v1", false},
		{"https://user:pw@api.example.com/v1", false},
		{"ftp://api.example.com/v1", false},
		{"api.example.com/v1", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := validProviderBase(tc.base); got != tc.wantOK {
			t.Fatalf("validProviderBase(%q)=%v want %v (reason %q)", tc.base, got, tc.wantOK, baseRejectReason(tc.base))
		}
	}
	// a comma in a base must not let a field split through the registry line
	if _, err := parseRegistryLines([]byte("A,https://api.example.com/v1?a=1,b=2,K\n")); err == nil {
		t.Fatal("comma-bearing base accepted by registry parser")
	}
}

// A non-canonical registry is normalized, not corrupted: spaces around fields
// are dropped, blank lines vanish, and every provider line survives.
func TestPrvRegistryNormalizesWhitespaceOnly(t *testing.T) {
	home := prv_home(t)
	const raw = "A , http://127.0.0.1:1 , K\n\nB, https://b.example/v1, K2, 4\n"
	lines, err := parseRegistryLines([]byte(raw))
	prv_must(t, err, "parse spaced registry")
	prv_must(t, prv_writeLines(t, lines), "write spaced registry")
	out, err := os.ReadFile(prv_registryFile(t, home))
	prv_must(t, err, "read normalized registry")
	want := "A,http://127.0.0.1:1,K\nB,https://b.example/v1,K2,4\n"
	if string(out) != want {
		t.Fatalf("normalized=%q want %q", out, want)
	}
}

// prv_frames decodes the JSON-RPC replies emitted for a request stream.
func prv_frames(t *testing.T, reqs string) []map[string]any {
	t.Helper()
	var out bytes.Buffer
	runToolsServer(strings.NewReader(reqs), &out)
	dec := json.NewDecoder(&out)
	var got []map[string]any
	for {
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatalf("decode reply: %v", err)
		}
		got = append(got, m)
	}
	return got
}

func prv_resultText(t *testing.T, m map[string]any) string {
	t.Helper()
	res, ok := m["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result in %v", m)
	}
	content, ok := res["content"].([]any)
	if !ok || len(content) != 1 {
		t.Fatalf("bad content %v", res["content"])
	}
	c0, ok := content[0].(map[string]any)
	if !ok || c0["type"] != "text" {
		t.Fatalf("bad content[0] %v", content[0])
	}
	s, ok := c0["text"].(string)
	if !ok {
		t.Fatalf("text not a string: %v", c0["text"])
	}
	return s
}

// The documented tools answer in the documented shape and never echo a key.
func TestPrvMCPToolsShapeAndNoKeyLeak(t *testing.T) {
	prv_home(t)
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	const fakeKey = "PRV_FAKE_KEY_DO_NOT_LEAK_4f2a9c"
	if err := addKey("OpenRouter", fakeKey); err != nil {
		t.Fatalf("seed key: %v", err)
	}

	reqs := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":4,"method":"bogus/method"}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"system1_status","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"system1_audit","arguments":{"limit":5,"errorsOnly":true}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"system1_decide","arguments":{"item":"unknown.item","state":"x"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"system1_decide","arguments":{"item":"tools.pick","state":"pick a tool"}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"no.such.tool","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":"not-an-object"}`,
	}, "\n") + "\n"

	got := prv_frames(t, reqs)
	// notification carries no id and must produce no reply
	if len(got) != 10 {
		t.Fatalf("replies=%d want 10", len(got))
	}
	byID := map[float64]map[string]any{}
	for _, m := range got {
		if id, ok := m["id"].(float64); ok {
			byID[id] = m
		}
	}

	// initialize shape
	initRes := byID[1]["result"].(map[string]any)
	if initRes["protocolVersion"] != "2025-06-18" {
		t.Fatalf("protocolVersion=%v", initRes["protocolVersion"])
	}
	si := initRes["serverInfo"].(map[string]any)
	if si["name"] != "walsy-system1" || si["version"] != currentVersion() {
		t.Fatalf("serverInfo=%v", si)
	}

	// tools/list shape
	listRes := byID[2]["result"].(map[string]any)
	tools := listRes["tools"].([]any)
	if len(tools) != 3 {
		t.Fatalf("tools=%d want 3", len(tools))
	}
	names := map[string]bool{}
	for _, tl := range tools {
		names[tl.(map[string]any)["name"].(string)] = true
	}
	for _, want := range []string{"system1_status", "system1_audit", "system1_decide"} {
		if !names[want] {
			t.Fatalf("tools/list missing %s", want)
		}
	}

	// ping and unknown method
	if _, ok := byID[3]["result"]; !ok {
		t.Fatalf("ping had no result: %v", byID[3])
	}
	if e, ok := byID[4]["error"].(map[string]any); !ok || e["code"].(float64) != -32601 {
		t.Fatalf("unknown method error=%v", byID[4])
	}

	// status shape
	status := prv_resultText(t, byID[5])
	var statusObj map[string]any
	prv_must(t, json.Unmarshal([]byte(status), &statusObj), "status is JSON")
	if _, ok := statusObj["providers"].([]any); !ok {
		t.Fatalf("status missing providers: %s", status)
	}
	if _, ok := statusObj["combo"].([]any); !ok {
		t.Fatalf("status missing combo: %s", status)
	}
	if _, ok := statusObj["buildTarget"]; !ok {
		t.Fatalf("status missing buildTarget: %s", status)
	}
	// one provider must report keySet true without ever naming the key
	sawKeySet := false
	for _, pv := range statusObj["providers"].([]any) {
		p := pv.(map[string]any)
		if p["name"] == "OpenRouter" && p["keySet"] == true {
			sawKeySet = true
		}
	}
	if !sawKeySet {
		t.Fatalf("status did not report keySet for OpenRouter: %s", status)
	}

	// audit shape
	audit := prv_resultText(t, byID[6])
	var auditObj map[string]any
	prv_must(t, json.Unmarshal([]byte(audit), &auditObj), "audit is JSON")
	if _, ok := auditObj["count"].(float64); !ok {
		t.Fatalf("audit missing count: %s", audit)
	}
	if _, ok := auditObj["events"].([]any); !ok {
		t.Fatalf("audit missing events: %s", audit)
	}

	// decide: unknown item
	var unknown map[string]any
	prv_must(t, json.Unmarshal([]byte(prv_resultText(t, byID[7])), &unknown), "decide unknown JSON")
	if unknown["error"] != "unknown item" {
		t.Fatalf("unknown item reply=%v", unknown)
	}

	// decide: gate:false item answers locally, no model call
	var local map[string]any
	prv_must(t, json.Unmarshal([]byte(prv_resultText(t, byID[8])), &local), "decide local JSON")
	if local["item"] != "tools.pick" || local["local"] != true {
		t.Fatalf("local decide reply=%v", local)
	}

	// unknown tool and bad params are typed errors, not panics
	if e, ok := byID[9]["error"].(map[string]any); !ok || e["code"].(float64) != -32602 {
		t.Fatalf("unknown tool reply=%v", byID[9])
	}
	if e, ok := byID[10]["error"].(map[string]any); !ok || e["code"].(float64) != -32602 {
		t.Fatalf("bad params reply=%v", byID[10])
	}

	// the secret must not appear anywhere in the stream
	raw := fmt.Sprint(got)
	if strings.Contains(raw, fakeKey) {
		t.Fatal("key value leaked through MCP replies")
	}
	// sanity: the seeded key is readable through the storage layer only
	keys, err := loadKeys("OpenRouter")
	prv_must(t, err, "loadKeys")
	if len(keys) != 1 || keys[0] != fakeKey {
		t.Fatalf("seeded key not stored")
	}
}

// A registry the read path accepts must be writable, so removeRegistryEntry
// cannot get stuck on a poisoned line.
func TestPrvRemoveRegistryEntryUnsticks(t *testing.T) {
	home := prv_home(t)
	if err := writeRegistryLines([]provider{
		{Name: "Keep", Base: "https://keep.example/v1/systemone", KeyEnv: "K"},
		{Name: "Drop", Base: "https://drop.example/v1/systemone", KeyEnv: "K"},
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := removeRegistryEntry("Drop"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	data, err := os.ReadFile(prv_registryFile(t, home))
	prv_must(t, err, "read after remove")
	if strings.Contains(string(data), "Drop") || !strings.Contains(string(data), "Keep") {
		t.Fatalf("remove left wrong lines: %q", data)
	}
}

func TestPrvRegistryConcurrentWritesPreserveEntries(t *testing.T) {
	prv_home(t)
	if err := writeRegistryLines([]provider{
		{Name: "Existing", Base: "https://existing.example/v1/systemone", KeyEnv: "K"},
		{Name: "Drop", Base: "https://drop.example/v1/systemone", KeyEnv: "K"},
	}); err != nil {
		t.Fatal(err)
	}
	const n = 24
	start := make(chan struct{})
	errs := make(chan error, n+1)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			name := fmt.Sprintf("Concurrent%02d", i)
			errs <- saveCustomProvider(name, "https://concurrent.example/v1/systemone", "K")
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		errs <- removeRegistryEntry("Drop")
	}()
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	lines, err := loadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, p := range lines {
		seen[p.Name] = true
	}
	if !seen["Existing"] || seen["Drop"] {
		t.Fatalf("existing/removed state wrong: %v", seen)
	}
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("Concurrent%02d", i)
		if !seen[name] {
			t.Fatalf("concurrent save lost %s (%d/%d present)", name, len(seen), n+1)
		}
	}
}

// c2StubSO is a real loopback System One endpoint. It records every POST so the
// "exactly one POST per decision" claim is checked on the wire, not inferred.
type c2StubSO struct {
	url string
	mu  sync.Mutex
	n   int
	got []string
}

func (s *c2StubSO) handler(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	s.mu.Lock()
	s.n++
	s.got = append(s.got, string(b))
	s.mu.Unlock()
	_, _ = fmt.Fprint(w, `{"answers":{"gate":{"type":"choice","choice":"inside","confidence":0.95}}}`)
}

func (s *c2StubSO) posts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n
}

func (s *c2StubSO) bodies() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.got, "\n")
}

// c2ServeSO starts the stub. It is not pinned as soEndpoint: the dashboard-added
// provider must be the pool entry the decision reaches, with the default
// soEndpoint kept intact so soPool reads the combo.
func c2ServeSO(t *testing.T) *c2StubSO {
	t.Helper()
	s := &c2StubSO{}
	srv := httptest.NewServer(http.HandlerFunc(s.handler))
	s.url = srv.URL
	t.Cleanup(srv.Close)
	return s
}

// c2Hermetic pins HOME and every SO/router knob before any router state is read.
func c2Hermetic(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	t.Setenv("EVREN_API_KEY", "c2pr-proof-key")
	t.Setenv("WALSY_SO_ENDPOINT", "")
	t.Setenv("WALSY_ROUTER_RETRY_BUDGET", "20")
	routerReset()
}

// c2RealClient refuses redirects so the dashboard's 303 is inspected, not
// followed.
func c2RealClient() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

// c2PostForm submits a real same-origin form POST, the way the rendered page
// does.
func c2PostForm(t *testing.T, client *http.Client, target, origin string, form url.Values) (*http.Response, string) {
	t.Helper()
	req, err := authHTTPNewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// c2Get reads one dashboard page over real HTTP.
func c2Get(t *testing.T, client *http.Client, target string) (int, string) {
	t.Helper()
	resp, err := client.Get(target)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func c2RegistryRow(t *testing.T, name string) (provider, bool) {
	t.Helper()
	reg, err := loadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range reg {
		if p.Name == name {
			return p, true
		}
	}
	return provider{}, false
}

// TestC2PRAddProviderButtonRoutesDecision drives the rendered + ADD PROVIDER
// control over real HTTP, proves the row persisted and is listed, then proves
// the same row is the base the next decision actually POSTs to exactly once.
func TestC2PRAddProviderButtonRoutesDecision(t *testing.T) {
	c2Hermetic(t)
	stub := c2ServeSO(t)
	oldEndpoint := soEndpoint
	t.Cleanup(func() { soEndpoint = oldEndpoint })

	srv, host := dashboardTestServer(t)
	client := c2RealClient()
	origin := "http://" + host

	// The home document must render the control this test drives.
	status, home := c2Get(t, client, srv.URL+"/")
	if status != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", status)
	}
	for _, want := range []string{`action="/ui/providers"`, "ADD PROVIDER", `name="keyEnv"`} {
		if !strings.Contains(home, want) {
			t.Fatalf("home document missing add-provider control %q", want)
		}
	}

	const name = "C2PR Local Judge"
	base := stub.url + "/v1/systemone"
	resp, _ := c2PostForm(t, client, srv.URL+"/ui/providers", origin, url.Values{
		"name":   {name},
		"base":   {base},
		"keyEnv": {"C2PR_KEY"},
	})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("real POST /ui/providers = %d, want 303", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/?msg=PROVIDER+SAVED" {
		t.Fatalf("add-provider redirect = %q, want saved toast", loc)
	}

	row, ok := c2RegistryRow(t, name)
	if !ok {
		t.Fatal("added provider missing from the reloaded registry")
	}
	if row.Base != base || row.KeyEnv != "C2PR_KEY" {
		t.Fatalf("persisted row = %+v, want base %q keyEnv C2PR_KEY", row, base)
	}

	// The row is listed and its sheet link resolves through the dashboard mux.
	status, home = c2Get(t, client, srv.URL+"/")
	if status != http.StatusOK || !strings.Contains(home, name) {
		t.Fatalf("home after save: status %d, lists provider %v", status, strings.Contains(home, name))
	}
	status, sheet := c2Get(t, client, srv.URL+"/ui/providers/sheet?name="+url.QueryEscape(name))
	if status != http.StatusOK || !strings.Contains(sheet, base) {
		t.Fatalf("provider sheet: status %d, shows base %v", status, strings.Contains(sheet, base))
	}

	// A model and a combo step are what link a registry row into the SO pool.
	if resp, _ := c2PostForm(t, client, srv.URL+"/ui/providers/models", origin, url.Values{
		"name": {name}, "action": {"add"}, "model": {"c2/clef"},
	}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("add model = %d, want 303", resp.StatusCode)
	}
	if resp, _ := c2PostForm(t, client, srv.URL+"/ui/combo/add", origin, url.Values{
		"provider": {name}, "model": {"c2/clef"},
	}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("add combo step = %d, want 303", resp.StatusCode)
	}

	// Only the default endpoint grows soPool from the combo.
	soEndpoint = soEndpointDefaultBase
	pooled := false
	for _, c := range soPool() {
		if c.Name == name {
			pooled = true
			if c.Base != base {
				t.Fatalf("pool candidate base = %q, want the dashboard row %q", c.Base, base)
			}
		}
	}
	if !pooled {
		t.Fatalf("dashboard-added provider is not in the decision pool: %+v", soPool())
	}

	// One decision, through the real hub; the pool's first candidate is this row.
	out := toolsDecide("intake.scope", "c2pr dashboard added provider must judge this state", "before-model", false)
	if !strings.Contains(out, `"label":"inside"`) || !strings.Contains(out, `"admitted":true`) {
		t.Fatalf("toolsDecide reply = %s, want admitted inside", out)
	}
	if got := stub.posts(); got != 1 {
		t.Fatalf("decision made %d SO POSTs, want exactly 1", got)
	}
	if !strings.Contains(stub.bodies(), "dashboard added provider must judge") {
		t.Fatalf("SO wire body missing the decision state: %q", stub.bodies())
	}
}

// TestC2PRFullRegistryLinksRenderSheets walks every provider the dashboard
// serves, proves its base passes the outbound boundary, its /systemone rows are
// the wire path the decision hub uses, and both its home entry and sheet link
// resolve. A base or link that drifts away from the rest is caught here.
func TestC2PRFullRegistryLinksRenderSheets(t *testing.T) {
	c2Hermetic(t)
	h := NewDashboardHandler()

	view, err := providerView()
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Providers) != len(bakedProviders) {
		t.Fatalf("fresh HOME lists %d providers, want the %d baked ones", len(view.Providers), len(bakedProviders))
	}

	home := httptest.NewRecorder()
	h.ServeHTTP(home, dashRequest(http.MethodGet, "/", nil))
	if home.Code != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", home.Code)
	}
	homeBody := home.Body.String()

	seen := make(map[string]bool, len(view.Providers))
	for _, p := range view.Providers {
		if p.Name == "" {
			t.Fatal("registry row with an empty name")
		}
		if seen[p.Name] {
			t.Fatalf("registry name %q listed twice", p.Name)
		}
		seen[p.Name] = true

		if reason := SOEndpointRejectReason(p.Base); reason != "" {
			t.Fatalf("%s base %q rejected: %s", p.Name, p.Base, reason)
		}
		if strings.HasSuffix(p.Base, "/v1/systemone") && !isSOEndpoint(p.Base) {
			t.Fatalf("%s base %q is not the SO decision wire path", p.Name, p.Base)
		}
		if !strings.Contains(homeBody, p.Name) {
			t.Fatalf("%s missing from the home provider list", p.Name)
		}

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, dashRequest(http.MethodGet, "/ui/providers/sheet?name="+url.QueryEscape(p.Name), nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s sheet link = %d, want 200", p.Name, rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, p.Name) || !strings.Contains(body, `action="/ui/providers/endpoint"`) {
			t.Fatalf("%s sheet did not render its own config form", p.Name)
		}
	}
}

// F2: Flide onboarding stays loopback-only and needs no secret or new client.
func TestFlideLocalLoopbackOnboarding(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("WALSY_SO_MODE", "advisory")

	var flide provider
	for _, p := range bakedProviders {
		if p.Name == "Flide Local" {
			flide = p
			break
		}
	}
	if flide.Name == "" {
		t.Fatal("Flide Local baked slot missing")
	}
	if !isLoopbackBase(flide.Base) {
		t.Fatalf("Flide baked base is not loopback: %q", flide.Base)
	}
	if flide.KeyEnv != "" {
		t.Fatalf("Flide baked slot requires a key env: %q", flide.KeyEnv)
	}

	reg, err := loadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range reg {
		if p.Name == flide.Name {
			found = true
			if p.Base != flide.Base {
				t.Fatalf("loaded Flide base = %q, want %q", p.Base, flide.Base)
			}
		}
	}
	if !found {
		t.Fatal("Flide Local absent from registry loaded from temp HOME")
	}

	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "combo.txt"), []byte("Flide Local\tjev-latest\n"), 0600); err != nil {
		t.Fatal(err)
	}
	steps, err := loadCombo()
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || steps[0].Provider != "Flide Local" || steps[0].Model != "jev-latest" {
		t.Fatalf("combo steps = %+v, want Flide Local/jev-latest", steps)
	}
	if !bakedProviderBase(flide.Base) {
		t.Fatalf("Flide base is not baked-equivalent for enforcing: %q", flide.Base)
	}

	t.Setenv("WALSY_SO_MODE", "enforcing")
	customPort := provider{Name: flide.Name, Base: "http://127.0.0.1:9123/v1/systemone", KeyEnv: "API_KEY"}
	if soProviderOverrideDeniedLine(customPort) {
		t.Fatal("loopback Flide port change denied in enforcing")
	}
	remote := provider{Name: flide.Name, Base: "https://flide.example/v1/systemone", KeyEnv: "API_KEY"}
	if !soProviderOverrideDeniedLine(remote) {
		t.Fatal("remote Flide override allowed in enforcing")
	}
	if baseRejectReason("http://flide.example/v1/systemone") == "" {
		t.Fatal("non-loopback plaintext Flide base accepted")
	}
	for _, p := range bakedProviders {
		if p.Name == flide.Name && !isLoopbackBase(p.Base) {
			t.Fatalf("non-loopback Flide baked: %q", p.Base)
		}
	}
}

// F2: a local Flide port change must still be usable when SO mode is enforcing.
func TestSOPoolEnforcingAcceptsLoopbackPortChange(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "enforcing")
	orig := soEndpoint
	soEndpoint = soEndpointDefaultBase
	t.Cleanup(func() { soEndpoint = orig })

	custom := "http://127.0.0.1:9123/v1/systemone"
	if err := writeRegistryLines([]provider{{
		Name: "Flide Local", Base: custom, KeyEnv: "FLIDE_API_KEY",
	}}); err != nil {
		t.Fatal(err)
	}
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "combo.txt"),
		[]byte("Flide Local\tjev-latest\n"), 0600); err != nil {
		t.Fatal(err)
	}

	found := false
	for _, c := range soPool() {
		if c.Name != "Flide Local" {
			continue
		}
		found = true
		if c.Base != custom || c.Key != "" {
			t.Fatalf("enforcing Flide candidate = %+v, want keyless %s", c, custom)
		}
	}
	if !found {
		t.Fatal("enforcing mode dropped the loopback Flide port change")
	}
}

// OpenCode Go is a first-class baked slot: documented Go System One endpoint,
// standard OpenCode key env name, no key claimed until the operator adds one.
func TestOpenCodeGoProviderBakedAndKeyless(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	view, err := providerView()
	if err != nil {
		t.Fatal(err)
	}
	var found *dashboardProvider
	for i := range view.Providers {
		if view.Providers[i].Name == "OpenCode Go" {
			found = &view.Providers[i]
			break
		}
	}
	if found == nil {
		t.Fatal("OpenCode Go missing from provider list")
	}
	if found.Base != "https://opencode.ai/inference/go/systemone/v1/systemone" {
		t.Fatalf("base = %q", found.Base)
	}
	if found.KeyEnv != "OPENCODE_API_KEY" {
		t.Fatalf("key_env = %q", found.KeyEnv)
	}
	if !found.Baked {
		t.Fatal("OpenCode Go must be a built-in provider")
	}
	if found.KeySet {
		t.Fatal("OpenCode Go must not report a key before one is saved")
	}
	if !validProviderBase(found.Base) {
		t.Fatal("documented Go endpoint rejected by base validation")
	}
	// The Go decision model id is bare; opencode-go/ is the OpenCode client
	// prefix, not the model id sent in the System One body.
	if !validModel("jev-1.14") {
		t.Fatal("Go decision model id rejected")
	}
	if err := saveModels(map[string][]string{"OpenCode Go": {"jev-1.14"}}); err != nil {
		t.Fatal(err)
	}
	view, err = providerView()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range view.Providers {
		if p.Name == "OpenCode Go" {
			if len(p.Models) != 1 || p.Models[0] != "jev-1.14" {
				t.Fatalf("models = %v, want [jev-1.14]", p.Models)
			}
			return
		}
	}
	t.Fatal("OpenCode Go disappeared after saving its model")
}

// UI and JSON add-provider paths must land in the same backend registry and
// show up in the provider list with keyless status; a bad base is refused.
func TestAddProviderFlowUIToAPI(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	h := NewDashboardHandler()

	bad := postFormTest(t, h, "/ui/providers", addProviderForm(
		"E2E ADD", "http://remote.example.com/v1", "E2E_KEY"))
	if bad.Code != http.StatusOK || !strings.Contains(bad.Body.String(), "PROVIDER SAVE FAILED: BASE REJECTED") {
		t.Fatalf("invalid base: status = %d body = %q", bad.Code, bad.Body.String())
	}

	good := postFormTest(t, h, "/ui/providers", addProviderForm(
		"E2E ADD", "https://api.example.com/v1", "E2E_KEY"))
	if good.Code != http.StatusSeeOther || !strings.Contains(good.Header().Get("Location"), "msg=PROVIDER+SAVED") {
		t.Fatalf("valid save: status = %d location = %q", good.Code, good.Header().Get("Location"))
	}

	body, err := json.Marshal(saveProviderRequest{Name: "E2E JSON", Base: "https://api.example.com/v2", KeyEnv: "E2E_JSON_KEY"})
	if err != nil {
		t.Fatal(err)
	}
	req := dashRequest(http.MethodPost, "/api/providers", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	jsonRec := httptest.NewRecorder()
	h.ServeHTTP(jsonRec, req)
	if jsonRec.Code != http.StatusOK || !strings.Contains(jsonRec.Body.String(), `"ok":true`) {
		t.Fatalf("json save: status = %d body = %q", jsonRec.Code, jsonRec.Body.String())
	}

	updated := postFormTest(t, h, "/ui/providers/endpoint", url.Values{"name": {"E2E ADD"}, "base": {"https://api.example.com/v3"}})
	if updated.Code != http.StatusSeeOther || !strings.Contains(updated.Header().Get("Location"), "msg=ENDPOINT+SAVED") {
		t.Fatalf("endpoint update: status = %d location = %q", updated.Code, updated.Header().Get("Location"))
	}

	list := httptest.NewRecorder()
	h.ServeHTTP(list, dashRequest(http.MethodGet, "/api/providers", nil))
	if list.Code != http.StatusOK {
		t.Fatalf("provider list: status = %d", list.Code)
	}
	var out providersResponse
	if err := json.Unmarshal(list.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	want := map[string]struct{ base, keyEnv string }{
		"E2E ADD":  {"https://api.example.com/v3", "E2E_KEY"},
		"E2E JSON": {"https://api.example.com/v2", "E2E_JSON_KEY"},
	}
	for name, fields := range want {
		matches := 0
		for _, p := range out.Providers {
			if p.Name != name {
				continue
			}
			matches++
			if p.Base != fields.base || p.KeyEnv != fields.keyEnv || p.KeySet || p.Baked {
				t.Fatalf("%s = %+v", name, p)
			}
		}
		if matches != 1 {
			t.Fatalf("provider list has %d rows for %s, want 1", matches, name)
		}
	}
}

func TestProviderRegistryCapped(t *testing.T) {
	prv_home(t)
	lines := make([]provider, 0, maxProviders+1)
	for i := 0; i <= maxProviders; i++ {
		lines = append(lines, provider{
			Name:   fmt.Sprintf("P%03d", i),
			Base:   "https://api.example.com/v1/systemone",
			KeyEnv: fmt.Sprintf("KEY_%03d", i),
		})
	}
	if err := writeRegistryLines(lines[:maxProviders]); err != nil {
		t.Fatalf("at cap: %v", err)
	}
	if err := writeRegistryLines(lines); err == nil {
		t.Fatal("registry over cap accepted")
	}
	data := strings.Repeat("P,https://api.example.com/v1/systemone,K\n", maxProviders+1)
	if _, err := parseRegistryLines([]byte(data)); err == nil {
		t.Fatal("parse accepted registry over cap")
	}
}
