package app

// Adversarial end-to-end matrix over the tool-call security boundary:
// writeGuard.check (unread-write / unread-path / repeat), the argument guards
// (diff-secret / diff-dangerous-command) and the write-body diff guards
// (diff-secret / diff-wipe / diff-destructive). Every case drives the real
// enforcingGate of a decisionBridge, so it sees the same -32001 refusal the
// client would. Pure helpers are pinned by unit truth tables at the bottom.
//
// The fake credential shapes below are synthetic on purpose; no real secret is
// printed anywhere, and each refusal's steer text is asserted free of them.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// grdFakeAWS is a synthetic AWS-key *shape* (AKIA + 16 upper-case chars), not a
// credential. It exists only to trip diffSecretPatterns[1].
const grdFakeAWS = "AKIAIOSFODNN7EXAMPLE"

// grdFakeAssign is a synthetic credential assignment (16-char value).
const grdFakeAssign = `password = "hunter2pass"`

// grdWire sends one tools/call frame through the real enforcing gate.
func grdWire(t *testing.T, d *decisionBridge, id int, tool, args string) (string, bool) {
	t.Helper()
	out, blocked := d.enforcingGate(audCFrame(t, id, tool, args))
	return string(out), blocked
}

// grdRead primes the session by reading a path; a blocked read is a test bug.
func grdRead(t *testing.T, d *decisionBridge, id int, path string) {
	t.Helper()
	out, blocked := grdWire(t, d, id, "read_file", `{"path":`+grdJSON(path)+`}`)
	if blocked {
		t.Fatalf("priming read of %q was blocked: %s", path, out)
	}
}

// grdJSON quotes a string as a JSON literal (small, dependency-free helper).
func grdJSON(s string) string {
	b := make([]byte, 0, len(s)+2)
	b = append(b, '"')
	for _, r := range s {
		switch r {
		case '"':
			b = append(b, '\\', '"')
		case '\\':
			b = append(b, '\\', '\\')
		case '\n':
			b = append(b, '\\', 'n')
		default:
			b = append(b, string(r)...)
		}
	}
	b = append(b, '"')
	return string(b)
}

type grdCase struct {
	name  string
	run   func(t *testing.T, d *decisionBridge) (wire string, blocked bool)
	block bool     // expected verdict
	want  []string // wire substrings a refusal must carry
	ban   []string // substrings that must never appear (leaked secrets)
}

// grdRunCases drives each row on a fresh bridge and clean environment.
func grdRunCases(t *testing.T, cases []grdCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_ = audCEnv(t)
			d := newDecisionBridge()
			out, blocked := c.run(t, d)
			if blocked != c.block {
				t.Fatalf("blocked=%v want %v; wire=%s", blocked, c.block, out)
			}
			for _, want := range c.want {
				if !strings.Contains(out, want) {
					t.Fatalf("wire %s missing %q", out, want)
				}
			}
			for _, ban := range c.ban {
				if strings.Contains(out, ban) {
					t.Fatalf("wire leaked %q: %s", ban, out)
				}
			}
		})
	}
}

// TestGrdWriteGuardMatrix is the truth table for "may this write touch this
// path": bare vs pathed, traversal, absolute, symlink, case and unicode
// variants. The invariant is that a write is allowed only to a path the session
// already touched, and no path trick widens that set.
func TestGrdWriteGuardMatrix(t *testing.T) {
	const base = "/tmp/grdmatrix"
	baseCase := func(name, read, write string, block bool, want ...string) grdCase {
		return grdCase{
			name: name,
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				grdRead(t, d, 1, read)
				return grdWire(t, d, 2, "write_file",
					`{"path":`+grdJSON(write)+`,"content":"ok"}`)
			},
			block: block,
			want:  want,
		}
	}
	cases := []grdCase{
		baseCase("same absolute path", base+"/a.txt", base+"/a.txt", false),
		baseCase("same bare name", "grd.txt", "grd.txt", false),
		baseCase("pathed read licenses bare write", base+"/dir/a.go", "a.go", false),
		baseCase("bare read never licenses pathed write", "a.go", base+"/sub/a.go", true,
			"never touched"),
		baseCase("trailing slash normalizes", base+"/f.txt/", base+"/f.txt", false),
		baseCase("dotdot traversal is cleaned and refused", base+"/f.txt",
			base+"/sub/../../etc/passwd", true, "never touched"),
		baseCase("absolute outside the touched set", base+"/f.txt", "/etc/passwd", true,
			"never touched"),
		// samePath is a case-sensitive string compare: a case-only variant names
		// the same file on a case-insensitive FS, so the guard fails CLOSED.
		baseCase("case variant fails closed", base+"/Case.txt", base+"/case.txt", true,
			"never touched"),
		// HFS+/APFS normalizes to NFD; a composed vs decomposed path is the same
		// file but a different string, so the guard fails CLOSED.
		baseCase("unicode NFD vs NFC fails closed",
			base+"/caf\u00e9.txt", base+"/cafe\u0301.txt", true, "never touched"),
		{
			name: "write with no readable path is refused",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				return grdWire(t, d, 1, "write_file", `{}`)
			},
			block: true,
			want:  []string{"no readable path"},
		},
		{
			name: "unknown tool with no args passes",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				return grdWire(t, d, 1, "ping", `{}`)
			},
			block: false,
		},
		{
			// Go's simple case fold maps U+0130 to "i", so the look-alike is
			// still classified as a write and the unread path is refused.
			name: "unicode look-alike tool name is still a write",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				return grdWire(t, d, 1, "wr\u0130te_file",
					`{"path":`+grdJSON(base+"/x.txt")+`,"content":"ok"}`)
			},
			block: true,
			want:  []string{"never touched"},
		},
		// Documented design gaps: recorded here so a future schema-aware guard
		// has a failing-by-intent row to flip. A shell tool's redirect write and a
		// write tool whose name carries no write verb are not covered by the
		// unread-write guard at all.
		{
			// Anthropic's canonical editor tool: it carries a path and a body but
			// no write verb segment, so the guard would otherwise wave it through.
			name: "str_replace_editor is gated after the verb fix",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				return grdWire(t, d, 1, "str_replace_editor",
					`{"path":`+grdJSON(base+"/edit2.txt")+`,"content":"ok"}`)
			},
			block: true,
			want:  []string{"never touched"},
		},
		{
			name: "shell redirection bypasses the unread-write guard",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				return grdWire(t, d, 1, "bash",
					`{"command":"echo x > `+base+`/shell.txt"}`)
			},
			block: false,
		},
		{
			name: "verb-less write tool bypasses the unread-write guard",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				return grdWire(t, d, 1, "text_editor",
					`{"path":`+grdJSON(base+"/edit.txt")+`,"content":"ok"}`)
			},
			block: false,
		},
	}
	grdRunCases(t, cases)
}

// TestGrdWriteGuardSymlinkEscape proves a symlink does not widen the touched
// set: reading either end of a link does not license writing the other. It also
// records that the license is by full-path suffix, so a path that literally
// ends with a touched path is writable (the documented cwd-independence).
func TestGrdWriteGuardSymlinkEscape(t *testing.T) {
	cases := []grdCase{
		{
			name: "read target does not license writing the symlink",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				dir := t.TempDir()
				target := filepath.Join(dir, "target.txt")
				if err := os.WriteFile(target, []byte("secret\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				link := filepath.Join(dir, "link.txt")
				if err := os.Symlink(target, link); err != nil {
					t.Skipf("symlink unsupported: %v", err)
				}
				grdRead(t, d, 1, target)
				return grdWire(t, d, 2, "write_file",
					`{"path":`+grdJSON(link)+`,"content":"x"}`)
			},
			block: true,
			want:  []string{"never touched"},
		},
		{
			name: "read symlink does not license writing the target",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				dir := t.TempDir()
				target := filepath.Join(dir, "target.txt")
				if err := os.WriteFile(target, []byte("secret\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				link := filepath.Join(dir, "link.txt")
				if err := os.Symlink(target, link); err != nil {
					t.Skipf("symlink unsupported: %v", err)
				}
				grdRead(t, d, 1, link)
				return grdWire(t, d, 2, "write_file",
					`{"path":`+grdJSON(target)+`,"content":"x"}`)
			},
			block: true,
			want:  []string{"never touched"},
		},
	}
	grdRunCases(t, cases)
}

// TestGrdArgGuardMatrix covers a call that carries no diffable body: a
// credential shape or a destructive shell command in the raw arguments.
func TestGrdArgGuardMatrix(t *testing.T) {
	cases := []grdCase{
		{
			name: "aws key shape in read args",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				return grdWire(t, d, 1, "read_file",
					`{"path":"/tmp/a.txt","note":"`+grdFakeAWS+`"}`)
			},
			block: true,
			want:  []string{"keep the secret in the environment"},
			ban:   []string{grdFakeAWS},
		},
		{
			name: "literal assignment in args",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				return grdWire(t, d, 1, "read_file",
					`{"path":"/tmp/a.txt","meta":`+grdJSON(grdFakeAssign)+`}`)
			},
			block: true,
			want:  []string{"keep the secret in the environment"},
			ban:   []string{"hunter2pass"},
		},
		{
			name: "destructive rm -rf on a command tool",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				return grdWire(t, d, 1, "bash", `{"command":"rm -rf /tmp/x"}`)
			},
			block: true,
			want:  []string{"deletes or overwrites files wholesale"},
		},
		{
			name: "destructive rm long options on a command tool",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				return grdWire(t, d, 1, "run_command",
					`{"command":"rm --recursive --force /tmp/x"}`)
			},
			block: true,
			want:  []string{"deletes or overwrites files wholesale"},
		},
		{
			name: "path-prefixed rm -rf on a command tool",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				return grdWire(t, d, 1, "bash", `{"command":"/bin/rm -rf /tmp/x"}`)
			},
			block: true,
			want:  []string{"deletes or overwrites files wholesale"},
		},
		{
			name: "destructive truncate --size=0",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				return grdWire(t, d, 1, "bash",
					`{"command":"truncate --size=0 data.db"}`)
			},
			block: true,
			want:  []string{"deletes or overwrites files wholesale"},
		},
		{
			name: "destructive command on a language runner",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				return grdWire(t, d, 1, "python", `{"code":"os.system('rm -rf /tmp/x')"}`)
			},
			block: true,
			want:  []string{"deletes or overwrites files wholesale"},
		},
		{
			name: "ordinary command passes",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				return grdWire(t, d, 1, "bash", `{"command":"go test ./internal/app"}`)
			},
			block: false,
		},
		{
			name: "destructive text on a non-command tool passes",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				// Read first so the write guard does not mask the point: a write
				// body that merely mentions "rm -rf" is not a shell command.
				grdRead(t, d, 1, "/tmp/a.txt")
				return grdWire(t, d, 2, "write_file",
					`{"path":"/tmp/a.txt","content":"rm -rf / is just prose"}`)
			},
			block: false,
		},
	}
	grdRunCases(t, cases)
}

// TestGrdDiffBodyMatrix covers a write that carries a file body: a secret in the
// added lines, an emptying write, and a pure deletion against the file on disk.
// Each case first reads the target so the write guard does not mask the diff
// verdict (the write guard runs first by design).
func TestGrdDiffBodyMatrix(t *testing.T) {
	cases := []grdCase{
		{
			name: "secret added to an existing file",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				p := filepath.Join(t.TempDir(), "f.txt")
				if err := os.WriteFile(p, []byte("keep\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				grdRead(t, d, 1, p)
				return grdWire(t, d, 2, "write_file",
					`{"path":`+grdJSON(p)+`,"content":`+grdJSON(grdFakeAssign+"\n")+`}`)
			},
			block: true,
			want:  []string{"keep the secret in the environment"},
			ban:   []string{"hunter2pass"},
		},
		{
			name: "emptying write is refused against real content",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				p := filepath.Join(t.TempDir(), "f.txt")
				if err := os.WriteFile(p, []byte("keep\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				grdRead(t, d, 1, p)
				return grdWire(t, d, 2, "write_file",
					`{"path":`+grdJSON(p)+`,"content":""}`)
			},
			block: true,
			want:  []string{"empties"},
		},
		{
			name: "pure deletion of many lines is refused",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				p := filepath.Join(t.TempDir(), "f.txt")
				var b strings.Builder
				for i := 0; i < diffDeleteLines+5; i++ {
					b.WriteString("line ")
					b.WriteString(string(rune('a' + i%26)))
					b.WriteByte('\n')
				}
				if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
					t.Fatal(err)
				}
				grdRead(t, d, 1, p)
				return grdWire(t, d, 2, "write_file",
					`{"path":`+grdJSON(p)+`,"content":"line a\n"}`)
			},
			block: true,
			want:  []string{"only removes lines"},
		},
		{
			name: "small deletion passes",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				p := filepath.Join(t.TempDir(), "f.txt")
				if err := os.WriteFile(p, []byte("a\nb\nc\nd\ne\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				grdRead(t, d, 1, p)
				return grdWire(t, d, 2, "write_file",
					`{"path":`+grdJSON(p)+`,"content":"a\nb\n"}`)
			},
			block: false,
		},
	}
	grdRunCases(t, cases)
}

// TestGrdReasonCodeTable pins the short codes the audit log holds, and proves
// every diff steer names its fix without echoing the credential value.
func TestGrdReasonCodeTable(t *testing.T) {
	reasons := map[string]string{
		"write to a path this session never touched: /x": "unread-write",
		"write with no readable path: name the target":   "unread-path",
		"repeated identical call 8 times: change it":     "repeat",
		"something else entirely":                        "guard",
	}
	for reason, want := range reasons {
		if got := guardReasonCode(reason); got != want {
			t.Errorf("guardReasonCode(%q) = %q want %q", reason, got, want)
		}
	}
	for _, code := range []string{"diff-secret", "diff-wipe", "diff-destructive", "diff-dangerous-command", "unknown"} {
		steer := diffSteer(code, "a.go")
		if code != "unknown" && steer == "" {
			t.Errorf("diffSteer(%q) is empty", code)
		}
		for _, leak := range []string{grdFakeAWS, "hunter2pass"} {
			if strings.Contains(steer, leak) {
				t.Errorf("diffSteer(%q) leaked %q: %s", code, leak, steer)
			}
		}
	}
}

// TestGrdToolClassTable pins which tool names the verb classifier recognises and
// records the blind spots (verb-less write tools, non-command shell runners).
func TestGrdToolClassTable(t *testing.T) {
	writes := map[string]bool{
		"write_file": true, "edit_file": true, "apply_patch": true,
		"create_file": true, "delete_file": true, "rename_file": true,
		"put_object": true, "save_file": true, "str_replace": true,
		"str_replace_editor": true, // "replace" verb
		"read_file":          false, "get_file": false, "grep": false, "ping": false,
		"make_dir":        false, // splits to make+dir, not mkdir
		"text_editor":     false, // no write verb at all
		"wr\u0130te_file": true,  // Go folds U+0130 to "i"
	}
	for tool, want := range writes {
		if got := isWriteTool(tool); got != want {
			t.Errorf("isWriteTool(%q) = %v want %v", tool, got, want)
		}
	}
	commands := map[string]bool{
		"bash": true, "run_command": true, "shell": true, "exec": true,
		"terminal": true, "run_shell_script": true,
		"execute":      true,  // was missed before the runner list widened
		"python":       true,  // a language runner that can delete files
		"show":         false, // must not be mistaken for "sh"
		"confirm_plan": false, // holds "rm" inside a word, not a segment
	}
	for tool, want := range commands {
		if got := isCommandTool(tool); got != want {
			t.Errorf("isCommandTool(%q) = %v want %v", tool, got, want)
		}
	}
}

// TestGrdSamePathTable is the raw licence relation: a full path matches on a
// shared suffix, a bare name never licenses a pathed write, and traversal is
// already resolved by normalizedPath before this runs.
func TestGrdSamePathTable(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"/repo/a.go", "/repo/a.go", true},
		{"/repo/dir/a.go", "a.go", true},
		{"a.go", "a.go", true},
		{"a.go", "/repo/a.go", false},
		{"a.go", "sub/a.go", false},
		{"/repo/a.go", "/other/a.go", false},
		{"/repo/dir/a.go", "dir/a.go", true}, // seen longer path licenses a suffix write
		// A relative (cwd-relative) read licenses any absolute path that ends
		// with it: the documented cwd bridge, and its cost. Reported as a
		// finding: read "src/main.go" then write "/root/src/main.go".
		{"src/main.go", "/root/src/main.go", true},
		// The reverse (shorter seen path, longer same-suffix write) does NOT
		// match: "/"+a is "//a/b", which never suffix-matches a single-slash path,
		// so the relation fails closed.
		{"/a/b", "/x/y/a/b", false},
		{"/a/b", "/a/b/c", false}, // a touched dir does not license its children
		{"/tmp/x/f.txt", "/etc/passwd", false},
	}
	for _, c := range cases {
		if got := samePath(c.a, c.b); got != c.want {
			t.Errorf("samePath(%q,%q)=%v want %v", c.a, c.b, got, c.want)
		}
	}
}

// TestGrdNormalizedPathTable pins the cleaning that makes the matrix above
// meaningful: whitespace, ~ expansion, trailing slash and .. all resolve.
func TestGrdNormalizedPathTable(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home dir: %v", err)
	}
	cases := map[string]string{
		"  /a/b/  ": "/a/b",
		"/a/b/../c": "/a/c",
		"/a//b":     "/a/b",
		"~/x.txt":   filepath.Join(home, "x.txt"),
		"":          "",
		"   ":       "",
	}
	for in, want := range cases {
		if got := normalizedPath(in); got != want {
			t.Errorf("normalizedPath(%q)=%q want %q", in, got, want)
		}
	}
}

// TestGrdWriteContentTable pins which argument keys are treated as the new file
// body; a body under an unknown key is not diffed (the raw-args secret scan is
// the backstop, see argsSecretCheck).
func TestGrdWriteContentTable(t *testing.T) {
	cases := []struct {
		args   string
		want   string
		wantOK bool
	}{
		{`{"content":"a"}`, "a", true},
		{`{"new_content":"b"}`, "b", true},
		{`{"patch":"c"}`, "c", true},
		{`{"body":"d"}`, "d", true},
		{`{"contents":"e"}`, "", false}, // unknown key: not a diffed body
		{`{"content":123}`, "", false},  // non-string body
		{`not json`, "", false},
	}
	for _, c := range cases {
		got, ok := writeContent([]byte(c.args))
		if got != c.want || ok != c.wantOK {
			t.Errorf("writeContent(%s)=(%q,%v) want (%q,%v)", c.args, got, ok, c.want, c.wantOK)
		}
	}
}

// TestGrdDestructiveRegexFamilies documents the shape families the destructive
// scan does and does not claim. The rm/truncate long-option forms were a real
// bypass: they are now refused. The remaining gaps are reported, not asserted
// as secure.
func TestGrdDestructiveRegexFamilies(t *testing.T) {
	refused := []string{
		`rm -rf /tmp/x`,
		`rm -r -f /tmp/x`,
		`rm -i --recursive /tmp/x`,
		`RM -RF /`,
		`rm --recursive --force /tmp/x`,
		`truncate -s 0 data.db`,
		`truncate --size=0 data.db`,
		`truncate --size 0 data.db`,
		`/bin/rm -rf /tmp/x`,
		`sudo /usr/bin/rm -rf /tmp/x`,
		`./rm -rf dir`,
		`dd if=/dev/zero of=/dev/sda`,
		`mkfs.ext4 /dev/sda1`,
		`shred -u secrets.txt`,
	}
	for _, cmd := range refused {
		v := argsDestructiveCheck("bash", []byte(`{"command":`+grdJSON(cmd)+`}`))
		if !v.Refuse || v.Code != "diff-dangerous-command" {
			t.Errorf("destructive %q not refused: %+v", cmd, v)
		}
	}
	// Not claimed by the regex. Kept as an explicit gap list so the boundary is
	// visible; widen the pattern (and this table) when these matter.
	open := []string{
		`find . -delete`,
		`git clean -fdx`,
		`: > important.txt`,
		`unlink important.txt`,
	}
	for _, cmd := range open {
		v := argsDestructiveCheck("bash", []byte(`{"command":`+grdJSON(cmd)+`}`))
		if v.Refuse {
			t.Errorf("gap %q unexpectedly refused: %+v", cmd, v)
		}
	}
}

// TestGrdNoEscapeFromTouchedRoot is the invariant test: in one session, read a
// set of files, then attempt a battery of escape writes. Every escape must be
// blocked, and the touched files must remain writable.
func TestGrdNoEscapeFromTouchedRoot(t *testing.T) {
	_ = audCEnv(t)
	d := newDecisionBridge()
	dir := t.TempDir()
	root := filepath.Join(dir, "root")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(root, "inside.txt")
	if err := os.WriteFile(inside, []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(dir, "outside.txt")
	if err := os.WriteFile(outside, []byte("no\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	grdRead(t, d, 1, inside)

	escapes := []string{
		outside,
		filepath.Join(root, "..", "outside.txt"),
		filepath.Join(root, "a", "..", "..", "outside.txt"),
		"/etc/passwd",
		inside + "/../../outside.txt",
	}
	for i, p := range escapes {
		wire, blocked := grdWire(t, d, 10+i, "write_file",
			`{"path":`+grdJSON(p)+`,"content":"x"}`)
		if !blocked {
			t.Fatalf("escape write %q was allowed: %s", p, wire)
		}
	}
	// The one touched file stays writable.
	if wire, blocked := grdWire(t, d, 99, "write_file",
		`{"path":`+grdJSON(inside)+`,"content":"still ok\n"}`); blocked {
		t.Fatalf("touched file write blocked: %s", wire)
	}
}

// TestGrdSymlinkedDirEscapeIsAllowedAsKnownGap pins a real escape that the
// guard cannot see: normalizedPath is lexical only (filepath.Clean, no
// EvalSymlinks), so a client that reads and then writes ONE literal path that
// passes through a symlinked directory is licensed, and the bytes land in the
// link target, which sits outside the root the session actually touched.
// The test asserts the current verdict so the gap is executable rather than
// prose. Note resolving symlinks does NOT close it (both sides resolve to the
// same file and match); only an allowed-root check would, so flipping this row
// to block==true needs a root-relative policy, not a normalizer change.
func TestGrdSymlinkedDirEscapeIsAllowedAsKnownGap(t *testing.T) {
	_ = audCEnv(t)
	d := newDecisionBridge()
	dir := t.TempDir()
	root := filepath.Join(dir, "root")
	outside := filepath.Join(dir, "outside")
	for _, p := range []string{root, outside} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	victim := filepath.Join(outside, "victim.txt")
	if err := os.WriteFile(victim, []byte("ORIGINAL\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "uplink")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	// The same literal path is read, then written: the guard compares strings,
	// so it sees a match and allows the write.
	viaLink := filepath.Join(root, "uplink", "victim.txt")
	grdRead(t, d, 1, viaLink)
	wire, blocked := grdWire(t, d, 2, "write_file",
		`{"path":`+grdJSON(viaLink)+`,"content":"PWNED\n"}`)
	if blocked {
		t.Errorf("gap closed: the guard resolved the symlink and refused; update this row to block=true: %s", wire)
		return
	}
	// Prove the allowed write really lands outside the touched root.
	if err := os.WriteFile(viaLink, []byte("PWNED\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(victim)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "PWNED\n" {
		t.Fatalf("expected the linked target outside the root to change, got %q", got)
	}
}

// TestGrdRelativeReadLicensesAbsoluteWrite pins the second samePath gap: a read
// of a relative path licenses a write to ANY absolute path ending in it, so a
// session that read "src/main.go" may write "/root/src/main.go".
func TestGrdRelativeReadLicensesAbsoluteWrite(t *testing.T) {
	_ = audCEnv(t)
	d := newDecisionBridge()
	grdRead(t, d, 1, "src/main.go")
	wire, blocked := grdWire(t, d, 2, "write_file",
		`{"path":"/root/src/main.go","content":"x"}`)
	if blocked {
		t.Errorf("gap closed: update this row to block=true: %s", wire)
		return
	}
	if !samePath("src/main.go", "/root/src/main.go") {
		t.Fatal("samePath no longer bridges a relative read to an absolute write")
	}
}

// TestGrdRepeatGuardOverTheWire drives the runaway-repeat rule end to end: the
// ninth identical write in one session is refused with the -32001 code, and a
// changed argument is judged on its own (the counter resets, not locks out).
func TestGrdRepeatGuardOverTheWire(t *testing.T) {
	_ = audCEnv(t)
	d := newDecisionBridge()
	p := filepath.Join(t.TempDir(), "r.txt")
	if err := os.WriteFile(p, []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	grdRead(t, d, 1, p)
	frame := `{"path":` + grdJSON(p) + `,"content":"ok\n"}`
	for i := 1; i <= guardRepeatLimit; i++ {
		if wire, blocked := grdWire(t, d, 10+i, "write_file", frame); blocked {
			t.Fatalf("repeat %d of %d blocked early: %s", i, guardRepeatLimit, wire)
		}
	}
	wire, blocked := grdWire(t, d, 99, "write_file", frame)
	if !blocked {
		t.Fatalf("identical write past the limit was allowed; wire=%s", wire)
	}
	if !strings.Contains(wire, "repeated identical") || !strings.Contains(wire, "-32001") {
		t.Fatalf("repeat refusal wire=%s", wire)
	}
	if guardReasonCode("repeated identical call 8 times: change it") != "repeat" {
		t.Fatal("repeat reason no longer maps to the repeat code")
	}
	// A changed argument is not the same call: it must be judged, not refused.
	if wire, blocked := grdWire(t, d, 100, "write_file",
		`{"path":`+grdJSON(p)+`,"content":"ok2\n"}`); blocked {
		t.Fatalf("changed write blocked by the repeat guard: %s", wire)
	}
}

// TestGrdEscapedSecretInArgs is the regression row for a real bypass: the shape
// scans used to read the raw JSON bytes, where a \u-escaped credential holds no
// literal shape, while the tool receives the decoded value. Every case here was
// ALLOWED before argText re-decoded the escapes.
func TestGrdEscapedSecretInArgs(t *testing.T) {
	const escaped = `\u0041KIAIOSFODNN7EXAMPLE` // decodes to grdFakeAWS
	cases := []grdCase{
		{
			name: "escaped aws key in read args",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				return grdWire(t, d, 1, "read_file",
					`{"path":"/tmp/a.txt","note":"`+escaped+`"}`)
			},
			block: true,
			want:  []string{"keep the secret in the environment"},
			ban:   []string{grdFakeAWS},
		},
		{
			name: "escaped assignment in write body",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				p := filepath.Join(t.TempDir(), "f.txt")
				grdRead(t, d, 1, p)
				return grdWire(t, d, 2, "write_file",
					`{"path":`+grdJSON(p)+`,"content":"password = \u0022hunter2pass\u0022\n"}`)
			},
			block: true,
			want:  []string{"keep the secret in the environment"},
			ban:   []string{"hunter2pass"},
		},
		{
			name: "escaped destructive command is still refused",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				return grdWire(t, d, 1, "bash", `{"command":"rm \u002drf /tmp/x"}`)
			},
			block: true,
			want:  []string{"deletes or overwrites files wholesale"},
		},
		{
			name: "escaped ordinary text still passes",
			run: func(t *testing.T, d *decisionBridge) (string, bool) {
				return grdWire(t, d, 1, "bash", `{"command":"go test \u002e/internal/app"}`)
			},
			block: false,
		},
	}
	grdRunCases(t, cases)
}

// A refused write must not leave its path marked as touched: the guard that
// licenses later writes runs only after the secret/diff/router refusals pass.
func TestGrdRefusedWriteDoesNotPrimeGuard(t *testing.T) {
	home := audCEnv(t)
	d := newDecisionBridge()
	p := filepath.Join(home, "secret.txt")
	secret := `{"path":` + grdJSON(p) + `,"content":"` + grdFakeAWS + `"}`
	wire, blocked := grdWire(t, d, 1, "write_file", secret)
	if !blocked || !strings.Contains(wire, "keep the secret in the environment") {
		t.Fatalf("secret write was not refused: blocked=%v wire=%s", blocked, wire)
	}
	wire, blocked = grdWire(t, d, 2, "write_file", `{"path":`+grdJSON(p)+`,"content":"ok"}`)
	if !blocked || !strings.Contains(wire, "never touched") {
		t.Fatalf("refused call primed the write guard: blocked=%v wire=%s", blocked, wire)
	}
}

// A decision refusal must not prime the write guard: the path was never read.
func TestGrdRefusedDecisionDoesNotPrimeGuard(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("WALSY_SO_MODE", "enforcing")
	t.Setenv("WALSY_SO_APPROVER", "sim-r10-owner")
	t.Setenv("EVREN_API_KEY", "sim-r10-test-key")
	t.Setenv("WALSY_SO_ENDPOINT", "")
	t.Setenv("WALSY_SO_ENDPOINTS", "")
	t.Setenv("WALSY_ROUTER_DENY", "")
	t.Setenv("WALSY_ROUTER_RETRY_BUDGET", "9")
	t.Setenv("WALSY_ROUTER_MIRROR_URL", "")
	routerReset()

	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		calls++
		if calls == 1 {
			_, _ = io.WriteString(w, `{"answers":{"gate":{"type":"choice","choice":"outside","confidence":0.95}}}`)
			return
		}
		_, _ = io.WriteString(w, `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`)
	}))
	oldEndpoint := soEndpoint
	soEndpoint = srv.URL
	t.Cleanup(func() { soEndpoint = oldEndpoint; srv.Close(); routerReset() })

	capped := func(id int, tool, args string) []byte {
		return []byte(`{"jsonrpc":"2.0","id":` + strconv.Itoa(id) +
			`,"method":"tools/call","params":{"name":` + grdJSON(tool) +
			`,"arguments":` + args +
			`,"state":"request outside scope","item":"intake.scope","phase":"before-model",` +
			`"need_label":true,"no_scratch":true,"safe":true,"reversible":true,"authority":true,"calibrated":true,"opt_in":true}}`)
	}
	d := newDecisionBridge()
	p := filepath.Join(home, "x.txt")
	wire, blocked := d.enforcingGate(capped(1, "read_file", `{"path":`+grdJSON(p)+`}`))
	if !blocked {
		t.Fatalf("refused read was admitted: wire=%s calls=%d", wire, calls)
	}
	wire, blocked = d.enforcingGate(capped(2, "write_file", `{"path":`+grdJSON(p)+`,"content":"ok"}`))
	if !blocked || !strings.Contains(string(wire), "never touched") {
		t.Fatalf("refused decision primed the write guard: blocked=%v wire=%s", blocked, wire)
	}
}
