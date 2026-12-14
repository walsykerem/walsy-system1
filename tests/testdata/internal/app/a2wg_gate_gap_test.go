package app

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// a2wg_cmdArgs is the argument object a shell tool carries.
func a2wg_cmdArgs(cmd string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"command": cmd})
	return b
}

// TestA2WGCompressionTargets drives compressionTargets through shellWriteTargets
// and writeGuard.check, the real command path the guard uses. A compressor
// operand is a write; a read-only mode writes no file.
func TestA2WGCompressionTargets(t *testing.T) {
	for _, tc := range []struct {
		cmd, want string
	}{
		{"gzip /tmp/a2wg.txt", "/tmp/a2wg.txt"},
		{"gunzip /tmp/a2wg.gz", "/tmp/a2wg.gz"},
		{"xz -k /tmp/a2wg.tar", "/tmp/a2wg.tar"},
		{"gzip -c /tmp/a2wg.txt", ""},
		{"gzip --list /tmp/a2wg.txt", ""},
		{"gzip -t /tmp/a2wg.gz", ""},
		// A mode outside the read-only set reaches the operand loop, where a
		// leading-dash word is skipped instead of named as a write.
		{"gzip --best /tmp/a2wg.txt", "/tmp/a2wg.txt"},
	} {
		targets, ok := shellWriteTargets(tc.cmd)
		if !ok {
			t.Fatalf("shellWriteTargets(%q) ok=false, want true", tc.cmd)
		}
		if got := strings.Join(targets, "|"); got != tc.want {
			t.Fatalf("shellWriteTargets(%q)=%q, want %q", tc.cmd, got, tc.want)
		}
	}

	g := newWriteGuard()
	if reason, blocked := g.check("run_command", a2wg_cmdArgs("gzip /tmp/a2wg.txt")); !blocked ||
		!strings.Contains(reason, "never touched") {
		t.Fatalf("gzip write blocked=%v reason=%q, want unread-write refusal", blocked, reason)
	}
	gl := newWriteGuard()
	if _, blocked := gl.check("read_file", json.RawMessage(`{"path":"/tmp/a2wg.txt"}`)); blocked {
		t.Fatal("read_file must license the path, not block")
	}
	if reason, blocked := gl.check("run_command", a2wg_cmdArgs("gzip /tmp/a2wg.txt")); blocked {
		t.Fatalf("gzip after read blocked=%v reason=%q, want admit", blocked, reason)
	}
	if reason, blocked := gl.check("run_command", a2wg_cmdArgs("gzip -c /tmp/a2wg.txt")); blocked {
		t.Fatalf("gzip -c (stdout) blocked=%v reason=%q, want admit", blocked, reason)
	}
}

// TestA2WGFailClosedXargs drives failClosed through commandWriteTargets and
// writeGuard.check: a command whose destination cannot be named statically is a
// write with no readable path, so it is refused.
func TestA2WGFailClosedXargs(t *testing.T) {
	if targets, ok := shellWriteTargets("xargs -0 rm -f"); ok || targets != nil {
		t.Fatalf("shellWriteTargets(xargs)=(%q,%v), want fail-closed (nil,false)", targets, ok)
	}
	const want = "write with no readable path: name the target path, or state why the path cannot be read"
	g := newWriteGuard()
	if reason, blocked := g.check("run_command", a2wg_cmdArgs("xargs -0 rm -f")); !blocked || reason != want {
		t.Fatalf("xargs guard blocked=%v reason=%q, want true/%q", blocked, reason, want)
	}
	// Negative control: a command outside the registry that writes nothing is
	// not a write, so it stays admitted.
	c := newWriteGuard()
	if reason, blocked := c.check("run_command", a2wg_cmdArgs("echo hello")); blocked {
		t.Fatalf("echo guard blocked=%v reason=%q, want admit", blocked, reason)
	}
}

// TestA2WGRouterBudgetCap drives routerBudgetCap through its only caller,
// enforcingGate. The first gated tools/call spends the session's single token;
// the next, with a different state so the decision cache misses, is refused and
// the refusal names the configured max, not zero.
func TestA2WGRouterBudgetCap(t *testing.T) {
	d, _ := w28_env(t, w28_answer(0.95), 0)
	t.Cleanup(routerReset) // runs after t.Setenv restores the env, so no budget leaks into the next test
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	t.Setenv("WALSY_ROUTER_RETRY_BUDGET", "1")
	routerReset()

	frame := func(id int, state string) []byte {
		s, _ := json.Marshal(state)
		return []byte(`{"jsonrpc":"2.0","id":` + strconv.Itoa(id) +
			`,"method":"tools/call","params":{"state":` + string(s) +
			`,"name":"read_file","arguments":{"path":"/tmp/a2wg.txt"},` + w28_caps + `}}`)
	}
	if out, blocked := d.enforcingGate(frame(1, "a2wg budget first")); blocked {
		t.Fatalf("first gated call blocked=%v out=%s, want admit", blocked, out)
	}
	if left := routerBudgetLeft(); left != 0 {
		t.Fatalf("budget after first call=%d, want 0", left)
	}
	out, blocked := d.enforcingGate(frame(2, "a2wg budget second"))
	if !blocked {
		t.Fatal("second gated call blocked=false, want a budget refusal")
	}
	if !strings.Contains(string(out), "router tool budget spent (1 calls for this session)") {
		t.Fatalf("refusal=%s, want the configured max 1", out)
	}
}
