package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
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
		{"flide loopback port change allowed", provider{Name: "Flide Local", Base: "http://127.0.0.1:9999/v1/systemone", KeyEnv: "K"}, false},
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
