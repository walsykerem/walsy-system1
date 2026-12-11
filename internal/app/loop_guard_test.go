package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// loopGuardSymlinkFixture builds two files whose cleaned spellings match while
// the symlink path reaches the second file through the OS.
func loopGuardSymlinkFixture(t *testing.T) (primed, alias string) {
	t.Helper()
	root := t.TempDir()
	deep := filepath.Join(root, "sub", "deep")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(deep, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(root, "victim.txt"), filepath.Join(root, "sub", "victim.txt")} {
		if err := os.WriteFile(p, []byte("original\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(root, "victim.txt"), root + "/link/../victim.txt"
}

func loopGuardPrimedBridge(t *testing.T, primed string) *decisionBridge {
	t.Helper()
	audCEnv(t)
	d := newDecisionBridge()
	if out, blocked := d.enforcingGate(audCFrame(t, 1, "read_file", `{"path":"`+primed+`"}`)); blocked {
		t.Fatalf("priming read blocked: %s", out)
	}
	return d
}

func TestLoopGuardShellScriptWriterFailsClosed(t *testing.T) {
	root := t.TempDir()
	primed := filepath.Join(root, "primed.txt")
	unread := filepath.Join(root, "unread.txt")
	script := filepath.Join(root, "writer.sh")
	if err := os.WriteFile(primed, []byte("original\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("printf changed > "+unread+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	guard := newWriteGuard()
	readArgs, err := json.Marshal(map[string]string{"path": primed})
	if err != nil {
		t.Fatal(err)
	}
	if reason, writes := guard.check("read_file", readArgs); writes || reason != "" {
		t.Fatalf("priming read: reason=%q writes=%v", reason, writes)
	}
	runArgs, err := json.Marshal(map[string]string{"command": "bash " + script})
	if err != nil {
		t.Fatal(err)
	}
	if reason, writes := guard.check("bash", runArgs); !writes || reason == "" {
		t.Fatalf("shell script write was forwarded: reason=%q writes=%v", reason, writes)
	}
}

func TestLoopGuardSymlinkDotdotWriteNotLicensed(t *testing.T) {
	primed, alias := loopGuardSymlinkFixture(t)
	d := loopGuardPrimedBridge(t, primed)
	out, blocked := d.enforcingGate(audCFrame(t, 2, "write_file",
		`{"path":"`+alias+`","content":"changed"}`))
	if !blocked {
		t.Fatalf("symlink dotdot write was forwarded: %s", out)
	}
}

func TestLoopGuardSymlinkDotdotRedirectNotLicensed(t *testing.T) {
	primed, alias := loopGuardSymlinkFixture(t)
	d := loopGuardPrimedBridge(t, primed)
	args, err := json.Marshal(map[string]string{"command": "printf changed > " + alias})
	if err != nil {
		t.Fatal(err)
	}
	out, blocked := d.enforcingGate(audCFrame(t, 2, "bash", string(args)))
	if !blocked {
		t.Fatalf("symlink dotdot redirect was forwarded: %s", out)
	}
}
