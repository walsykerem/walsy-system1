package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
				if out, blocked := d.enforcingGate(audCFrame(t, 1, "read_file",
					`{"path":"`+base+`/same.txt"}`)); blocked {
					t.Fatalf("read blocked: %s", out)
				}
				return d.enforcingGate(audCFrame(t, 2, "write_file",
					`{"path":"`+base+`/same.txt","content":"y"}`))
			},
			wantBlock: false,
			audit:     []string{`"event":"gate"`},
		},
		{
			name: "cwd read licenses bare write",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				cwd, err := os.Getwd()
				if err != nil {
					t.Fatal(err)
				}
				d.enforcingGate(audCFrame(t, 1, "read_file",
					`{"path":"`+filepath.Join(cwd, "a.go")+`"}`))
				return d.enforcingGate(audCFrame(t, 2, "write_file",
					`{"path":"a.go","content":"y"}`))
			},
			wantBlock: false,
		},
		{
			name: "bare read never licenses pathed write",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				d.enforcingGate(audCFrame(t, 1, "read_file", `{"path":"a.go"}`))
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
				d.enforcingGate(audCFrame(t, 1, "read_file", `{"path":"`+base+`/src.txt"}`))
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
				d.enforcingGate(audCFrame(t, 1, "read_file", `{"path":"`+base+`/src.txt"}`))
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
				if out, blocked := d.enforcingGate(audCFrame(t, 1, "read_file",
					`{"path":"`+p+`"}`)); blocked {
					t.Fatalf("priming read blocked: %s", out)
				}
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
			name: "repeat limit then reset",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				args := `{"path":"` + base + `/rep.txt","content":"same"}`
				d.enforcingGate(audCFrame(t, 1, "read_file", `{"path":"`+base+`/rep.txt"}`))
				for i := 0; i < guardRepeatLimit; i++ {
					if out, blocked := d.enforcingGate(audCFrame(t, i+2, "write_file", args)); blocked {
						t.Fatalf("repeat %d blocked early: %s", i, out)
					}
				}
				out, blocked := d.enforcingGate(audCFrame(t, 20, "write_file", args))
				if !blocked {
					t.Fatal("repeat past the limit was forwarded")
				}
				if _, again := d.enforcingGate(audCFrame(t, 21, "write_file", args)); again {
					t.Fatal("counter did not reset after firing")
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
				if out, blocked := d.enforcingGate(audCFrame(t, 1, "read_file", `{"path":"a.go"}`)); blocked {
					t.Fatalf("bare read blocked: %s", out)
				}
				return d.enforcingGate(audCFrame(t, 2, "write_file",
					`{"path":"`+base+`/sub/a.go","content":"y"}`))
			},
			wantBlock: true,
			wantWire:  []string{`"code":-32001`, "never touched: " + base + "/sub/a.go"},
		},
		{
			name: "pathed read no longer licenses bare write",
			send: func(t *testing.T, d *decisionBridge) ([]byte, bool) {
				d.enforcingGate(audCFrame(t, 1, "read_file", `{"path":"`+base+`/sub/a.go"}`))
				return d.enforcingGate(audCFrame(t, 2, "write_file", `{"path":"a.go","content":"y"}`))
			},
			wantBlock: true,
			wantWire:  []string{`"code":-32001`, "never touched: a.go"},
			audit:     []string{`"event":"writeguard"`, `"reason":"redacted"`},
		},
	}
	runAudCCases(t, cases)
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

// Shell writes without a redirect are still writes; only destinations count,
// so reading the copy source is not enough.
func TestWriteGuardJudgesCommandDestinations(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	dest := filepath.Join(dir, "dest.txt")
	cmd, err := json.Marshal(map[string]string{"command": "cp " + src + " " + dest})
	if err != nil {
		t.Fatal(err)
	}
	args := json.RawMessage(cmd)
	g := &writeGuard{}
	read := func(path string) json.RawMessage {
		b, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	g.check("read_file", read(src))
	if reason, blocked := g.check("run_command", args); !blocked || !strings.Contains(reason, "never touched") {
		t.Fatalf("copy dest: blocked=%v reason=%q", blocked, reason)
	}
	licensed := &writeGuard{}
	licensed.check("read_file", read(src))
	licensed.check("read_file", read(dest))
	if _, blocked := licensed.check("run_command", args); blocked {
		t.Fatal("copy to a read dest was blocked")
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
