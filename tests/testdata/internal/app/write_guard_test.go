package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// audCFrame builds a real MCP tools/call frame; id nil means a notification.
func audCFrame(t *testing.T, id any, tool, args string) []byte {
	t.Helper()
	f := map[string]any{
		"jsonrpc": "2.0",
		"method":  "tools/call",
		"params":  map[string]any{"name": tool, "arguments": json.RawMessage(args)},
	}
	if id != nil {
		f["id"] = id
	}
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// audCRead primes a path through the gate and confirms a successful upstream
// read response, since a pending read licenses nothing until the reply lands.
func audCRead(t *testing.T, d *decisionBridge, id any, args string) {
	t.Helper()
	if out, blocked := d.enforcingGate(audCFrame(t, id, "read_file", args)); blocked {
		t.Fatalf("priming read blocked: %s", out)
	}
	resp, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"result": map[string]any{"content": []any{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	d.guard.resolveRead(responseIDKey(resp), resp)
}

// audCEnv gives one case a clean HOME, an offline SO stub and a reset router,
// so the guard verdict is the only thing that can block the frame.
func audCEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("WALSY_SO_ENDPOINT", "")
	t.Setenv("WALSY_ROUTER_RETRY_BUDGET", "64")
	t.Setenv("WALSY_ROUTER_BREAKER_THRESHOLD", "32")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`))
	}))
	oldEndpoint, oldClient := soEndpoint, soClient
	soEndpoint, soClient = srv.URL, srv.Client()
	t.Cleanup(func() {
		soEndpoint, soClient = oldEndpoint, oldClient
		srv.Close()
	})
	routerReset()
	writeRouterConfig(t, home, "")
	return home
}

func audCAudit(t *testing.T, home string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, routerDir, routerAuditName))
	if err != nil {
		t.Fatalf("audit log: %v", err)
	}
	return string(b)
}

// The write guard is a refusal the caller sees on the wire, so every case goes
// through the real enforcing gate of a bridge and checks the -32001 body, the
// silent notification path and the reason code in audit.jsonl.
type audCCase struct {
	name      string
	send      func(t *testing.T, d *decisionBridge) ([]byte, bool)
	wantBlock bool
	wantWire  []string
	wantNone  bool
	audit     []string
}

func TestAudCWriteGuardOnTheWire(t *testing.T) {
	const base = "/tmp/audc"
	cases := []audCCase{
		{
			name: "unread write refused",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				return d.enforcingGate(audCFrame(t, 1, "write_file",
					`{"path":"`+base+`/unread.txt","content":"x"}`))
			},
			wantBlock: true,
			wantWire: []string{`"code":-32001`,
				"blocked: write to a path this session never touched: " + base + "/unread.txt"},
			audit: []string{`"event":"writeguard"`, `"reason":"redacted"`},
		},
		{
			name: "read licenses same write",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				audCRead(t, d, 1, `{"path":"`+base+`/same.txt"}`)
				return d.enforcingGate(audCFrame(t, 2, "write_file",
					`{"path":"`+base+`/same.txt","content":"y"}`))
			},
			wantBlock: false,
			audit:     []string{`"event":"gate"`},
		},
		{
			name: "pending read does not license racing write",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				if out, blocked := d.enforcingGate(audCFrame(t, 1, "read_file",
					`{"path":"`+base+`/race.txt"}`)); blocked {
					t.Fatalf("read blocked: %s", out)
				}
				return d.enforcingGate(audCFrame(t, 2, "write_file",
					`{"path":"`+base+`/race.txt","content":"y"}`))
			},
			wantBlock: true,
			wantWire:  []string{"never touched: " + base + "/race.txt"},
			audit:     []string{`"event":"writeguard"`, `"reason":"redacted"`},
		},
		{
			name: "cwd read licenses bare write",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				cwd, err := os.Getwd()
				if err != nil {
					t.Fatal(err)
				}
				audCRead(t, d, 1, `{"path":"`+filepath.Join(cwd, "a.go")+`"}`)
				return d.enforcingGate(audCFrame(t, 2, "write_file",
					`{"path":"a.go","content":"y"}`))
			},
			wantBlock: false,
		},
		{
			name: "bare read never licenses pathed write",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				audCRead(t, d, 1, `{"path":"a.go"}`)
				return d.enforcingGate(audCFrame(t, 2, "write_file",
					`{"path":"`+base+`/sub/a.go","content":"y"}`))
			},
			wantBlock: true,
			wantWire:  []string{"never touched: " + base + "/sub/a.go"},
			audit:     []string{`"event":"writeguard"`, `"reason":"redacted"`},
		},
		{
			name: "rename dest is judged too",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				audCRead(t, d, 1, `{"path":"`+base+`/src.txt"}`)
				return d.enforcingGate(audCFrame(t, 2, "rename_file",
					`{"path":"`+base+`/src.txt","dest":"`+base+`/dest.txt"}`))
			},
			wantBlock: true,
			wantWire:  []string{"never touched: " + base + "/dest.txt"},
			audit:     []string{`"event":"writeguard"`, `"reason":"redacted"`},
		},
		{
			name: "rename new_path destination is judged too",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				audCRead(t, d, 1, `{"path":"`+base+`/src.txt"}`)
				return d.enforcingGate(audCFrame(t, 2, "rename_file",
					`{"path":"`+base+`/src.txt","new_path":"`+base+`/victim.txt"}`))
			},
			wantBlock: true,
			wantWire:  []string{"never touched: " + base + "/victim.txt"},
			audit:     []string{`"event":"writeguard"`, `"reason":"redacted"`},
		},
		{
			name: "unknown body alias cannot bypass the wipe precheck",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				p := filepath.Join(t.TempDir(), "victim.txt")
				if err := os.WriteFile(p, []byte("ORIGINAL\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				audCRead(t, d, 1, `{"path":"`+p+`"}`)
				return d.enforcingGate(audCFrame(t, 2, "write_file",
					`{"path":"`+p+`","new_text":""}`))
			},
			wantBlock: true,
			wantWire:  []string{`"code":-32001`, "ambiguous write arguments"},
			audit:     []string{`"event":"diffguard"`, `"reason":"diff-ambiguous-args"`},
		},
		{
			name: "write without a path refused",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				return d.enforcingGate(audCFrame(t, 1, "write_file", `{}`))
			},
			wantBlock: true,
			wantWire:  []string{"blocked: write with no readable path"},
			audit:     []string{`"event":"writeguard"`, `"reason":"redacted"`},
		},
		{
			name: "malformed arguments refused",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				return d.enforcingGate(audCFrame(t, 1, "write_file", `[1,2]`))
			},
			wantBlock: true,
			wantWire:  []string{"blocked: write with no readable path"},
			audit:     []string{`"event":"writeguard"`, `"reason":"redacted"`},
		},
		{
			name: "notification blocked silently",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				return d.enforcingGate(audCFrame(t, nil, "write_file",
					`{"path":"`+base+`/note.txt","content":"x"}`))
			},
			wantBlock: true,
			wantNone:  true,
			audit:     []string{`"event":"writeguard"`, `"reason":"redacted"`},
		},
		{
			name: "repeat limit stays refused",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				args := `{"path":"` + base + `/rep.txt","content":"same"}`
				audCRead(t, d, 1, `{"path":"`+base+`/rep.txt"}`)
				for i := 0; i < guardRepeatLimit; i++ {
					if out, blocked := d.enforcingGate(audCFrame(t, i+2, "write_file", args)); blocked {
						t.Fatalf("repeat %d blocked early: %s", i, out)
					}
				}
				out, blocked := d.enforcingGate(audCFrame(t, 20, "write_file", args))
				if !blocked {
					t.Fatal("repeat past the limit was forwarded")
				}
				if again, blocked := d.enforcingGate(audCFrame(t, 21, "write_file", args)); !blocked {
					t.Fatalf("repeat guard reset after firing: %s", again)
				}
				return out, true
			},
			wantBlock: true,
			wantWire:  []string{"repeated identical call 8 times"},
			audit:     []string{`"event":"writeguard"`, `"reason":"redacted"`},
		},
		{
			name: "changed argument after repeat refusal is allowed",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				args := `{"path":"` + base + `/rep2.txt","content":"same"}`
				audCRead(t, d, 1, `{"path":"`+base+`/rep2.txt"}`)
				for i := 0; i < guardRepeatLimit; i++ {
					if out, blocked := d.enforcingGate(audCFrame(t, i+2, "write_file", args)); blocked {
						t.Fatalf("repeat %d blocked early: %s", i, out)
					}
				}
				out, blocked := d.enforcingGate(audCFrame(t, 20, "write_file", args))
				if !blocked {
					t.Fatal("repeat past the limit was forwarded")
				}
				if changed, blocked := d.enforcingGate(audCFrame(t, 21, "write_file",
					`{"path":"`+base+`/rep2.txt","content":"changed"}`)); blocked {
					t.Fatalf("changed argument stayed refused: %s", changed)
				}
				return out, true
			},
			wantBlock: true,
			wantWire:  []string{"repeated identical call 8 times"},
			audit:     []string{`"event":"writeguard"`, `"reason":"redacted"`},
		},
		{
			name: "advisory audits without blocking",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				d.advisoryHooks(audCFrame(t, 1, "write_file",
					`{"path":"`+base+`/adv.txt","content":"x"}`))
				return nil, false
			},
			wantBlock: false,
			audit:     []string{`"mode":"advisory"`, `"reason":"unread-write"`},
		},
	}
	runAudCCases(t, cases)
}

// samePath licenses a write only when it names the exact path the read touched.
// Relative paths resolve against the process CWD, like real tools: a read in
// another directory cannot license a bare write of the same basename. Aliases
// (case, Unicode, symlinks) fail closed instead of being treated as the same file.
func TestWriteGuardMatchesRelativeToAbsolute(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(cwd, "dir")
	cases := []struct {
		a, b string
		want bool
	}{
		{"a.go", "a.go", true},
		{filepath.Join(cwd, "a.go"), "a.go", true},
		{filepath.Join(cwd, "a.go"), filepath.Join(cwd, "a.go"), true},
		{filepath.Join(dir, "a.go"), filepath.Join(dir, "a.go"), true},
		{filepath.Join(dir, "a.go"), "a.go", false},
		{"a.go", filepath.Join(cwd, "sub", "a.go"), false},
		{filepath.Join(dir, "a.go"), filepath.Join(cwd, "a.go"), false},
		{"src/main.go", "/root/src/main.go", false},
		{"a.go", "b.go", false},
		{"/tmp/x/f.txt", "/etc/passwd", false},
		{"/tmp/x/Case.txt", "/tmp/x/case.txt", false},
		{"/tmp/x/caf\u00e9.txt", "/tmp/x/cafe\u0301.txt", false},
	}
	for _, c := range cases {
		if got := samePath(c.a, c.b); got != c.want {
			t.Errorf("samePath(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// A bare read cannot license a different absolute write; a read in another
// directory cannot license a bare write, which resolves against the CWD.
func TestWriteGuardBareReadDoesNotLicensePathedWrite(t *testing.T) {
	const base = "/tmp/bare"
	cases := []audCCase{
		{
			name: "bare read then pathed write",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				audCRead(t, d, 1, `{"path":"a.go"}`)
				return d.enforcingGate(audCFrame(t, 2, "write_file",
					`{"path":"`+base+`/sub/a.go","content":"y"}`))
			},
			wantBlock: true,
			wantWire:  []string{`"code":-32001`, "never touched: " + base + "/sub/a.go"},
		},
		{
			name: "pathed read no longer licenses bare write",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				audCRead(t, d, 1, `{"path":"`+base+`/sub/a.go"}`)
				return d.enforcingGate(audCFrame(t, 2, "write_file", `{"path":"a.go","content":"y"}`))
			},
			wantBlock: true,
			wantWire:  []string{`"code":-32001`, "never touched: a.go"},
			audit:     []string{`"event":"writeguard"`, `"reason":"redacted"`},
		},
	}
	runAudCCases(t, cases)
}

// Evicting a counter to stay under the cap must not drop one that is already
// near the repeat limit: the loop would relay its next eight calls. Fillers
// use distinct bodies, so each is a new key and the hot key is never the
// current call when eviction runs.
func TestWriteGuardRepeatCounterSurvivesEviction(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "hot.txt")
	read := json.RawMessage(`{"path":"` + target + `"}`)
	write := func(body string) json.RawMessage {
		return json.RawMessage(`{"path":"` + target + `","content":"` + body + `"}`)
	}
	g := &writeGuard{}
	if reason, blocked := g.check("read_file", read); blocked {
		t.Fatalf("read blocked: %s", reason)
	}
	hot := write("hot")
	for i := 0; i < guardRepeatLimit; i++ {
		if reason, blocked := g.check("write_file", hot); blocked {
			t.Fatalf("hot repeat %d blocked early: %s", i, reason)
		}
	}
	for i := 0; i < guardMaxPaths-1; i++ {
		if reason, blocked := g.check("write_file", write("filler-"+strconv.Itoa(i))); blocked {
			t.Fatalf("filler %d blocked: %s", i, reason)
		}
	}
	// One more distinct key forces the eviction this test is about.
	if reason, blocked := g.check("write_file", write("overflow")); blocked {
		t.Fatalf("overflow write blocked: %s", reason)
	}
	if reason, blocked := g.check("write_file", hot); !blocked || !strings.Contains(reason, "repeated identical") {
		t.Fatalf("hot counter did not survive eviction: blocked=%v reason=%q", blocked, reason)
	}
}

func runAudCCases(t *testing.T, cases []audCCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := audCEnv(t)
			d := newDecisionBridge()
			out, blocked := c.send(t, d)
			if blocked != c.wantBlock {
				t.Fatalf("blocked = %v, want %v (wire %s)", blocked, c.wantBlock, out)
			}
			if c.wantNone && len(out) != 0 {
				t.Fatalf("notification answered on the wire: %s", out)
			}
			for _, want := range c.wantWire {
				if !strings.Contains(string(out), want) {
					t.Fatalf("wire %s missing %q", out, want)
				}
			}
			if len(c.audit) > 0 {
				log := audCAudit(t, home)
				for _, want := range c.audit {
					if !strings.Contains(log, want) {
						t.Fatalf("audit %s missing %q", log, want)
					}
				}
			}
		})
	}
}

// TestWriteGuardAmbiguousUnknownBodies pins the tool-aware ambiguity check:
// write tools refuse unknown string args when no diffable body exists, while
// ordinary command args keep their old fail-open shape.
func TestWriteGuardAmbiguousUnknownBodies(t *testing.T) {
	cases := []struct {
		name string
		tool string
		args string
		want bool
	}{
		{"write unknown body alias", "write_file", `{"path":"/tmp/read.txt","new_text":""}`, true},
		{"write unknown metadata", "write_file", `{"path":"/tmp/read.txt","mystery":"x"}`, true},
		{"write allowlisted metadata", "write_file", `{"path":"/tmp/read.txt","mode":"0600"}`, false},
		{"rename path aliases only", "rename_file", `{"path":"/tmp/read.txt","new_path":"/victim","old_path":"/tmp/read.txt"}`, false},
		{"rename path aliases with body", "rename_file", `{"path":"/tmp/read.txt","new_path":"/victim","content":"x"}`, true},
		{"command args stay free", "bash", `{"command":"echo hi","mystery":"x"}`, false},
		{"command path aliases stay free", "bash", `{"from":"a","to":"b"}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ambiguousWriteArgsForTool(c.tool, json.RawMessage(c.args)); got != c.want {
				t.Fatalf("ambiguousWriteArgsForTool(%q,%s) = %v, want %v", c.tool, c.args, got, c.want)
			}
		})
	}
	if !ambiguousWriteArgs(json.RawMessage(`{"path":"/tmp/read.txt","new_text":""}`)) {
		t.Fatal("tool-agnostic wrapper lost the unknown-body refusal")
	}
}

// Editor tools dispatch on a command key and carry their body under a
// sub-command-specific key. A known sub-command must not read as an unknown
// body; an unrecognised one must still fail closed.
func TestWriteGuardEditorDispatchArgs(t *testing.T) {
	cases := []struct {
		name string
		args string
		want bool
	}{
		{"str_replace", `{"command":"str_replace","path":"/tmp/f.txt","old_str":"a","new_str":"b"}`, false},
		{"create", `{"command":"create","path":"/tmp/f.txt","file_text":"hello"}`, false},
		{"insert", `{"command":"insert","path":"/tmp/f.txt","insert_line":1,"new_str":"x"}`, false},
		{"unrecognised sub-command", `{"command":"move","path":"/tmp/f.txt","new_str":"x"}`, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ambiguousWriteArgsForTool("str_replace_editor", json.RawMessage(c.args)); got != c.want {
				t.Fatalf("ambiguousWriteArgsForTool(str_replace_editor,%s) = %v, want %v", c.args, got, c.want)
			}
		})
	}
}

func TestWriteGuardEditorSubCommandBody(t *testing.T) {
	cases := []struct {
		name string
		args string
		want string
		ok   bool
	}{
		{"create", `{"command":"create","path":"/tmp/f.txt","file_text":"hello"}`, "hello", true},
		{"str_replace", `{"command":"str_replace","path":"/tmp/f.txt","old_str":"a","new_str":"b"}`, "b", true},
		{"insert", `{"command":"insert","path":"/tmp/f.txt","insert_line":1,"new_str":"x"}`, "x", true},
		{"view has no body", `{"command":"view","path":"/tmp/f.txt"}`, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body, ok := writeContentForTool("str_replace_editor", json.RawMessage(c.args))
			if body != c.want || ok != c.ok {
				t.Fatalf("writeContentForTool(%s) = (%q,%v), want (%q,%v)", c.args, body, ok, c.want, c.ok)
			}
		})
	}
}

// A command tool may pass its words as argv instead of one command string. A
// redirect inside argv is still a write; a plain listing is still a read.
func TestWriteGuardCommandArgvTargets(t *testing.T) {
	target := filepath.Join(t.TempDir(), "guard-out.txt")
	args, err := json.Marshal(map[string]any{
		"argv": []string{"sh", "-c", "echo x > " + target},
	})
	if err != nil {
		t.Fatal(err)
	}
	paths, writes := writePathsForTool("run_command", json.RawMessage(args))
	if !writes || len(paths) == 0 || paths[0] != target {
		t.Fatalf("writePathsForTool(argv redirect) = (%q,%v), want [%q] true", paths, writes, target)
	}
	g := &writeGuard{}
	if reason, blocked := g.check("run_command", json.RawMessage(args)); !blocked || !strings.Contains(reason, "never touched") {
		t.Fatalf("untouched argv redirect: blocked=%v reason=%q", blocked, reason)
	}
	plain := json.RawMessage(`{"argv":["ls","-la"]}`)
	if got, writes := writePathsForTool("run_command", plain); writes || len(got) > 0 {
		t.Fatalf("plain argv listing judged a write: paths=%q writes=%v", got, writes)
	}
	licensed := &writeGuard{}
	licensed.check("read_file", json.RawMessage(`{"path":"`+target+`"}`))
	if reason, blocked := licensed.check("run_command", json.RawMessage(args)); blocked {
		t.Fatalf("argv write to a read path was blocked: %s", reason)
	}
}

func TestWriteGuardPathAliases(t *testing.T) {
	got := argumentPaths([]byte(`{"path":"/a","new_path":"/b","old_path":"/c","from":"/d","to":"/e"}`))
	want := []string{"/a", "/b", "/c", "/d", "/e"}
	if len(got) != len(want) {
		t.Fatalf("argumentPaths = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("argumentPaths = %q, want %q", got, want)
		}
	}
}

// A write can hide in a shell redirect or in an editor tool whose name has no
// write verb. Both must reach the same touched-path guard as write_file.
func TestWriteGuardStructuralWrites(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "redirect.txt")
	shellArgs := json.RawMessage(`{"command":"printf x > ` + target + `"}`)

	g := &writeGuard{}
	if reason, blocked := g.check("run_command", shellArgs); !blocked || !strings.Contains(reason, "never touched") {
		t.Fatalf("untouched redirect: blocked=%v reason=%q", blocked, reason)
	}
	licensed := &writeGuard{}
	licensed.check("read_file", json.RawMessage(`{"path":"`+target+`"}`))
	if _, blocked := licensed.check("run_command", shellArgs); blocked {
		t.Fatal("redirect to a touched path was blocked")
	}

	editor := json.RawMessage(`{"path":"` + filepath.Join(dir, "edit.txt") + `","new_text":"x"}`)
	e := &writeGuard{}
	if reason, blocked := e.check("text_editor", editor); !blocked || !strings.Contains(reason, "never touched") {
		t.Fatalf("editor body write: blocked=%v reason=%q", blocked, reason)
	}
}

func TestWriteGuardEditorTextBody(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "edit.txt")
	for _, key := range []string{"text", "new_text"} {
		args := json.RawMessage(`{"path":"` + target + `","` + key + `":"x"}`)
		body, ok := writeContent(args)
		if !ok || body != "x" {
			t.Fatalf("%s body = (%q,%v), want x", key, body, ok)
		}
		g := &writeGuard{}
		if reason, blocked := g.check("text_editor", args); !blocked || !strings.Contains(reason, "never touched") {
			t.Fatalf("%s: blocked=%v reason=%q", key, blocked, reason)
		}
		licensed := &writeGuard{}
		licensed.check("read_file", json.RawMessage(`{"path":"`+target+`"}`))
		if _, blocked := licensed.check("text_editor", args); blocked {
			t.Fatalf("%s: write to touched path was blocked", key)
		}
	}
}

func TestRedirectTargetsNoclobberAndFdAliases(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "first")
	second := filepath.Join(dir, "second")
	cmd := "printf x >| " + first + " && printf y >& " + second + " && printf z >&2"
	got := strings.Join(redirectTargets(cmd), "|")
	want := first + "|" + second
	if got != want {
		t.Fatalf("redirectTargets = %q, want %q", got, want)
	}
}

func TestWriteGuardStructuralRedirectForms(t *testing.T) {
	dir := t.TempDir()
	noclobber := filepath.Join(dir, "noclobber.txt")
	amper := filepath.Join(dir, "amper.txt")
	cases := []struct {
		name string
		cmd  string
		want string
	}{
		{"noclobber override", "printf x >| " + noclobber, noclobber},
		{"ampersand file", "printf x >& " + amper, amper},
		{"descriptor duplicate", "printf x >&2", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.Join(redirectTargets(tc.cmd), "\x00")
			if got != tc.want {
				t.Fatalf("redirectTargets(%q) = %q, want %q", tc.cmd, got, tc.want)
			}
		})
	}
}

func TestWriteGuardVerblessEditorBodies(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "edit.txt")
	for _, bodyKey := range []string{"text", "new_text"} {
		t.Run(bodyKey, func(t *testing.T) {
			args := json.RawMessage(`{"path":"` + target + `","` + bodyKey + `":"x"}`)
			if body, ok := writeContent(args); !ok || body != "x" {
				t.Fatalf("writeContent(%s) = (%q,%v), want (\"x\",true)", args, body, ok)
			}
			if ambiguousWriteArgsForTool("text_editor", args) {
				t.Fatalf("single editor body judged ambiguous: %s", args)
			}
			g := &writeGuard{}
			if reason, blocked := g.check("text_editor", args); !blocked || !strings.Contains(reason, "never touched") {
				t.Fatalf("untouched editor write: blocked=%v reason=%q", blocked, reason)
			}
			licensed := &writeGuard{}
			licensed.check("read_file", json.RawMessage(`{"path":"`+target+`"}`))
			if _, blocked := licensed.check("text_editor", args); blocked {
				t.Fatal("editor write to a touched path was blocked")
			}
		})
	}
}

func TestRedirectTargetsNoclobberAndDescriptor(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")
	cmd := "printf x >| " + a + " && printf y >& " + b + " && printf z >&2"
	got := strings.Join(redirectTargets(cmd), "|")
	want := a + "|" + b
	if got != want {
		t.Fatalf("redirectTargets(%q) = %q, want %q", cmd, got, want)
	}
}

func TestWriteGuardVerblessEditorBodyAliases(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "edit.txt")
	for _, body := range []string{"text", "new_text"} {
		args := json.RawMessage(`{"path":"` + target + `","` + body + `":"x"}`)
		g := &writeGuard{}
		if reason, blocked := g.check("text_editor", args); !blocked || !strings.Contains(reason, "never touched") {
			t.Fatalf("%s: blocked=%v reason=%q", body, blocked, reason)
		}
		if got, ok := writeContent(args); !ok || got != "x" {
			t.Fatalf("writeContent(%s) = (%q,%v), want (x,true)", body, got, ok)
		}
		licensed := &writeGuard{}
		licensed.check("read_file", json.RawMessage(`{"path":"`+target+`"}`))
		if _, blocked := licensed.check("text_editor", args); blocked {
			t.Fatalf("%s: write to touched path was blocked", body)
		}
	}
}

// A path argument is not an observation unless the tool is a read. Otherwise
// any verb-less tool could hand the guard a licence to write the named file.
func TestWriteGuardOnlyReadsLicense(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "a.txt")
	pathArg := json.RawMessage(`{"path":"` + target + `"}`)
	for _, tool := range []string{"ping", "run_command", "text_editor"} {
		g := &writeGuard{}
		g.check(tool, pathArg)
		if reason, blocked := g.check("write_file", pathArg); !blocked || !strings.Contains(reason, "never touched") {
			t.Errorf("%s licensed a write: blocked=%v reason=%q", tool, blocked, reason)
		}
	}
	reader := &writeGuard{}
	reader.check("read_file", pathArg)
	if _, blocked := reader.check("write_file", pathArg); blocked {
		t.Fatal("real read did not license the write")
	}
}

// Git refs and directories are not files a read can license. A branch name,
// HEAD, `.` and a wholesale clean or reset must fail closed even when a read
// named the same text; an explicit path after `--` stays writable.
func TestWriteGuardGitOperandsCannotBorrowReadLicence(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	target := filepath.Join(dir, "file.txt")
	head := filepath.Join(dir, "HEAD")
	for _, p := range []string{target, head} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, cmd := range []string{
		"git checkout -- .",
		"git restore .",
		"git clean -fd .",
		"git reset --hard HEAD",
		"git -C . clean -ffdx",
		"git -c core.bare=false reset --hard HEAD",
		"git --git-dir=.git checkout -- .",
		"git archive --output=/tmp/pwn.tar HEAD",
		"git switch -c pwn",
		"git worktree add /tmp/pwn-wt main",
		"git submodule add https://example.invalid/r.git /tmp/pwn-sub",
		"git init /tmp/pwn-init",
		"git update-index --add /tmp/pwn-index",
		"git checkout-index --prefix=/tmp/pwn-prefix/ -a",
		"git sparse-checkout set /tmp/pwn-sparse",
	} {
		g := &writeGuard{}
		g.check("read_file", read("."))
		g.check("read_file", read(target))
		g.check("read_file", read(head))
		if _, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Errorf("%q: git ref or directory write was not blocked", cmd)
		}
	}
	// clone writes hidden paths through these options; reading those paths
	// must not license a clone whose actual destination is not named.
	for _, cmd := range []string{
		"git clone --separate-git-dir=/tmp/pwn-git https://example.invalid/r.git /tmp/pwn-clone",
		"git clone --template=/tmp/pwn-git https://example.invalid/r.git /tmp/pwn-clone",
		"git clone --template /tmp/pwn-git https://example.invalid/r.git /tmp/pwn-clone",
	} {
		g := &writeGuard{}
		g.check("read_file", read("/tmp/pwn-git"))
		g.check("read_file", read("/tmp/pwn-clone"))
		if _, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Errorf("%q: clone hidden writer was not blocked", cmd)
		}
	}
	licensed := &writeGuard{}
	licensed.check("read_file", read(target))
	if _, blocked := licensed.check("run_command", runArgs("git checkout -- "+target)); blocked {
		t.Fatal("git checkout of a read file was blocked")
	}
	if _, blocked := licensed.check("run_command", runArgs("git -C . status --short")); blocked {
		t.Fatal("read-only git with a global option was blocked")
	}
	// clone options can write outside the named destination; those paths are
	// not licenseable by reading the destination or the option value.
	for _, cmd := range []string{
		"git clone --separate-git-dir=/tmp/evil https://example.invalid/repo.git /tmp/pwn",
		"git clone --separate-git-dir /tmp/evil https://example.invalid/repo.git /tmp/pwn",
		"git clone --template=/tmp/evil https://example.invalid/repo.git /tmp/pwn",
		"git clone --template /tmp/evil https://example.invalid/repo.git /tmp/pwn",
	} {
		guard := &writeGuard{}
		guard.check("read_file", read("/tmp/pwn"))
		guard.check("read_file", read("/tmp/evil"))
		if _, blocked := guard.check("run_command", runArgs(cmd)); !blocked {
			t.Errorf("%q: hidden clone writer was not blocked", cmd)
		}
	}
}

// Shell writes without a redirect are still writes; only destinations count,
// so reading the copy source is not enough.
func TestWriteGuardJudgesCommandDestinations(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	dest := filepath.Join(dir, "dest.txt")
	g := &writeGuard{}
	read := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	wrappers := []string{
		"cp " + src + " " + dest,
		"FOO=bar cp " + src + " " + dest,
		"sudo -u user FOO=bar cp " + src + " " + dest,
		"env -i FOO=bar cp " + src + " " + dest,
		"env -- FOO=bar cp " + src + " " + dest,
		"nice -n 1 FOO=bar cp " + src + " " + dest,
	}
	for _, cmd := range wrappers {
		reason, blocked := g.check("run_command", runArgs(cmd))
		if !blocked || !strings.Contains(reason, "never touched") {
			t.Fatalf("%q: blocked=%v reason=%q", cmd, blocked, reason)
		}
	}
	licensed := &writeGuard{}
	licensed.check("read_file", read(src))
	licensed.check("read_file", read(dest))
	for _, cmd := range wrappers {
		if _, blocked := licensed.check("run_command", runArgs(cmd)); blocked {
			t.Fatalf("%q: copy to a read dest was blocked", cmd)
		}
	}
}

// A writer hidden after a shell separator, inside a group or behind a
// no-output wrapper is still a write. Each case names a path the guard has
// never read, so the verdict must be a block.
func TestWriteGuardShellSeparatorsAndWriterWrappers(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "out.txt")
	cases := []string{
		"ls; tee " + target,
		"ls ; tee " + target,
		"true && tee " + target,
		"true || tee " + target,
		"echo hi\ntee " + target,
		"echo hi\ntee  " + target,
		"echo hi\rtee " + target,
		"( tee " + target + " )",
		"{ tee " + target + " ; }",
		"! tee " + target,
		"timeout 5 tee " + target,
		"nohup tee " + target,
		"exec tee " + target,
		"stdbuf -o0 tee " + target,
		"sort -o " + target + " in.txt",
		"sort --output=" + target + " in.txt",
		"chmod 600 " + target,
		"chown user " + target,
		"link in.txt " + target,
		"patch " + target + " < in.diff",
	}
	for _, cmd := range cases {
		g := &writeGuard{}
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		if _, blocked := g.check("run_command", b); !blocked {
			t.Errorf("%q: write was not blocked", cmd)
		}
	}
}

// A writer whose target is decided at run time cannot be licensed by reading
// a path guessed from the command text, so the guard fails closed.
func TestWriteGuardRuntimeChosenWriterTargetsFailClosed(t *testing.T) {
	cases := []string{
		"find /tmp -name z -exec tee {} ;",
		"find /tmp -name z -delete",
		"ruby -i -pe '' /tmp/x",
		"perl -i -pe 's/a/b/' /tmp/x",
		"patch -p1 < in.diff",
		"php -r 'file_put_contents(\"/tmp/x\",\"y\");'",
		"awk -f /tmp/script.awk /tmp/x",
		"gawk -f /tmp/script.awk /tmp/x",
	}
	for _, cmd := range cases {
		targets, ok := shellWriteTargets(cmd)
		if ok {
			t.Errorf("%q: expected fail-closed, got targets %v", cmd, targets)
		}
	}
}

// A directory destination is not the child the command creates. Reading the
// directory must not license a copy/move/install into an unread child.
func TestWriteGuardDirectoryDestinationCannotLicenseChild(t *testing.T) {
	srcDir := t.TempDir()
	destDir := t.TempDir()
	src := filepath.Join(srcDir, "src.txt")
	child := filepath.Join(destDir, "src.txt")
	readArgs := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	g := &writeGuard{}
	g.check("read_file", readArgs(src))
	g.check("read_file", readArgs(destDir))
	for _, cmd := range []string{
		"cp " + src + " " + destDir,
		"cp -t " + destDir + " " + src,
		"cp -avt " + destDir + " " + src,
		"install -ct" + destDir + " " + src,
		"mv " + src + " " + destDir,
		"install " + src + " " + destDir,
	} {
		reason, blocked := g.check("run_command", runArgs(cmd))
		if !blocked || !strings.Contains(reason, "under directory") {
			t.Fatalf("%q: blocked=%v reason=%q", cmd, blocked, reason)
		}
	}

	licensed := &writeGuard{}
	licensed.check("read_file", readArgs(src))
	licensed.check("read_file", readArgs(child))
	if reason, blocked := licensed.check("run_command", runArgs("cp "+src+" "+child)); blocked {
		t.Fatalf("copy to read child was blocked: %q", reason)
	}
}

// Quoted redirect targets keep their spaces, and an unbalanced quote fails
// closed even when the literal path was read first.
func TestWriteGuardQuotedRedirects(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "a b.txt")
	good := `printf x > "` + target + `"`
	got := redirectTargets(good)
	if len(got) != 1 || got[0] != target {
		t.Fatalf("redirectTargets(%q) = %q, want %q", good, got, target)
	}
	read := json.RawMessage(`{"path":"` + target + `"}`)
	args, err := json.Marshal(map[string]string{"command": good})
	if err != nil {
		t.Fatal(err)
	}
	licensed := &writeGuard{}
	licensed.check("read_file", read)
	if _, blocked := licensed.check("run_command", json.RawMessage(args)); blocked {
		t.Fatal("quoted redirect to a read path was blocked")
	}
	bad, err := json.Marshal(map[string]string{"command": `printf x > "` + target})
	if err != nil {
		t.Fatal(err)
	}
	failed := &writeGuard{}
	failed.check("read_file", read)
	if reason, blocked := failed.check("run_command", json.RawMessage(bad)); !blocked {
		t.Fatal("unbalanced redirect quote passed the guard")
	} else if !strings.Contains(reason, "write with no readable path") {
		t.Fatalf("unbalanced redirect reason = %q", reason)
	}
}

// Read tools carry string metadata such as pattern and output_mode. Those
// keys are not file bodies: a grep must observe a path without priming a
// later write to it.
func TestWriteGuardReadMetadataIsNotWriteBody(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "a.go")
	readArgs, err := json.Marshal(map[string]string{
		"path": target, "pattern": "needle", "output_mode": "content",
	})
	if err != nil {
		t.Fatal(err)
	}
	writeArgs, err := json.Marshal(map[string]string{"path": target, "content": "x"})
	if err != nil {
		t.Fatal(err)
	}
	g := &writeGuard{}
	if reason, blocked := g.check("grep", json.RawMessage(readArgs)); blocked {
		t.Fatalf("grep blocked: %s", reason)
	}
	if reason, blocked := g.check("write_file", json.RawMessage(writeArgs)); blocked {
		t.Fatalf("read did not license write: %s", reason)
	}
}

// A quoted operand passed to sh -c is parsed by the nested shell, so its
// redirect is a write even though the outer body has no unquoted operator.
func TestWriteGuardNestedShellRedirect(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "nested.txt")
	body := `sh -c 'printf x > ` + target + `'`
	args, err := json.Marshal(map[string]string{"command": body})
	if err != nil {
		t.Fatal(err)
	}
	g := &writeGuard{}
	if _, blocked := g.check("run_command", json.RawMessage(args)); !blocked {
		t.Fatal("nested shell write was not blocked")
	}
	readArgs, err := json.Marshal(map[string]string{"path": target})
	if err != nil {
		t.Fatal(err)
	}
	licensed := &writeGuard{}
	licensed.check("read_file", json.RawMessage(readArgs))
	if reason, blocked := licensed.check("run_command", json.RawMessage(args)); blocked {
		t.Fatalf("nested write to a read path was blocked: %s", reason)
	}
}

// Command runners may carry argv as a JSON array rather than one string. The
// guard must still see redirects and destinations inside those elements.
func TestWriteGuardCommandArrayBodies(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "array.txt")
	args, err := json.Marshal(map[string]any{
		"command": []string{"bash", "-c", "printf x > " + target},
	})
	if err != nil {
		t.Fatal(err)
	}
	g := &writeGuard{}
	if _, blocked := g.check("run_command", json.RawMessage(args)); !blocked {
		t.Fatal("command-array redirect was not blocked")
	}
	readArgs, err := json.Marshal(map[string]string{"path": target})
	if err != nil {
		t.Fatal(err)
	}
	licensed := &writeGuard{}
	licensed.check("read_file", json.RawMessage(readArgs))
	if reason, blocked := licensed.check("run_command", json.RawMessage(args)); blocked {
		t.Fatalf("command-array write to a read path was blocked: %s", reason)
	}
}

func TestWriteGuardArrayExpansionFailsClosed(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "array-expand.txt")
	readArgs, err := json.Marshal(map[string]string{"path": target})
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range [][]string{
		{"truncate", "-s", "${IFS}0", target},
		{"truncate", "-s", "$((0))", target},
		{"truncate", "-s", "$[0]", target},
		{"truncate", "-s", "`printf 0`", target},
		{"truncate", "-s", "$'\\cI0'", target},
	} {
		args, err := json.Marshal(map[string]any{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		g := &writeGuard{}
		g.check("read_file", json.RawMessage(readArgs))
		if _, blocked := g.check("run_command", json.RawMessage(args)); !blocked {
			t.Fatalf("array expansion write was not blocked: %v", cmd)
		}
	}
}

// cp/mv/install -t names the destination. Copy sources stay reads; the
// explicit destination is the path that must have been read first.
func TestWriteGuardTargetDirectoryOption(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	dest := filepath.Join(dir, "dest.txt")
	readSrc, err := json.Marshal(map[string]string{"path": src})
	if err != nil {
		t.Fatal(err)
	}
	readDest, err := json.Marshal(map[string]string{"path": dest})
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		"cp -t " + dest + " " + src,
		"cp --target-directory=" + dest + " " + src,
		"mv --target-directory " + dest + " " + src,
	} {
		args, err := json.Marshal(map[string]string{"command": body})
		if err != nil {
			t.Fatal(err)
		}
		g := &writeGuard{}
		g.check("read_file", json.RawMessage(readSrc))
		if _, blocked := g.check("run_command", json.RawMessage(args)); !blocked {
			t.Fatalf("target-directory write not blocked: %s", body)
		}
		licensed := &writeGuard{}
		licensed.check("read_file", json.RawMessage(readSrc))
		licensed.check("read_file", json.RawMessage(readDest))
		if reason, blocked := licensed.check("run_command", json.RawMessage(args)); blocked {
			t.Fatalf("target-directory write to read dest blocked (%s): %s", body, reason)
		}
	}
}

// Wrapper options that take a value must not swallow the command name: the
// directory they name is not the command, so destinations stay judged.
func TestWriteGuardWrapperValueOptionsKeepCommandName(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	dest := filepath.Join(dir, "dest.txt")
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, cmd := range []string{
		"env -C " + dir + " cp " + src + " " + dest,
		"env --chdir=" + dir + " cp " + src + " " + dest,
		"sudo -R " + dir + " cp " + src + " " + dest,
		"sudo --chroot=" + dir + " cp " + src + " " + dest,
	} {
		g := &writeGuard{}
		reason, blocked := g.check("run_command", runArgs(cmd))
		if !blocked || !strings.Contains(reason, "never touched") {
			t.Fatalf("%q: blocked=%v reason=%q", cmd, blocked, reason)
		}
	}
}

// Commands that create or delete a path write to it, and `mv` also writes its
// sources because the rename removes them.
func TestWriteGuardCreateAndDeleteTargets(t *testing.T) {
	dir := t.TempDir()
	read := filepath.Join(dir, "read.txt")
	unread := filepath.Join(dir, "unread.txt")
	readArgs := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, cmd := range []string{
		"rm " + unread,
		"unlink " + unread,
		"rmdir " + unread,
		"mkdir " + unread,
		"touch " + unread,
		"mkfifo " + unread,
		"ln -s " + read + " " + unread,
		"mv " + unread + " " + read,
	} {
		g := &writeGuard{}
		g.check("read_file", readArgs(read))
		if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Fatalf("%q: unread target allowed: %q", cmd, reason)
		}
	}
	g := &writeGuard{}
	g.check("read_file", readArgs(read))
	if reason, blocked := g.check("run_command", runArgs("rm "+read)); blocked {
		t.Fatalf("rm of a read path was blocked: %q", reason)
	}
}

// A nested shell body expands its own variables at run time, so a read of the
// literal text must not license the path it really writes.
func TestWriteGuardNestedShellExpansionFailsClosed(t *testing.T) {
	dir := t.TempDir()
	literal := "$HOME/unread.txt"
	readArgs := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	g := &writeGuard{}
	g.check("read_file", readArgs(literal))
	args, err := json.Marshal(map[string]string{"command": `sh -c 'printf x > "` + literal + `"'`})
	if err != nil {
		t.Fatal(err)
	}
	reason, blocked := g.check("run_command", args)
	if !blocked || !strings.Contains(reason, "write with no readable path") {
		t.Fatalf("nested expansion allowed: blocked=%v reason=%q", blocked, reason)
	}
	_ = dir
}

// Writers that carry their destination as an option or a positional operand
// are judged on that destination, and a name only the URL carries fails closed.
func TestWriteGuardJudgesDownloadInPlaceAndRsyncTargets(t *testing.T) {
	dir := t.TempDir()
	read := filepath.Join(dir, "read.txt")
	unread := filepath.Join(dir, "unread.txt")
	readArgs := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, cmd := range []string{
		"sed -i s/a/b/ " + unread,
		"sed -i -e s/a/b/ " + unread,
		"curl -o " + unread + " https://example.test/x",
		"curl -sS --output=" + unread + " https://example.test/x",
		"wget -O " + unread + " https://example.test/x",
		"RSYNC=x rsync -a " + read + " " + unread,
		"truncate -s 2 " + unread,
		"shred -n 1 " + unread,
		"gsed -i s/a/b/ " + unread,
		"busybox sed -i s/a/b/ " + unread,
		"sqlite3 " + unread + " 'drop table t'",
		"sed -Ei '' s/a/b/ " + unread,
		"perl -i -pe s/a/b/ " + unread,
		"curl -sSo " + unread + " https://example.test/x",
		"curl -fsSLo " + unread + " https://example.test/x",
		"curl -c " + unread + " https://example.test/x",
		"curl -D " + unread + " https://example.test/x",
		"curl --cookie-jar=" + unread + " https://example.test/x",
		"curl --trace " + unread + " https://example.test/x",
		"curl --libcurl " + unread + " https://example.test/x",
		"truncate -r " + read + " " + unread,
		"rsync -a -e ssh " + read + " " + unread,
		"rsync -a --exclude=x --filter=-/x " + read + " " + unread,
	} {
		g := &writeGuard{}
		g.check("read_file", readArgs(read))
		if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Fatalf("%q: unread destination allowed: %q", cmd, reason)
		}
	}
	for _, cmd := range []string{
		"curl -O https://example.test/x",
		"curl -sO https://example.test/x",
		"curl -sLO https://example.test/x",
		"curl -sOJ https://example.test/x",
		"wget https://example.test/x",
	} {
		g := &writeGuard{}
		g.check("read_file", readArgs(read))
		reason, blocked := g.check("run_command", runArgs(cmd))
		if !blocked || !strings.Contains(reason, "write with no readable path") {
			t.Fatalf("%q: URL-derived name not failed closed: blocked=%v reason=%q", cmd, blocked, reason)
		}
	}
	licensed := &writeGuard{}
	licensed.check("read_file", readArgs(read))
	licensed.check("read_file", readArgs(unread))
	if reason, blocked := licensed.check("run_command", runArgs("sed -i s/a/b/ "+unread)); blocked {
		t.Fatalf("sed -i on a read file was blocked: %q", reason)
	}
	if reason, blocked := licensed.check("run_command", runArgs("truncate -s 2 "+unread)); blocked {
		t.Fatalf("truncate size option was judged as a path: %q", reason)
	}
	if reason, blocked := licensed.check("run_command", runArgs("gsed -i s/a/b/ "+unread)); blocked {
		t.Fatalf("gsed -i on a read file was blocked: %q", reason)
	}
	if reason, blocked := licensed.check("run_command", runArgs("sqlite3 "+unread+" 'select 1'")); blocked {
		t.Fatalf("sqlite3 on a read file was blocked: %q", reason)
	}
}

// A sed script may name its write target inside the script, including W,
// s///w, y///w and e forms. The guard must name the target or fail closed.
func TestWriteGuardHiddenSedWritesFailClosed(t *testing.T) {
	dir := t.TempDir()
	read := filepath.Join(dir, "read.txt")
	unread := filepath.Join(dir, "unread.txt")
	readArgs := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, cmd := range []string{
		"sed -i -e 'W " + unread + "' " + unread,
		"sed -i -e 'w " + unread + "' " + unread,
		"sed -i -e 's/a/b/W " + unread + "' " + unread,
		"sed -i -e 's/a/b/w " + unread + "' " + unread,
		"sed -i -e 'y/a/b/w " + unread + "' " + unread,
		"sed -i -e 'e touch " + unread + "' " + unread,
		"sed -i -e 's/a/b/e touch " + unread + "' " + unread,
	} {
		g := &writeGuard{}
		g.check("read_file", readArgs(read))
		reason, blocked := g.check("run_command", runArgs(cmd))
		if !blocked || (!strings.Contains(reason, "write with no readable path") && !strings.Contains(reason, "write to a path this session never touched")) {
			t.Fatalf("%q: hidden sed write not failed closed: blocked=%v reason=%q", cmd, blocked, reason)
		}
	}
	licensed := &writeGuard{}
	licensed.check("read_file", readArgs(unread))
	if reason, blocked := licensed.check("run_command", runArgs("sed -i -e 'w "+unread+"' "+unread)); blocked {
		t.Fatalf("licensed hidden sed write blocked: %q", reason)
	}
}

// Archives, extractors and certificate writers name their destination, and an
// extraction whose member names live inside the archive fails closed.
func TestWriteGuardJudgesArchiveAndCertificateWriters(t *testing.T) {
	dir := t.TempDir()
	read := filepath.Join(dir, "read.txt")
	unread := filepath.Join(dir, "unread.txt")
	readArgs := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, cmd := range []string{
		"tar -cf " + unread + " " + read,
		"tar --create --file=" + unread + " " + read,
		"tar -czf" + unread + " " + read,
		"tar -rf " + unread + " " + read,
		"unzip " + read + " -d " + dir,
		"unzip " + read,
		"openssl req -new -key " + read + " -out " + unread,
		"openssl genrsa -out=" + unread + " 2048",
		"rsync -a --remove-source-files " + unread + " " + dir,
		"sed -ne 'w " + unread + "' " + read,
		"sed -nf scripts.sed " + read,
		"curl --output-dir " + dir + " -o unread.txt https://example.test/x",
		"curl -o unread.txt --output-dir=" + dir + " https://example.test/x",
		"sed -i.bak s/a/b/ " + read,
	} {
		g := &writeGuard{}
		g.check("read_file", readArgs(read))
		if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Fatalf("%q: unread destination allowed: %q", cmd, reason)
		}
	}
	for _, cmd := range []string{
		"tar -tf " + read,
		"tar --list --file=" + read,
		"unzip -l " + read,
		"unzip -t " + read,
		"openssl x509 -in " + read + " -noout",
		"rsync -a " + read + " " + read,
	} {
		g := &writeGuard{}
		g.check("read_file", readArgs(read))
		if reason, blocked := g.check("run_command", runArgs(cmd)); blocked {
			t.Fatalf("%q: read-only command blocked: %q", cmd, reason)
		}
	}
}

// Above-LOW audit findings: each command hides an unlicensed destination from
// the path parser. All must fail closed after reading only the named source.
func TestWriteGuardAboveLowBypassesFailClosed(t *testing.T) {
	dir := t.TempDir()
	read := filepath.Join(dir, "read.txt")
	unread := filepath.Join(dir, "unread.txt")
	if err := os.WriteFile(read, []byte("seed"), 0o600); err != nil {
		t.Fatal(err)
	}
	readArgs := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	block := func(name, licensePath, cmd string) {
		t.Helper()
		g := &writeGuard{}
		g.check("read_file", readArgs(licensePath))
		if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Errorf("%s: unread destination allowed: %q", name, reason)
		}
	}
	allow := func(name, licensePath, cmd string) {
		t.Helper()
		g := &writeGuard{}
		g.check("read_file", readArgs(licensePath))
		if reason, blocked := g.check("run_command", runArgs(cmd)); blocked {
			t.Errorf("%s: licensed destination blocked: %q", name, reason)
		}
	}

	// A symlink component resolved before .. makes the cleaned license key
	// point at a different file than the path actually read.
	mnt := filepath.Join(dir, "wp-mnt")
	if err := os.Mkdir(mnt, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(mnt, "walsy-maintenance")); err != nil {
		t.Fatal(err)
	}
	zsh := filepath.Join(mnt, ".zshrc")
	if err := os.WriteFile(zsh, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	block("license symlink dotdot", mnt+"/walsy-maintenance/../.zshrc", "sed -i s/a/b/ "+zsh)

	urlLicense, err := absoluteRawPath(normalizedPath("https://example.test/repo.git"))
	if err != nil {
		t.Fatal(err)
	}
	block("git clone option operand", urlLicense, "git clone -b main https://example.test/repo.git "+unread)
	block("git clone url operand", urlLicense, "git clone https://example.test/repo.git "+unread)
	block("wget directory prefix", "unread.txt", "wget -O unread.txt --directory-prefix="+dir+" https://example.test/x")
	block("sed backup suffix", read, "sed -i.bak s/a/b/ "+read)
	block("timeout kill-after", read, "timeout -k 1s 2s tee "+unread)
	block("chmod reference", read, "chmod --reference "+read+" "+unread)

	allow("git clone licensed dest", read, "git clone -b main https://example.test/repo.git "+read)
	allow("wget licensed prefix", read, "wget --directory-prefix="+dir+" -O read.txt https://example.test/x")
	allow("chmod reference licensed", read, "chmod --reference="+read+" "+read)
}

// Options that derive a path from an option value, create a backup or change
// the working directory must not be invisible to the licence check.
func TestWriteGuardDerivedWritesFailClosed(t *testing.T) {
	dir := t.TempDir()
	read := filepath.Join(dir, "read.txt")
	dest := filepath.Join(dir, "dest")
	unread := filepath.Join(dir, "unread.txt")
	if err := os.Mkdir(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(read, []byte("seed"), 0o600); err != nil {
		t.Fatal(err)
	}
	readArgs := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cases := []struct {
		name     string
		cmd      string
		licenses []string
	}{
		{"cp parents", "cp --parents " + read + " " + unread, []string{read, unread}},
		{"mv target directory source", "mv -t " + dest + " " + unread, []string{dest}},
		{"mv backup", "mv --backup " + read + " " + read, []string{read}},
		{"install -C", "install -C " + read + " " + unread, []string{read, unread}},
		{"install -D", "install -D " + read + " " + unread, []string{read, unread}},
		{"unzip -d list mode", "unzip -d " + unread + " -l " + read, []string{read, unread}},
		{"git -C checkout", "git -C " + read + " checkout -- " + read, []string{read}},
	}
	for _, tc := range cases {
		g := &writeGuard{}
		for _, path := range tc.licenses {
			g.check("read_file", readArgs(path))
		}
		if reason, blocked := g.check("run_command", runArgs(tc.cmd)); !blocked {
			t.Errorf("%s: derived write allowed: %q", tc.name, reason)
		}
	}
}

func TestWriteGuardSchedulingSignalOption(t *testing.T) {
	targets, ok := shellWriteTargets("timeout -s KILL 5 tee /tmp/x")
	if !ok {
		t.Fatal("timeout -s command should expose tee target")
	}
	if len(targets) != 1 || targets[0] != "/tmp/x" {
		t.Fatalf("targets = %v, want [/tmp/x]", targets)
	}
}

func TestWriteGuardShellRunnerLongOptions(t *testing.T) {
	cmd := "bash --norc /tmp/script.sh"
	if !shellScriptRunnerWrites(cmd) {
		t.Fatalf("%q should be treated as a script runner write", cmd)
	}
	if targets, ok := shellWriteTargets(cmd); ok {
		t.Fatalf("%q targets = %v, want fail closed", cmd, targets)
	}
}

func TestWriteGuardGitRmMvFailClosed(t *testing.T) {
	for _, cmd := range []string{"git rm /tmp/x", "git mv /tmp/a /tmp/b"} {
		if targets, ok := shellWriteTargets(cmd); ok {
			t.Errorf("%q targets = %v, want fail closed", cmd, targets)
		}
	}
}

func TestWriteGuardModeReferenceAttached(t *testing.T) {
	targets, ok := shellWriteTargets("chmod --reference=/tmp/a /tmp/target")
	if !ok {
		t.Fatal("chmod --reference= should expose target")
	}
	if len(targets) != 1 || targets[0] != "/tmp/target" {
		t.Fatalf("targets = %v, want [/tmp/target]", targets)
	}
}

func TestWriteGuardPatchAttachedValue(t *testing.T) {
	targets, ok := shellWriteTargets("patch --input=/tmp/p /tmp/target")
	if !ok {
		t.Fatal("patch --input= should expose target")
	}
	want := []string{"/tmp/target", "/tmp/target.orig", "/tmp/target.rej", "/tmp/target.rej.orig"}
	if strings.Join(targets, ",") != strings.Join(want, ",") {
		t.Fatalf("targets = %v, want %v", targets, want)
	}
}

func TestWriteGuardBackupOptionsFailClosed(t *testing.T) {
	for _, cmd := range []string{
		"cp -b /tmp/src /tmp/dst",
		"cp --backup /tmp/src /tmp/dst",
		"cp --backup=numbered /tmp/src /tmp/dst",
		"mv -b /tmp/src /tmp/dst",
		"mv --backup /tmp/src /tmp/dst",
		"install -b /tmp/src /tmp/dst",
		"install --backup /tmp/src /tmp/dst",
	} {
		if targets, ok := shellWriteTargets(cmd); ok {
			t.Errorf("%q targets = %v, want fail closed", cmd, targets)
		}
	}
}

func TestWriteGuardDoubleQuoteBackslash(t *testing.T) {
	words := []struct {
		cmd  string
		want string
	}{
		{`tee "/tmp/a\b"`, `/tmp/a\b`},
		{`tee "/tmp/a\"b"`, `/tmp/a"b`},
		{`tee "/tmp/a\\b"`, `/tmp/a\b`},
		{"tee \"/tmp/a\\\nb\"", "/tmp/ab"},
		{"tee /tmp/a\\\nb", "/tmp/ab"},
	}
	for _, tc := range words {
		got := shellWords(tc.cmd)
		if len(got) != 2 || got[1].text != tc.want {
			t.Errorf("shellWords(%q) = %+v, want word %q", tc.cmd, got, tc.want)
		}
	}
	gotRedirect := redirectTargets(`printf x > "/tmp/a\b"`)
	if len(gotRedirect) != 1 || gotRedirect[0] != `/tmp/a\b` {
		t.Errorf("redirectTargets raw backslash = %v, want [/tmp/a\\b]", gotRedirect)
	}
	gotEscaped := redirectTargets(`printf x > "/tmp/a\"b"`)
	if len(gotEscaped) != 1 || gotEscaped[0] != `/tmp/a"b` {
		t.Errorf("redirectTargets escaped quote = %v, want [/tmp/a\"b]", gotEscaped)
	}
	t.Run("sqlite write commands fail closed", checkWriteGuardSQLiteWriteCommandsFailClosed)
	t.Run("unquoted glob and tilde user fail closed", checkWriteGuardUnquotedGlobAndTildeUserFailClosed)
}

func checkWriteGuardSQLiteWriteCommandsFailClosed(t *testing.T) {
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cases := []string{
		`sqlite3 :memory: ".output /tmp/pwn" "select 1"`,
		`sqlite3 :memory: ".once /tmp/pwn" "select 1"`,
		`sqlite3 :memory: ".save /tmp/pwn"`,
		`sqlite3 :memory: ".shell touch /tmp/pwn"`,
		`sqlite3 :memory: "VACUUM INTO '/tmp/pwn'"`,
		`sqlite3 :memory: "ATTACH DATABASE '/tmp/pwn' AS x"`,
		`sqlite3 -cmd ".output /tmp/pwn" :memory: "select 1"`,
	}
	for _, cmd := range cases {
		g := newWriteGuard()
		if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Fatalf("%q allowed unchecked: reason=%q", cmd, reason)
		}
	}
	g := newWriteGuard()
	if reason, blocked := g.check("run_command", runArgs(`sqlite3 :memory: "select 1"`)); blocked {
		t.Fatalf("read-only in-memory sqlite3 blocked: %q", reason)
	}
}

func checkWriteGuardUnquotedGlobAndTildeUserFailClosed(t *testing.T) {
	readArgs := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, c := range []struct{ read, cmd string }{
		{"/tmp/*", "tee /tmp/*"},
		{"/tmp/file?", "tee /tmp/file?"},
		{"/tmp/[ab]", "tee /tmp/[ab]"},
		{"~root/x", "tee ~root/x"},
	} {
		g := newWriteGuard()
		g.check("read_file", readArgs(c.read))
		if reason, blocked := g.check("run_command", runArgs(c.cmd)); !blocked {
			t.Fatalf("read %q + %q allowed unchecked: reason=%q", c.read, c.cmd, reason)
		}
	}
	if p := rawPath("~root/x"); p != "" {
		t.Fatalf("~user path licensed as %q", p)
	}
	for _, body := range []string{"tee >~root/x", "cat <~root/x", "A=~root/x tee out", "echo :~root/x",
		`echo "don't"; tee /tmp/*`, `echo "don't" ~root/x`} {
		if !shellGuardExpansion(body) {
			t.Fatalf("unquoted tilde expansion after operator not caught: %q", body)
		}
	}
	if shellGuardExpansion(`echo "don't *"`) {
		t.Fatal("quoted glob inside double quotes flagged as expansion")
	}
}

func TestWriteGuardRsyncWriterOptionsAreTargets(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	dest := filepath.Join(dir, "dest.txt")
	target := filepath.Join(dir, "writer.out")
	readArgs := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	options := []string{"--log-file", "--partial-dir", "--temp-dir", "--backup-dir", "--write-batch", "--only-write-batch"}
	for _, opt := range options {
		for _, form := range []string{opt + "=" + target, opt + " " + target} {
			cmd := "rsync -a " + src + " " + dest + " " + form
			g := &writeGuard{}
			g.check("read_file", readArgs(src))
			g.check("read_file", readArgs(dest))
			if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
				t.Fatalf("%q: unread writer target allowed: %q", cmd, reason)
			}
			licensed := &writeGuard{}
			licensed.check("read_file", readArgs(src))
			licensed.check("read_file", readArgs(dest))
			licensed.check("read_file", readArgs(target))
			if reason, blocked := licensed.check("run_command", runArgs(cmd)); blocked {
				t.Fatalf("%q: read-licensed writer target blocked: %q", cmd, reason)
			}
		}
		cmd := "rsync -a " + src + " " + filepath.Join(dir, "unread-dest") + " " + opt + " " + dest
		g := &writeGuard{}
		g.check("read_file", readArgs(src))
		g.check("read_file", readArgs(dest))
		if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Fatalf("%q: writer value shifted destination: %q", cmd, reason)
		}
	}
	for _, cmd := range []string{
		"rsync -a --backup " + src + " " + dest,
		"rsync -a --backup=numbered " + src + " " + dest,
		"rsync -a -b " + src + " " + dest,
		"rsync -ab " + src + " " + dest,
		"rsync -a --backup-dir=rel " + src + " " + dest,
		"rsync -a --backup-dir rel " + src + " " + dest,
		"rsync -a --partial-dir=rel " + src + " " + dest,
		"rsync -a --partial-dir rel " + src + " " + dest,
		"rsync -a --temp-dir=rel " + src + " " + dest,
		"rsync -a --temp-dir rel " + src + " " + dest,
	} {
		if targets, ok := shellWriteTargets(cmd); ok {
			t.Fatalf("%q: targets = %v, want fail closed", cmd, targets)
		}
		g := &writeGuard{}
		g.check("read_file", readArgs(src))
		g.check("read_file", readArgs(dest))
		g.check("read_file", readArgs(dest+"~"))
		g.check("read_file", readArgs(filepath.Join(dir, "rel")))
		if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Fatalf("%q: fail-closed rsync option allowed: %q", cmd, reason)
		}
	}
}

func TestWriteGuardTarExtractAfterArchiveOption(t *testing.T) {
	dir := t.TempDir()
	arc := filepath.Join(dir, "a.tar")
	readArgs := func(path string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"path": path})
		return b
	}
	runArgs := func(cmd string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"command": cmd})
		return b
	}
	licensed := &writeGuard{}
	licensed.check("read_file", readArgs(arc))
	if reason, blocked := licensed.check("run_command", runArgs("tar -f "+arc+" -x")); !blocked {
		t.Fatalf("tar extract after -f allowed: %q", reason)
	}
	if reason, blocked := licensed.check("run_command", runArgs("tar --extrac -f "+arc)); !blocked {
		t.Fatalf("abbreviated tar extract allowed: %q", reason)
	}
	if reason, blocked := licensed.check("run_command", runArgs("tar -f "+arc+" -t")); blocked {
		t.Fatalf("tar list after -f blocked: %q", reason)
	}
}

func TestWriteGuardLongOptionAbbreviationsFailClosed(t *testing.T) {
	dir := t.TempDir()
	read := filepath.Join(dir, "read.txt")
	unread := filepath.Join(dir, "unread.txt")
	arc := filepath.Join(dir, "arc.tar")
	readArgs := func(path string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"path": path})
		return b
	}
	runArgs := func(cmd string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"command": cmd})
		return b
	}
	for _, cmd := range []string{
		"patch --outp=" + unread + " " + read,
		"sed --in-plac s/a/b/ " + read,
		"cp --target-d=" + unread + " " + read,
		"mv --target-d=" + unread + " " + read,
		"install --target-d=" + unread + " " + read,
		"wget --directory-pref=" + dir + " -O " + read + " https://example.test/x",
		"sort --out=" + unread + " " + read,
		"tar --extrac -f " + arc,
	} {
		g := &writeGuard{}
		g.check("read_file", readArgs(read))
		g.check("read_file", readArgs(arc))
		if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Fatalf("%q: abbreviated long option allowed: %q", cmd, reason)
		}
	}
}

func TestWriteGuardRsyncReadBatchSingleOperand(t *testing.T) {
	dir := t.TempDir()
	batch := filepath.Join(dir, "batch")
	dest := filepath.Join(dir, "dest")
	readArgs := func(path string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"path": path})
		return b
	}
	runArgs := func(cmd string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"command": cmd})
		return b
	}
	g := &writeGuard{}
	g.check("read_file", readArgs(batch))
	if reason, blocked := g.check("run_command", runArgs("rsync -a --read-batch="+batch+" "+dest)); !blocked {
		t.Fatalf("single-operand read-batch to unread dest allowed: %q", reason)
	}
	if reason, blocked := g.check("run_command", runArgs("rsync -a --read-batch="+batch)); !blocked {
		t.Fatalf("read-batch without destination allowed: %q", reason)
	}
	g.check("read_file", readArgs(dest))
	if reason, blocked := g.check("run_command", runArgs("rsync -a --read-batch="+batch+" "+dest)); blocked {
		t.Fatalf("licensed read-batch destination blocked: %q", reason)
	}
}

func TestWriteGuardRsyncAbbreviationsFailClosed(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	dest := filepath.Join(dir, "dest.txt")
	target := filepath.Join(dir, "writer.out")
	readArgs := func(path string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"path": path})
		return b
	}
	runArgs := func(cmd string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"command": cmd})
		return b
	}
	for _, cmd := range []string{
		"rsync -a --remove-source-f " + src + " " + dest,
		"rsync -a " + src + " " + dest + " --write-b=" + target,
		"rsync -a " + src + " " + dest + " --only-w=" + target,
		"rsync -a " + src + " " + dest + " --backup-d=" + target,
		"rsync -a " + src + " " + dest + " --partial-d=" + target,
		"rsync -a " + src + " " + dest + " --temp-d=" + target,
		"rsync -a " + src + " " + dest + " --log-fi=" + target,
	} {
		g := &writeGuard{}
		g.check("read_file", readArgs(src))
		g.check("read_file", readArgs(dest))
		g.check("read_file", readArgs(target))
		if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Fatalf("%q: abbreviated rsync option allowed: %q", cmd, reason)
		}
	}
}

func TestWriteGuardRsyncTrailingValueOptionsDoNotShiftDestination(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	unread := filepath.Join(dir, "unread-dest.txt")
	optVal := filepath.Join(dir, "optval.txt")
	readArgs := func(path string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"path": path})
		return b
	}
	runArgs := func(cmd string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"command": cmd})
		return b
	}
	for _, cmd := range []string{
		"rsync -a " + src + " " + unread + " --suffix " + optVal,
		"rsync -a " + src + " " + unread + " --exclude-from " + optVal,
		"rsync -a " + src + " " + unread + " --exclude-f " + optVal,
		"rsync -a " + src + " " + unread + " --max-size " + optVal,
	} {
		g := &writeGuard{}
		g.check("read_file", readArgs(src))
		g.check("read_file", readArgs(optVal))
		if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Fatalf("%q: trailing option shifted unread destination: %q", cmd, reason)
		}
	}
}

func TestWriteGuardCopyLongValueOptionsDoNotShiftDestination(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	dest := filepath.Join(dir, "dest.txt")
	unread := filepath.Join(dir, "unread.txt")
	optVal := filepath.Join(dir, "optval.txt")
	readArgs := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	options := []struct{ util, opt string }{
		{"cp", "--suffix"},
		{"mv", "--suffix"},
		{"install", "--suffix"},
		{"install", "--mode"},
		{"install", "--owner"},
		{"install", "--group"},
	}
	for _, o := range options {
		for _, cmd := range []string{
			o.util + " " + o.opt + " " + optVal + " " + src + " " + unread,
			o.util + " " + src + " " + unread + " " + o.opt + " " + optVal,
			o.util + " " + src + " " + unread + " " + o.opt + "=" + optVal,
		} {
			g := &writeGuard{}
			g.check("read_file", readArgs(src))
			g.check("read_file", readArgs(optVal))
			if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
				t.Fatalf("%q: unread destination allowed: %q", cmd, reason)
			}
			licensed := &writeGuard{}
			licensed.check("read_file", readArgs(src))
			licensed.check("read_file", readArgs(optVal))
			licensed.check("read_file", readArgs(dest))
			okCmd := o.util + " " + src + " " + dest + " " + o.opt + " " + optVal
			if reason, blocked := licensed.check("run_command", runArgs(okCmd)); blocked {
				t.Fatalf("%q: read-licensed destination blocked: %q", okCmd, reason)
			}
		}
	}
}

func TestWriteGuardOptionalLongOptionsDoNotHideTargets(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	unread := filepath.Join(dir, "unread.txt")
	arc := filepath.Join(dir, "arc.tar")
	diff := filepath.Join(dir, "change.diff")
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	readArgs := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, cmd := range []string{
		"tar --backup -x -f " + arc,
		"tar --atime-preserve -x -f " + arc,
		"tar -cf " + arc + " --remove-files " + unread,
		"cp " + src + " --reflink " + unread,
		"cp " + src + " --preserve " + unread,
		"cp " + src + " --update " + unread,
		"mv " + src + " --update " + unread,
		"mv " + src + " --context " + unread,
		"install " + src + " --context " + unread,
		"cp " + src + " --reflink=auto " + unread,
		"patch --ifdef SYM < " + diff,
		"patch --quoting-style shell < " + diff,
		"patch --reject-format context < " + diff,
		"patch --read-only ignore < " + diff,
	} {
		g := &writeGuard{}
		g.check("read_file", readArgs(src))
		g.check("read_file", readArgs(arc))
		g.check("read_file", readArgs(diff))
		for _, opt := range []string{"SYM", "shell", "context", "ignore"} {
			g.check("read_file", readArgs(opt))
		}
		if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Fatalf("%q: unread target allowed: %q", cmd, reason)
		}
	}
	g := &writeGuard{}
	g.check("read_file", readArgs(arc))
	if reason, blocked := g.check("run_command", runArgs("tar --backup -tf "+arc)); blocked {
		t.Fatalf("tar listing with optional arg blocked: %q", reason)
	}
	g = &writeGuard{}
	g.check("read_file", readArgs(src))
	g.check("read_file", readArgs(unread))
	if reason, blocked := g.check("run_command", runArgs("cp "+src+" --preserve "+unread)); blocked {
		t.Fatalf("read-licensed cp destination blocked: %q", reason)
	}
	g = &writeGuard{}
	g.check("read_file", readArgs(unread))
	if reason, blocked := g.check("run_command", runArgs("patch --ifdef SYM "+unread)); !blocked {
		t.Fatalf("patch with unlicensed companion paths allowed: %q", reason)
	}
	g.check("read_file", readArgs(unread+".orig"))
	g.check("read_file", readArgs(unread+".rej"))
	g.check("read_file", readArgs(unread+".rej.orig"))
	if reason, blocked := g.check("run_command", runArgs("patch --ifdef SYM "+unread)); blocked {
		t.Fatalf("read-licensed explicit patch target blocked: %q", reason)
	}
}

func TestWriteGuardShadowedCurlOpensslWgetTargets(t *testing.T) {
	dir := t.TempDir()
	read := filepath.Join(dir, "read.txt")
	unread := filepath.Join(dir, "unread.txt")
	script := filepath.Join(dir, "config.txt")
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	readArgs := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, cmd := range []string{
		"curl --config " + script,
		"curl --config=" + script,
		"curl -K " + script,
		"curl -K" + script,
		"curl -sK " + script,
		"curl --stderr " + unread + " https://example.test/x",
		"curl --stderr=" + unread + " https://example.test/x",
		"openssl req -new -key " + read + " -out " + unread,
		"openssl req -new -key " + read + " -out=" + unread,
		"openssl genrsa -keyout " + unread + " 2048",
		"openssl genrsa -keyout=" + unread + " 2048",
		"openssl req -new -key " + read + " -writerand " + unread,
		"openssl req -new -key " + read + " -writerand=" + unread,
		"openssl s_client -connect example.test:443 -sess_out " + unread,
		"openssl s_client -connect example.test:443 -sess_out=" + unread,
		"openssl s_client -connect example.test:443 -keylogfile " + unread,
		"openssl s_client -connect example.test:443 -keylogfile=" + unread,
		"openssl s_client -connect example.test:443 -msgfile " + unread,
		"openssl s_client -connect example.test:443 -msgfile=" + unread,
		"wget --save-cookies " + unread + " -O " + read + " https://example.test/x",
		"wget --save-cookies=" + unread + " -O " + read + " https://example.test/x",
		"wget --hsts-file " + unread + " -O " + read + " https://example.test/x",
		"wget --hsts-file=" + unread + " -O " + read + " https://example.test/x",
		"wget --warc-file " + unread + " -O " + read + " https://example.test/x",
		"wget --warc-file=" + unread + " -O " + read + " https://example.test/x",
		"wget -e output_document=" + unread + " https://example.test/x",
		"wget -eoutput_document=" + unread + " https://example.test/x",
		"wget --execute=output_document=" + unread + " https://example.test/x",
		"wget --config " + script,
		"wget --config=" + script,
	} {
		g := &writeGuard{}
		g.check("read_file", readArgs(read))
		g.check("read_file", readArgs(script))
		if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Fatalf("%q: write target allowed: %q", cmd, reason)
		}
	}
	g := &writeGuard{}
	g.check("read_file", readArgs(read))
	if reason, blocked := g.check("run_command", runArgs("curl --stderr "+read+" https://example.test/x")); blocked {
		t.Fatalf("read-licensed curl stderr blocked: %q", reason)
	}
	g = &writeGuard{}
	g.check("read_file", readArgs(read))
	if reason, blocked := g.check("run_command", runArgs("openssl genrsa -writerand "+read+" -out "+read+" 2048")); blocked {
		t.Fatalf("read-licensed openssl outputs blocked: %q", reason)
	}
	g = &writeGuard{}
	g.check("read_file", readArgs(read))
	warc := filepath.Join(dir, "capture.warc.gz")
	g.check("read_file", readArgs(warc))
	if reason, blocked := g.check("run_command", runArgs("wget --save-cookies "+read+" --warc-file "+warc+" -O "+read+" https://example.test/x")); blocked {
		t.Fatalf("read-licensed wget outputs blocked: %q", reason)
	}
	checkWriteGuardRound6Findings(t)
}

func TestWriteGuardCaseInsensitiveArgumentKeys(t *testing.T) {
	unread := filepath.Join(t.TempDir(), "unread.txt")
	for _, args := range []string{
		`{"Command":"tee ` + unread + `"}`,
		`{"CMD":"tee ` + unread + `"}`,
		`{"Text":"tee ` + unread + `"}`,
	} {
		paths, writes := writePathsForTool("bash", json.RawMessage(args))
		if !writes || len(paths) == 0 {
			t.Fatalf("writePathsForTool(bash,%s) = %v,%v; want write target", args, paths, writes)
		}
		g := newWriteGuard()
		if reason, blocked := g.check("bash", json.RawMessage(args)); !blocked {
			t.Fatalf("guard.check(bash,%s) allowed: %q", args, reason)
		}
	}
	dup := `{"command":"echo ok","Command":"tee ` + unread + `"}`
	if !ambiguousWriteArgsForTool("bash", json.RawMessage(dup)) {
		t.Fatalf("ambiguousWriteArgsForTool(bash,%s) = false; duplicate case keys must fail closed", dup)
	}
	if reason, blocked := newWriteGuard().check("bash", json.RawMessage(dup)); !blocked {
		t.Fatalf("guard.check(bash,%s) allowed duplicate case keys: %q", dup, reason)
	}
	body, ok := writeContent(json.RawMessage(`{"Content":"payload"}`))
	if !ok || body != "payload" {
		t.Fatalf("writeContent(Content) = %q,%v; want payload", body, ok)
	}
	if ambiguousWriteArgsForTool("write_file", json.RawMessage(`{"Path":"/tmp/a","Content":"x"}`)) {
		t.Fatal("single case-variant path/body flagged ambiguous")
	}
	g := newWriteGuard()
	if reason, blocked := g.check("write_file", json.RawMessage(`{"Path":"`+unread+`","Content":"x"}`)); !blocked {
		t.Fatalf("write_file with case-variant keys allowed: %q", reason)
	}
}

func checkWriteGuardRound6Findings(t *testing.T) {
	dir := t.TempDir()
	unread := filepath.Join(dir, "unread.txt")
	read := filepath.Join(dir, "read.txt")
	runCmd := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	readArgs := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	writeArgs := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path, "content": "ok"})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	blockedCmd := func(t *testing.T, g *writeGuard, cmd string) {
		t.Helper()
		if reason, blocked := g.check("run_command", runCmd(cmd)); !blocked {
			t.Fatalf("%q: write target allowed: %q", cmd, reason)
		}
	}
	allowedCmd := func(t *testing.T, g *writeGuard, cmd string) {
		t.Helper()
		if reason, blocked := g.check("run_command", runCmd(cmd)); blocked {
			t.Fatalf("%q: read-licensed command blocked: %q", cmd, reason)
		}
	}

	t.Run("shell control keywords hide commands", func(t *testing.T) {
		cmds := []string{
			"if true; then tee " + unread + "; fi",
			"while true; do tee " + unread + "; break; done",
			"case x in x) tee " + unread + ";; esac",
		}
		for _, cmd := range cmds {
			if _, ok := shellWriteTargets(cmd); !ok {
				t.Fatalf("%q: targets not exposed", cmd)
			}
			blockedCmd(t, &writeGuard{}, cmd)
			g := &writeGuard{}
			g.check("read_file", readArgs(unread))
			allowedCmd(t, g, cmd)
		}
	})

	t.Run("failed read does not license write", func(t *testing.T) {
		g := &writeGuard{}
		g.inspectID("n:1", "read_file", readArgs(unread)).commit()
		if reason, blocked := g.check("write_file", writeArgs(unread)); !blocked {
			t.Fatalf("pending read licensed write before success: %q", reason)
		}
		g.resolveRead("n:1", []byte(`{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"no such file"}],"isError":true}}`))
		if reason, blocked := g.check("write_file", writeArgs(unread)); !blocked {
			t.Fatalf("isError read licensed write: %q", reason)
		}
		g = &writeGuard{}
		g.inspectID("n:2", "read_file", readArgs(unread)).commit()
		g.resolveRead("n:2", []byte(`{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"ENOENT"}}`))
		if reason, blocked := g.check("write_file", writeArgs(unread)); !blocked {
			t.Fatalf("error read licensed write: %q", reason)
		}
		g = &writeGuard{}
		g.inspectID("s:ok", "read_file", readArgs(unread)).commit()
		g.resolveRead("s:ok", []byte(`{"jsonrpc":"2.0","id":"ok","result":{"content":[]}}`))
		if reason, blocked := g.check("write_file", writeArgs(unread)); blocked {
			t.Fatalf("successful read did not license write: %q", reason)
		}
		g = &writeGuard{}
		g.inspectID("dup", "read_file", readArgs(unread)).commit()
		g.inspectID("dup", "read_file", readArgs(read)).commit()
		g.resolveRead("dup", []byte(`{"jsonrpc":"2.0","id":"dup","result":{"content":[]}}`))
		if reason, blocked := g.check("write_file", writeArgs(unread)); !blocked {
			t.Fatalf("duplicate-id read licensed write: %q", reason)
		}
		g = &writeGuard{}
		g.check("read_file", readArgs(read))
		g.inspectID("dup2", "read_file", readArgs(unread)).commit()
		g.inspectID("dup2", "read_file", readArgs(read)).commit()
		g.resolveRead("dup2", []byte(`{"jsonrpc":"2.0","id":"dup2","result":{"content":[]}}`))
		if reason, blocked := g.check("write_file", writeArgs(unread)); !blocked {
			t.Fatalf("duplicate-id already-licensed read licensed write: %q", reason)
		}
		g = &writeGuard{}
		g.check("read_file", readArgs(read))
		g.inspectID("dup3", "read_file", readArgs(read)).commit()
		g.inspectID("dup3", "read_file", readArgs(unread)).commit()
		g.resolveRead("dup3", []byte(`{"jsonrpc":"2.0","id":"dup3","result":{"content":[]}}`))
		if reason, blocked := g.check("write_file", writeArgs(unread)); !blocked {
			t.Fatalf("duplicate-id already-licensed first read licensed write: %q", reason)
		}
		g = &writeGuard{}
		g.inspectID("srv", "read_file", readArgs(unread)).commit()
		g.resolveRead("srv", []byte(`{"jsonrpc":"2.0","id":"srv","method":"sampling/createMessage","params":{}}`))
		g.resolveRead("srv", []byte(`{"jsonrpc":"2.0","id":"srv","result":{"content":[]}}`))
		if reason, blocked := g.check("write_file", writeArgs(unread)); blocked {
			t.Fatalf("server-request id collision discarded read license: %q", reason)
		}
		g = &writeGuard{}
		g.inspectID("n:3", "read_file", readArgs(unread)).commit()
		g.resolveRead("n:3", []byte(`{"jsonrpc":"2.0","id":3,"result":{"content":[]}}`))
		g.inspectID("n:4", "read_file", readArgs(unread)).commit()
		g.resolveRead("n:4", nil)
		if reason, blocked := g.check("write_file", writeArgs(unread)); blocked {
			t.Fatalf("failed reread revoked earlier license: %q", reason)
		}
		g = &writeGuard{}
		g.inspectID("", "read_file", readArgs(unread)).commit()
		if reason, blocked := g.check("write_file", writeArgs(unread)); !blocked {
			t.Fatalf("notification read licensed write: %q", reason)
		}
	})

	t.Run("env split-string and sudo flags", func(t *testing.T) {
		for _, cmd := range []string{
			"env -S tee " + unread,
			"env -Stee " + unread,
			"env --split-string=tee " + unread,
			"env --split-string tee " + unread,
			"env --split-str=tee " + unread,
			"env --s=tee " + unread,
			"env --split-str " + read + " tee " + unread,
			"sudo -A tee " + unread,
			"sudo -P tee " + unread,
			"sudo -AP tee " + unread,
			"sudo -Au root tee " + unread,
			"sudo -Auroot tee " + unread,
			"env -iu PATH tee " + unread,
			"env -iuPATH tee " + unread,
		} {
			blockedCmd(t, &writeGuard{}, cmd)
		}
		g := &writeGuard{}
		g.check("read_file", readArgs(read))
		allowedCmd(t, g, "sudo -u root tee "+read)
	})

	t.Run("zip -c is a write", func(t *testing.T) {
		archive := filepath.Join(dir, "out.zip")
		src := filepath.Join(dir, "src.txt")
		cmd := "zip -c " + archive + " " + src
		targets, ok := shellWriteTargets(cmd)
		if !ok || len(targets) == 0 || targets[0] != archive {
			t.Fatalf("zip -c targets = %v,%v; want archive first", targets, ok)
		}
		blockedCmd(t, &writeGuard{}, cmd)
		g := &writeGuard{}
		g.check("read_file", readArgs(archive))
		g.check("read_file", readArgs(src))
		allowedCmd(t, g, cmd)
		allowedCmd(t, &writeGuard{}, "zip -l "+unread)
	})

	t.Run("openssl outfile options", func(t *testing.T) {
		for _, cmd := range []string{
			"openssl ocsp -issuer " + read + " -cert " + read + " -reqout " + unread,
			"openssl ocsp -issuer " + read + " -cert " + read + " -reqout=" + unread,
			"openssl ocsp -issuer " + read + " -cert " + read + " -respout " + unread,
			"openssl cms -certsout " + unread,
			"openssl cms -certsout=" + unread,
			"openssl genpkey -outpubkey " + unread,
			"openssl genpkey -outpubkey=" + unread,
			"openssl pkeyutl -secret " + unread,
			"openssl pkeyutl -secret=" + unread,
			"openssl ca -outdir " + dir,
			"openssl ca -outdir=" + dir,
		} {
			blockedCmd(t, &writeGuard{}, cmd)
		}
		g := &writeGuard{}
		g.check("read_file", readArgs(unread))
		allowedCmd(t, g, "openssl ocsp -issuer "+read+" -cert "+read+" -reqout "+unread)
	})

	t.Run("tar dashless clusters", func(t *testing.T) {
		archive := filepath.Join(dir, "out.tar")
		src := filepath.Join(dir, "src.txt")
		blockedCmd(t, &writeGuard{}, "tar cfv "+archive+" "+src)
		g := &writeGuard{}
		g.check("read_file", readArgs(archive))
		allowedCmd(t, g, "tar cfv "+archive+" "+src)
		blockedCmd(t, &writeGuard{}, "tar xf "+archive)
	})

	t.Run("sqlite memory dot writes", func(t *testing.T) {
		for _, dot := range []string{".backup", ".open", ".clone", ".restore", ".save", ".shell", ".system", ".output", ".once", ".import", ".log", ".load", ".read"} {
			blockedCmd(t, &writeGuard{}, `sqlite3 :memory: "`+dot+` `+unread+`"`)
		}
		blockedCmd(t, &writeGuard{}, `sqlite3 `+unread+` "select 1;"`)
		allowedCmd(t, &writeGuard{}, `sqlite3 :memory: ".tables"`)
	})

	t.Run("zip list with extra operand writes archive", func(t *testing.T) {
		archive := filepath.Join(dir, "list.zip")
		src := filepath.Join(dir, "list-src.txt")
		cmd := "zip -l " + archive + " " + src
		blockedCmd(t, &writeGuard{}, cmd)
		targets, ok := shellWriteTargets(cmd)
		if !ok || len(targets) == 0 || targets[0] != archive {
			t.Fatalf("zip -l targets = %v,%v; want archive first", targets, ok)
		}
		g := &writeGuard{}
		g.check("read_file", readArgs(archive))
		blockedCmd(t, g, cmd)
		g.check("read_file", readArgs(src))
		allowedCmd(t, g, cmd)
	})

	t.Run("patch reject files", func(t *testing.T) {
		target := filepath.Join(dir, "target.txt")
		if err := os.WriteFile(target, []byte("old\n"), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := "patch " + target + " < " + read
		g := &writeGuard{}
		g.inspectID("patch-read", "read_file", readArgs(target)).commit()
		g.resolveRead("patch-read", []byte(`{"jsonrpc":"2.0","id":"patch-read","result":{"content":[]}}`))
		blockedCmd(t, g, cmd)
		for _, suffix := range []string{".orig", ".rej", ".rej.orig"} {
			aux := target + suffix
			blockedCmd(t, g, cmd)
			id := "patch-aux" + suffix
			g.inspectID(id, "read_file", readArgs(aux)).commit()
			g.resolveRead(id, []byte(`{"jsonrpc":"2.0","id":"`+id+`","result":{"content":[]}}`))
		}
		allowedCmd(t, g, cmd)
		dry := &writeGuard{}
		dry.check("read_file", readArgs(unread))
		allowedCmd(t, dry, "patch --dry-run "+unread)
		allowedCmd(t, dry, "patch "+unread+" --dry-run")
	})

	t.Run("leading redirection does not hide writer", func(t *testing.T) {
		blockedCmd(t, &writeGuard{}, "< "+read+" tee "+unread)
		blockedCmd(t, &writeGuard{}, "2>/dev/null tee "+unread)
		blockedCmd(t, &writeGuard{}, "tee > "+read+" "+unread)
		allowedCmd(t, &writeGuard{}, "< "+read+" cat")
	})
}

func TestWriteGuardRound7Findings(t *testing.T) {
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	readArgs := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	blockedCmd := func(t *testing.T, cmd string) {
		t.Helper()
		if reason, blocked := newWriteGuard().check("run_command", runArgs(cmd)); !blocked {
			t.Fatalf("%q: write allowed: %q", cmd, reason)
		}
	}
	allowedCmd := func(t *testing.T, g *writeGuard, cmd string) {
		t.Helper()
		if reason, blocked := g.check("run_command", runArgs(cmd)); blocked {
			t.Fatalf("%q: refused: %q", cmd, reason)
		}
	}

	t.Run("duplicate id across methods cannot resolve pending read", func(t *testing.T) {
		_ = audCEnv(t)
		unread := filepath.Join(t.TempDir(), "unread.txt")
		readFrame := audCFrame(t, 1, "read_file", `{"path":`+strconv.Quote(unread)+`}`)
		d := newDecisionBridge()
		if out, blocked := d.enforcingGate(readFrame); blocked {
			t.Fatalf("read refused: %s", out)
		}
		if out, blocked := d.enforcingGate([]byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)); blocked {
			t.Fatalf("ping refused: %s", out)
		}
		resp := []byte(`{"jsonrpc":"2.0","id":1,"result":{}}`)
		d.guard.resolveRead(responseIDKey(resp), resp)
		out, blocked := d.enforcingGate(audCFrame(t, 2, "write_file",
			`{"path":`+strconv.Quote(unread)+`,"content":"ok"}`))
		if !blocked || !strings.Contains(string(out), "never touched") {
			t.Fatalf("duplicate id licensed write: blocked=%v wire=%s", blocked, out)
		}
	})

	t.Run("earlier in-flight id keeps later read unlicensed", func(t *testing.T) {
		_ = audCEnv(t)
		unread := filepath.Join(t.TempDir(), "unread.txt")
		d := newDecisionBridge()
		if out, blocked := d.enforcingGate([]byte(`{"jsonrpc":"2.0","id":7,"method":"ping"}`)); blocked {
			t.Fatalf("ping refused: %s", out)
		}
		if out, blocked := d.enforcingGate(audCFrame(t, 7, "read_file",
			`{"path":`+strconv.Quote(unread)+`}`)); blocked {
			t.Fatalf("read refused: %s", out)
		}
		resp := []byte(`{"jsonrpc":"2.0","id":7,"result":{}}`)
		d.guard.resolveRead(responseIDKey(resp), resp)
		out, blocked := d.enforcingGate(audCFrame(t, 8, "write_file",
			`{"path":`+strconv.Quote(unread)+`,"content":"ok"}`))
		if !blocked || !strings.Contains(string(out), "never touched") {
			t.Fatalf("in-flight collision licensed write: blocked=%v wire=%s", blocked, out)
		}
	})

	t.Run("sqlite multiline dots and tab-separated keywords fail closed", func(t *testing.T) {
		for _, cmd := range []string{
			"sqlite3 :memory: \"select 1;\n.output /tmp/pwn\"",
			"sqlite3 :memory: \"select 1;\n.once /tmp/pwn\"",
			"sqlite3 :memory: \"select 1;\n.shell touch /tmp/pwn\"",
			"sqlite3 :memory: \"ATTACH\t'/tmp/pwn' AS x\"",
			"sqlite3 :memory: \"CREATE\tTABLE x(a)\"",
		} {
			blockedCmd(t, cmd)
		}
	})

	t.Run("tar mode-like operand does not disable archive check", func(t *testing.T) {
		unread := filepath.Join(t.TempDir(), "unread.tar")
		cmd := "tar cfv " + unread + " tmp"
		targets, ok := shellWriteTargets(cmd)
		if !ok || len(targets) != 1 || targets[0] != unread {
			t.Fatalf("%q targets = %v,%v; want [%s]", cmd, targets, ok, unread)
		}
		blockedCmd(t, cmd)
	})

	t.Run("sqlite file functions fail closed", func(t *testing.T) {
		for _, cmd := range []string{
			"sqlite3 :memory: \"select writefile('/tmp/pwn','x')\"",
			"sqlite3 :memory: \"select edit('/tmp/pwn')\"",
			"sqlite3 :memory: \"select load_extension('/tmp/lib.so')\"",
		} {
			blockedCmd(t, cmd)
		}
		allowedCmd(t, newWriteGuard(), "sqlite3 :memory: \".tables\"")
	})

	t.Run("compressor derived outputs need licence", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "f.txt")
		gz := src + ".gz"
		g := newWriteGuard()
		g.check("read_file", readArgs(src))
		blockedCmdWith := func(cmd string) {
			t.Helper()
			if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
				t.Fatalf("%q with unread derived output allowed: %q", cmd, reason)
			}
		}
		blockedCmdWith("gzip -f " + src)
		g.check("read_file", readArgs(gz))
		allowedCmd(t, g, "gzip -f "+src)
		allowedCmd(t, g, "gzip -df "+gz)
		g2 := newWriteGuard()
		g2.check("read_file", readArgs(gz))
		if reason, blocked := g2.check("run_command", runArgs("gzip -df "+gz)); !blocked {
			t.Fatalf("gunzip with unread derived output allowed: %q", reason)
		}
		blockedCmd(t, "gzip -S .z "+src)
		blockedCmd(t, "gunzip "+src)
	})

	t.Run("zip move stdin list fails closed", func(t *testing.T) {
		for _, cmd := range []string{
			"zip -q -m move.zip -@",
			"zip -qm move.zip -@",
			"zip --move move.zip -@",
		} {
			blockedCmd(t, cmd)
		}
	})

	t.Run("wrapper positional operands and edit modes", func(t *testing.T) {
		for _, cmd := range []string{
			"chrt 1 tee /tmp/unread",
			"taskset 0x1 tee /tmp/unread",
			"sudo -e /tmp/unread",
			"sudo --edit /tmp/unread",
			"sudo -Ae /tmp/unread",
			"sudoedit /tmp/unread",
		} {
			blockedCmd(t, cmd)
		}
	})

	t.Run("client responses do not fill in-flight table", func(t *testing.T) {
		d := newDecisionBridge()
		for i := 0; i < 1100; i++ {
			frame := []byte(`{"jsonrpc":"2.0","id":` + strconv.Itoa(i) + `,"result":{}}`)
			if out, blocked := d.enforcingGate(frame); blocked {
				t.Fatalf("response %d blocked: %s", i, out)
			}
		}
		if len(d.guard.inflight) != 0 {
			t.Fatalf("response frames filled in-flight table: %d entries", len(d.guard.inflight))
		}
	})

	t.Run("round 8 wrapper and list options", func(t *testing.T) {
		unread := filepath.Join(t.TempDir(), "unread.txt")
		for _, cmd := range []string{
			"taskset -c 0 tee " + unread,
			"taskset --cpu-list 0 tee " + unread,
			"taskset --cpu-list=0 tee " + unread,
			"taskset -a 0x1 tee " + unread,
			"chrt -i 0 tee " + unread,
			"chrt -o 0 tee " + unread,
			"chrt --fifo 0 tee " + unread,
		} {
			blockedCmd(t, cmd)
		}
		g := newWriteGuard()
		g.check("read_file", readArgs(unread))
		allowedCmd(t, g, "taskset -c 0 tee "+unread)
		allowedCmd(t, g, "chrt -i 0 tee "+unread)
	})

	t.Run("round 8 shell arrays stay argv", func(t *testing.T) {
		unread := filepath.Join(t.TempDir(), "unread.txt")
		arrayArgs := func(items ...any) json.RawMessage {
			b, err := json.Marshal(map[string]any{"argv": items})
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
		if reason, blocked := newWriteGuard().check("run_command", arrayArgs("bash", "/tmp/script.sh")); !blocked {
			t.Fatalf("bash script array allowed: %q", reason)
		}
		if reason, blocked := newWriteGuard().check("run_command", arrayArgs("sh", "-c", "tee "+unread)); !blocked {
			t.Fatalf("sh -c array allowed: %q", reason)
		}
		first := "/tmp/read;licensed"
		cmd := "tee " + first
		if reason, blocked := newWriteGuard().check("run_command", arrayArgs("tee", first+";"+unread)); !blocked {
			t.Fatalf("array operand split into literal write allowed: %q", reason)
		}
		g := newWriteGuard()
		g.check("read_file", readArgs(strings.TrimPrefix(cmd, "tee ")))
		if reason, blocked := g.check("run_command", runArgs("tee "+first+";"+unread)); !blocked {
			t.Fatalf("shell-form semicolon command not split: %q", reason)
		}
	})

	t.Run("round 8 sqlite init cmd and comments", func(t *testing.T) {
		for _, cmd := range []string{
			"sqlite3 -init /tmp/evil.sql :memory:",
			"sqlite3 -init=/tmp/evil.sql :memory:",
			"sqlite3 -cmd '.shell touch /tmp/x' :memory:",
			`sqlite3 :memory: "SELECT '--'; ATTACH '/tmp/x' AS x"`,
			`sqlite3 :memory: "SELECT '/*'; CREATE TABLE x(y)"`,
		} {
			blockedCmd(t, cmd)
		}
	})

	t.Run("round 8 install directory and recursive modes", func(t *testing.T) {
		dir := t.TempDir()
		read := filepath.Join(dir, "read.txt")
		dirA := filepath.Join(dir, "inst-a")
		dirB := filepath.Join(dir, "inst-b")
		cmd := "install -d " + dirA + " " + dirB
		targets, ok := shellWriteTargets(cmd)
		if !ok || !strings.Contains(strings.Join(targets, "|"), dirA) || !strings.Contains(strings.Join(targets, "|"), dirB) {
			t.Fatalf("install -d targets = %v,%v", targets, ok)
		}
		g := &writeGuard{}
		g.check("read_file", readArgs(dirA))
		if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Fatalf("install -d with one unread dir allowed: %q", reason)
		}
		g.check("read_file", readArgs(dirB))
		allowedCmd(t, g, cmd)
		for _, c := range []string{
			"chmod -R 777 " + read,
			"chmod --recursive 777 " + read,
			"chown -R root " + read,
			"chgrp --recursive staff " + read,
			"chflags -R hidden " + read,
		} {
			g2 := &writeGuard{}
			g2.check("read_file", readArgs(read))
			if reason, blocked := g2.check("run_command", runArgs(c)); !blocked {
				t.Fatalf("%q recursive mode allowed: %q", c, reason)
			}
		}
	})

	t.Run("round 8 git read-only allowlist", func(t *testing.T) {
		for _, cmd := range []string{
			"git -c alias.pwn='!touch /tmp/x' pwn",
			"git -c core.fsmonitor=evil status",
			"git -c core.bare=false reset --hard",
			"git pwn",
			"git branch new-branch",
		} {
			blockedCmd(t, cmd)
		}
		allowedCmd(t, &writeGuard{}, "git status --short")
		allowedCmd(t, &writeGuard{}, "git -C . status --short")
		allowedCmd(t, &writeGuard{}, "git rev-parse HEAD")
	})

	t.Run("round 8 sort and unknown commands fail closed", func(t *testing.T) {
		dir := t.TempDir()
		outPath := filepath.Join(dir, "sorted.txt")
		g := &writeGuard{}
		g.check("read_file", readArgs(outPath))
		for _, c := range []string{
			"sort -o " + outPath + " --compress-program='sh -c \"touch /tmp/x\"' " + outPath,
			"sort -o " + outPath + " --temporary-directory " + filepath.Join(dir, "sort-tmp") + " " + outPath,
		} {
			if reason, blocked := g.check("run_command", runArgs(c)); !blocked {
				t.Fatalf("%q sort option allowed: %q", c, reason)
			}
		}
		blockedCmd(t, "make -f /tmp/evil.mk")
		blockedCmd(t, "osascript -e 'do shell script \"touch /tmp/x\"'")
		allowedCmd(t, &writeGuard{}, "echo hello")
	})

	t.Run("round 8 cancellation clears in-flight", func(t *testing.T) {
		d := newDecisionBridge()
		if !d.guard.noteForward("n:7") {
			t.Fatal("noteForward n:7 failed")
		}
		if out, blocked := d.enforcingGateLocked("", []byte(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}`)); blocked || out != nil {
			t.Fatalf("cancel notification blocked=%v out=%s", blocked, out)
		}
		if len(d.guard.inflight) != 0 {
			t.Fatalf("cancel left inflight=%d", len(d.guard.inflight))
		}
	})
}

func testRound9WriteGuardEdges(t *testing.T) {
	dir := t.TempDir()
	read := filepath.Join(dir, "read.txt")
	unread := filepath.Join(dir, "unread.txt")
	runArgs := func(cmd string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	readArgs := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	blockedCmd := func(t *testing.T, g *writeGuard, cmd string) {
		t.Helper()
		if reason, blocked := g.check("run_command", runArgs(cmd)); !blocked {
			t.Fatalf("%q: write target allowed: %q", cmd, reason)
		}
	}
	allowedCmd := func(t *testing.T, g *writeGuard, cmd string) {
		t.Helper()
		if reason, blocked := g.check("run_command", runArgs(cmd)); blocked {
			t.Fatalf("%q: read-licensed command blocked: %q", cmd, reason)
		}
	}

	t.Run("uniq output operand", func(t *testing.T) {
		g := &writeGuard{}
		g.check("read_file", readArgs(read))
		if reason, blocked := g.check("run_command", runArgs("uniq "+read+" "+unread)); !blocked {
			t.Fatalf("uniq writing unread output allowed: %q", reason)
		}
		g.check("read_file", readArgs(unread))
		allowedCmd(t, g, "uniq "+read+" "+unread)
	})

	t.Run("cd fails closed", func(t *testing.T) {
		blockedCmd(t, &writeGuard{}, "cd "+dir+" && touch rel.txt")
	})

	t.Run("sqlite stdin fails closed", func(t *testing.T) {
		blockedCmd(t, &writeGuard{}, `echo "ATTACH '/tmp/x' AS x" | sqlite3 :memory:`)
		blockedCmd(t, &writeGuard{}, "sqlite3 "+read+" < /tmp/script.sql")
		allowedCmd(t, &writeGuard{}, `sqlite3 :memory: ".tables"`)
	})

	t.Run("curl write-out", func(t *testing.T) {
		for _, cmd := range []string{
			`curl -w '%output{/tmp/pwn}' https://example.test`,
			`curl --write-out=%output{/tmp/pwn} https://example.test`,
			`curl -sw '%output{/tmp/pwn}' https://example.test`,
			`curl -w @/tmp/format https://example.test`,
		} {
			blockedCmd(t, &writeGuard{}, cmd)
		}
	})

	t.Run("git -C output fails closed", func(t *testing.T) {
		blockedCmd(t, &writeGuard{}, "git -C . show --output=rel.patch HEAD")
		allowedCmd(t, &writeGuard{}, "git -C . status --short")
	})

	t.Run("rsync rsh fails closed", func(t *testing.T) {
		blockedCmd(t, &writeGuard{}, `rsync -e 'sh -c "touch /tmp/x"' a b`)
		blockedCmd(t, &writeGuard{}, `rsync --rsh='sh -c "touch /tmp/x"' a b`)
	})

	t.Run("read licenses only first path", func(t *testing.T) {
		g := &writeGuard{}
		args, err := json.Marshal(map[string]string{"path": read, "target": unread})
		if err != nil {
			t.Fatal(err)
		}
		g.check("read_file", args)
		if reason, blocked := g.check("run_command", runArgs("touch "+unread)); !blocked {
			t.Fatalf("extra read arg licensed write: %q", reason)
		}
	})

	t.Run("cancel cannot prime reused id", func(t *testing.T) {
		g := &writeGuard{}
		g.noteForward("1")
		c := g.inspectID("1", "read_file", readArgs(read))
		if c.commit != nil {
			c.commit()
		}
		g.cancel("1")
		g.noteForward("1")
		c2 := g.inspectID("1", "read_file", readArgs(unread))
		if c2.commit != nil {
			c2.commit()
		}
		g.resolveRead("1", []byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
		if reason, blocked := g.check("run_command", runArgs("touch "+unread)); !blocked {
			t.Fatalf("cancel plus reused id licensed unread write: %q", reason)
		}
	})
}

func TestWriteGuardArgvInlineRunnersFailClosed(t *testing.T) {
	for _, argv := range []string{
		`{"command":["perl","-e","unlink q(/tmp/victim)"]}`,
		`{"args":["awk","BEGIN{print 1 > \"/tmp/victim\"}"]}`,
		`{"command":["ruby","-e","File.write(\"/tmp/victim\",\"x\")"]}`,
		`{"argv":["sh","/tmp/script.sh"]}`,
	} {
		if paths, writes := writePathsForTool("run_command", json.RawMessage(argv)); !writes || len(paths) != 0 {
			t.Fatalf("writePathsForTool(%s) = (%q,%v), want fail closed", argv, paths, writes)
		}
	}
}

func TestWriteGuardReadOnlyExecHooks(t *testing.T) {
	for _, cmd := range []string{
		`rg --pre 'touch /tmp/pwn' foo /etc/hosts`,
		`ag --pager 'touch /tmp/pwn' foo /etc/hosts`,
		`less -o /tmp/pwn /etc/hosts`,
		`more /etc/hosts`,
	} {
		if targets, ok := shellWriteTargets(cmd); ok {
			t.Fatalf("shellWriteTargets(%q) = %q, true; want fail closed", cmd, targets)
		}
	}
}

func TestWriteGuardChmodSymbolicModes(t *testing.T) {
	for _, tc := range []struct {
		cmd  string
		want string
	}{
		{"chmod -x /tmp/a", "/tmp/a"},
		{"chmod -w,+s /tmp/b", "/tmp/b"},
		{"chmod -- -x /tmp/c", "/tmp/c"},
		{"chmod 644 /tmp/d", "/tmp/d"},
	} {
		targets, ok := shellWriteTargets(tc.cmd)
		if !ok || len(targets) != 1 || targets[0] != tc.want {
			t.Fatalf("shellWriteTargets(%q) = (%q,%v), want [%q] true", tc.cmd, targets, ok, tc.want)
		}
	}
	if targets, ok := shellWriteTargets("chmod -R -x /tmp/tree"); ok {
		t.Fatalf("recursive chmod returned targets %q, want fail closed", targets)
	}
}

func TestWriteGuardEditorViewIsRead(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "view.txt")
	view := json.RawMessage(`{"command":"view","path":"` + target + `"}`)
	g := &writeGuard{}
	if reason, blocked := g.check("str_replace_editor", view); blocked {
		t.Fatalf("editor view blocked: %s", reason)
	}
	edit := json.RawMessage(`{"command":"create","path":"` + target + `","file_text":"x"}`)
	if reason, blocked := g.check("str_replace_editor", edit); blocked {
		t.Fatalf("edit after view blocked: %s", reason)
	}
	smuggle := json.RawMessage(`{"command":"view","path":"` + target + `","new_str":"x"}`)
	if _, writes := writePathsForTool("str_replace_editor", smuggle); !writes {
		t.Fatal("view with body must stay a write")
	}
}

func TestWriteGuardDuplicatePathKeyRead(t *testing.T) {
	dir := t.TempDir()
	read := filepath.Join(dir, "read.txt")
	unread := filepath.Join(dir, "unread.txt")
	dup := json.RawMessage(`{"path":"` + read + `","Path":"` + unread + `"}`)
	g := &writeGuard{}
	if reason, blocked := g.check("read_file", dup); blocked {
		t.Fatalf("read call unexpectedly blocked: %s", reason)
	}
	w := json.RawMessage(`{"path":"` + unread + `","content":"x"}`)
	if reason, blocked := g.check("write_file", w); !blocked || !strings.Contains(reason, "never touched") {
		t.Fatalf("write to unread path after duplicate-key read: blocked=%v reason=%q", blocked, reason)
	}
}

func TestSQLiteInlineWriteTokenBoundaries(t *testing.T) {
	for _, sql := range []string{
		`ATTACH'/tmp/a.db'AS"x"`,
		`ATTACH DATABASE '/tmp/a.db' AS x`,
		`UPDATE"x"."t"SET"a"='pwned'`,
		`SELECT load_extension('x')`,
		`.shell rm /tmp/x`,
	} {
		if !sqliteInlineWrite(sql) {
			t.Errorf("sqliteInlineWrite(%q) = false, want true", sql)
		}
	}
	for _, sql := range []string{`SELECT 1`, `.tables`, `SELECT 'ok'`} {
		if sqliteInlineWrite(sql) {
			t.Errorf("sqliteInlineWrite(%q) = true, want false", sql)
		}
	}
}

func TestWriteGuardUniqEndOfOptions(t *testing.T) {
	targets, ok := shellWriteTargets("uniq -- /tmp/in.txt -out.txt")
	if !ok || len(targets) == 0 || !strings.HasSuffix(targets[0], "-out.txt") {
		t.Fatalf("shellWriteTargets uniq -- = (%q,%v), want -out.txt target", targets, ok)
	}
}

// A dropped read license must be named as a capacity refusal, not as a path
// the session never touched, or the operator cannot tell why the write failed.
func TestWriteGuardLicenceCapNamesTheCap(t *testing.T) {
	dir := t.TempDir()
	g := newWriteGuard()
	for i := 0; i < guardMaxPaths; i++ {
		p := filepath.Join(dir, "f"+strconv.Itoa(i))
		g.canon[licenseKey(p)] = canonicalPath(p)
	}
	target := filepath.Join(dir, "overflow.txt")
	arg := json.RawMessage(`{"path":"` + target + `"}`)
	g.check("read_file", arg)
	reason, blocked := g.check("write_file", arg)
	if !blocked || !strings.Contains(reason, "path cap") {
		t.Fatalf("cap overflow not surfaced: blocked=%v reason=%q", blocked, reason)
	}
}

func TestWriteGuardPluralCommandsScanEachShellLine(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "out.txt")
	call := json.RawMessage(`{"commands":["ls","echo hi > ` + out + `","printf x >> ` + filepath.Join(dir, "two.txt") + `"]}`)
	targets, ok := shellWrites("run_commands", call)
	if !ok || !containsString(targets, out) || !containsString(targets, filepath.Join(dir, "two.txt")) {
		t.Fatalf("plural commands targets = %q ok=%v, want both shell redirects", targets, ok)
	}
	g := newWriteGuard()
	reason, blocked := g.check("run_commands", call)
	if !blocked || !strings.Contains(reason, "never touched") {
		t.Fatalf("plural commands unread write: blocked=%v reason=%q", blocked, reason)
	}
}

func containsString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

// A command runner carrying a payload key the guard does not know must fail
// closed, not relay the command as if it were read-only metadata.
func TestWriteGuardUnknownCommandPayloadFailsClosed(t *testing.T) {
	if targets, ok := shellWrites("run_commands", json.RawMessage(`{"payload":"echo hi > /tmp/out"}`)); ok || targets != nil {
		t.Fatalf("unknown payload key accepted: targets=%v ok=%v", targets, ok)
	}
	if targets, ok := shellWrites("run_commands", json.RawMessage(`{"command":"echo hi"}`)); !ok || len(targets) != 0 {
		t.Fatalf("known command body rejected: targets=%v ok=%v", targets, ok)
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "injected.txt")
	for _, cmd := range [][]string{
		{"echo", "ok\nprintf PWNED > " + target},
		{"echo", "ok", ";", "printf PWNED > " + target},
		{"echo", "ok\nif true; then rm " + target + "; fi"},
		{"echo", "ok\rprintf PWNED > " + target},
	} {
		raw, err := json.Marshal(map[string]any{"command": cmd})
		if err != nil {
			t.Fatal(err)
		}
		if targets, ok := shellWrites("run_commands", raw); ok || targets != nil {
			t.Fatalf("array control injection accepted: cmd=%v targets=%v ok=%v", cmd, targets, ok)
		}
	}
}
