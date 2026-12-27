package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestR2StdinRunnerAndNestedShellFailClosed(t *testing.T) {
	cmdArgs := func(cmd string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"command": cmd})
		return b
	}
	for _, cmd := range []string{
		`echo "open('/tmp/x','w').write('x')" | python3`,
		`printf 'print(1)' | node`,
		`python3 < /tmp/script.py`,
		`sh -c "python3 -c 'open(\"/tmp/x\",\"w\")'"`,
	} {
		g := newWriteGuard()
		if _, blocked := g.check("run_command", cmdArgs(cmd)); !blocked {
			t.Errorf("command %q was not blocked; stdin/nested runner writes must fail closed", cmd)
		}
	}
	okArgs := cmdArgs("python3 --version")
	if _, blocked := newWriteGuard().check("run_command", okArgs); blocked {
		t.Fatal("python3 --version is read-only and must stay allowed")
	}
}

func TestR2MultiEditArrayIsAmbiguous(t *testing.T) {
	args := json.RawMessage(`{"path":"/tmp/r2-edit.txt","edits":[{"oldText":"a","newText":"b"}]}`)
	if !ambiguousWriteArgsForTool("edit_file", args) {
		t.Fatal("array body edits must be flagged ambiguous so diff/wipe precheck cannot be skipped")
	}
}

func TestR2DeferredLicenseNotCommittedOnBudgetDeny(t *testing.T) {
	resetRouterForTest(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeRouterConfig(t, home, "")
	t.Setenv("EVREN_API_KEY", "")
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	t.Setenv("WALSY_ROUTER_RETRY_BUDGET", "1")
	routerReset()
	t.Cleanup(routerReset)
	d := newDecisionBridge()
	initFrame := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{` + explicitCaps + `}}`)
	if _, blocked := d.enforcingGate(initFrame); blocked {
		t.Fatal("initialize must reset budget")
	}
	read := func(id int, path string) []byte {
		return []byte(`{"jsonrpc":"2.0","id":` + string(rune('0'+id)) + `,"method":"tools/call","params":{"name":"read_file","arguments":{"path":"` + path + `"},` + explicitCaps + `}}`)
	}
	licPath := "/tmp/r2-license-blocked.txt"
	if _, blocked := d.enforcingGate(read(2, "/tmp/r2-budget-spender.txt")); blocked {
		t.Fatal("first read should spend the single budget token")
	}
	if _, blocked := d.enforcingGate(read(3, licPath)); !blocked {
		t.Fatal("second read must be budget-refused")
	}
	if _, blocked := d.enforcingGate(initFrame); blocked {
		t.Fatal("second initialize must reset budget")
	}
	write := []byte(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"write_file","arguments":{"path":"` + licPath + `","content":"x"},` + explicitCaps + `}}`)
	if _, blocked := d.enforcingGate(write); !blocked {
		t.Fatal("write to a path whose read was budget-refused must stay blocked")
	}
}

func TestR2RegistryAndAuditRejectSymlinkedStateRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	outside := filepath.Join(home, "outside-state")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, ".walsy-system1")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := writeRegistryLines([]provider{{Name: "R2", Base: "http://127.0.0.1:1", KeyEnv: "K"}}); err == nil {
		t.Fatal("writeRegistryLines followed a symlinked state root")
	}
	if _, err := os.Stat(filepath.Join(outside, "providers.txt")); !os.IsNotExist(err) {
		t.Fatalf("providers.txt was written outside state root: %v", err)
	}
	auditDirForget(home)
	t.Cleanup(func() { auditDirForget(home) })
	if auditDirReady(home) {
		t.Fatal("auditDirReady accepted a symlinked state root")
	}
	routerAudit("gate", "reason", "r2-symlink-test")
	if _, err := os.Stat(filepath.Join(outside, routerAuditName)); !os.IsNotExist(err) {
		t.Fatalf("audit row followed a symlinked state root: %v", err)
	}
}
