package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gate_repo returns the module root for this test package.
func gate_repo(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// gate_exec runs bin in dir and returns stdout, stderr and the real exit code.
func gate_exec(t *testing.T, dir, bin string, args ...string) (string, string, int) {
	t.Helper()
	return gate_execEnv(t, dir, nil, bin, args...)
}

func gate_headerLines(lines []string) []string {
	for i, line := range lines {
		if strings.HasPrefix(line, `cd "$(dirname "$0")/.."`) {
			return lines[:i+1]
		}
	}
	return nil
}

// gate_execEnv is gate_exec with extra environment entries appended.
func gate_execEnv(t *testing.T, dir string, extraEnv []string, bin string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), extraEnv...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("run %s: %v", bin, err)
		}
		code = ee.ExitCode()
	}
	return out.String(), errOut.String(), code
}

// gate_buildCLI builds a gate binary once so the test sees its real exit code.
// `go run` collapses every non-zero child exit to 1, which hides the 1-vs-2
// distinction the gates rely on.
func gate_buildCLI(t *testing.T, pkg string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), filepath.Base(pkg))
	cmd := exec.Command("go", "build", "-o", bin, pkg)
	cmd.Dir = gate_repo(t)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", pkg, err, out)
	}
	return bin
}

// gate_replica copies one checker script into a throwaway module so its exit
// code can be tested without the real repo's state.
func gate_replica(t *testing.T, scriptName string, scriptBody []byte, appTest string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "internal", "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "scripts", scriptName)
	if err := os.WriteFile(script, scriptBody, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module replica\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "internal", "app", "app_test.go"), []byte(appTest), 0o644); err != nil {
		t.Fatal(err)
	}
	return script
}

func gate_scriptBody(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(gate_repo(t), "scripts", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// gate_runBlock extracts the bash body of the first `run: |` step in a
// workflow, so a workflow assertion is executed rather than pattern-matched.
func gate_runBlock(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) != "run: |" {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		var out strings.Builder
		for _, sub := range lines[i+1:] {
			if strings.TrimSpace(sub) == "" {
				out.WriteString("\n")
				continue
			}
			if len(sub)-len(strings.TrimLeft(sub, " ")) <= indent {
				break
			}
			out.WriteString(sub[indent+2:] + "\n")
		}
		return out.String()
	}
	t.Fatalf("%s has no run: | block", path)
	return ""
}

// gate_workflowDir writes one hostile workflow into a throwaway tree.
func gate_workflowDir(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	wf := filepath.Join(dir, ".github", "workflows")
	if err := os.MkdirAll(wf, 0o755); err != nil {
		t.Fatal(err)
	}
	if body != "" {
		if err := os.WriteFile(filepath.Join(wf, "hostile.yml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// gate_simTest is a module body with 1+n `func Test` lines plus a sub-benchmark,
// so checker_sim's floor, cache test and bench check can all pass.
func gate_simTest(n int) string {
	var b strings.Builder
	b.WriteString("package app\n\nimport \"testing\"\n\n")
	b.WriteString("func TestNoDiskCacheDirOnMCPStart(t *testing.T) {}\n")
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "func TestG%03d(t *testing.T) {}\n", i)
	}
	b.WriteString("func BenchmarkSOStateBuild(b *testing.B) {\n\tb.Run(\"state_build\", func(b *testing.B) {\n\t\tfor i := 0; i < b.N; i++ {\n\t\t}\n\t})\n}\n")
	return b.String()
}

// checker_sim.sh's 757-test floor must accept exactly 757 and reject 756, with
// every other check green so the floor alone decides the verdict.
func TestGateCheckerSimFloorBites(t *testing.T) {
	body := gate_scriptBody(t, "checker_sim.sh")
	skipLive := []string{"CHECKER_SIM_SKIP_LIVE=1", "GOCACHE=" + os.Getenv("GOCACHE")}

	passScript := gate_replica(t, "checker_sim.sh", body, gate_simTest(756)) // 756+1 = 757
	out, _, code := gate_execEnv(t, filepath.Dir(filepath.Dir(passScript)), skipLive, "bash", passScript)
	if code != 0 {
		t.Fatalf("757-test replica exited %d:\n%s", code, out)
	}
	for _, want := range []string{
		"PASS tests>=757 (757)",
		"PASS cache-dir",
		"PASS bench-so-state",
		"checker-sim: 3 PASS 0 FAIL 1 SKIP",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("pass replica missing %q:\n%s", want, out)
		}
	}

	brokenScript := gate_replica(t, "checker_sim.sh", body, gate_simTest(755)) // 755+1 = 756
	out, _, code = gate_execEnv(t, filepath.Dir(filepath.Dir(brokenScript)), skipLive, "bash", brokenScript)
	if code == 0 {
		t.Fatalf("gate accepted a repo below its floor:\n%s", out)
	}
	for _, want := range []string{
		"FAIL tests>=757 (756)",
		"checker-sim: 2 PASS 1 FAIL 1 SKIP",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("broken replica missing %q:\n%s", want, out)
		}
	}
}

// gate_auditTest builds the audit replica body with the named tests.
func gate_auditTest(names []string) string {
	var b strings.Builder
	b.WriteString("package app\n\nimport \"testing\"\n\n")
	for _, n := range names {
		fmt.Fprintf(&b, "func %s(t *testing.T) {}\n", n)
	}
	return b.String()
}

// checker_audit.sh must fail when one of its -run names no longer exists: a
// name mismatch makes `go test -run` exit 0 with zero tests run.
func TestGateCheckerAuditFailsOnVanishedName(t *testing.T) {
	body := gate_scriptBody(t, "checker_audit.sh")
	names := []string{
		"TestRelayLogRecordsOutcomeWithoutPayload",
		"TestBridgeLogsBothDirections",
		"TestAuditRotatesAtCap",
		"TestItem2APILogsFromAuditJSONL",
		"TestLogsSheetRendersRecordedCall",
	}

	passScript := gate_replica(t, "checker_audit.sh", body, gate_auditTest(names))
	out, _, code := gate_exec(t, filepath.Dir(filepath.Dir(passScript)), "bash", passScript)
	if code != 0 {
		t.Fatalf("audit replica exited %d:\n%s", code, out)
	}
	if !strings.Contains(out, "AUDIT-OK") {
		t.Fatalf("pass replica missing AUDIT-OK:\n%s", out)
	}

	brokenScript := gate_replica(t, "checker_audit.sh", body, gate_auditTest(names[:4]))
	out, errOut, code := gate_exec(t, filepath.Dir(filepath.Dir(brokenScript)), "bash", brokenScript)
	if code == 0 {
		t.Fatalf("gate passed with a vanished -run name:\n%s", out)
	}
	if strings.Contains(out, "AUDIT-OK") {
		t.Fatalf("gate printed AUDIT-OK after a vanished -run name:\n%s", out)
	}
	// The reason goes to stderr: stdout is the go test log it replays.
	if !strings.Contains(errOut, "checker-audit:") {
		t.Fatalf("gate did not explain the zero-match failure:\nstdout:\n%s\nstderr:\n%s", out, errOut)
	}

	// Subtests must not stand in for a missing top-level test: one test with
	// several subtests would otherwise reach the expected count alone.
	inflated := strings.Replace(gate_auditTest(names[:4]), "func TestBridgeLogsBothDirections(t *testing.T) {}",
		"func TestBridgeLogsBothDirections(t *testing.T) {\n\tt.Run(\"a\", func(t *testing.T) {})\n\tt.Run(\"b\", func(t *testing.T) {})\n\tt.Run(\"c\", func(t *testing.T) {})\n}",
		1)
	if inflated == gate_auditTest(names[:4]) {
		t.Fatal("replica fixture no longer contains TestBridgeLogsBothDirections")
	}
	inflatedScript := gate_replica(t, "checker_audit.sh", body, inflated)
	out, errOut, code = gate_exec(t, filepath.Dir(filepath.Dir(inflatedScript)), "bash", inflatedScript)
	if code == 0 {
		t.Fatalf("gate counted subtest PASS lines as named tests:\n%s", out)
	}
	if !strings.Contains(errOut, "checker-audit: expected 5 named tests to pass, saw 4") {
		t.Fatalf("gate miscounted: stderr:\n%s\nstdout:\n%s", errOut, out)
	}

	// A named test that exists but fails must also fail the gate.
	failing := strings.Replace(gate_auditTest(names), "func TestAuditRotatesAtCap(t *testing.T) {}",
		"func TestAuditRotatesAtCap(t *testing.T) { t.Fatal(\"rotated wrongly\") }", 1)
	if failing == gate_auditTest(names) {
		t.Fatal("replica fixture no longer contains TestAuditRotatesAtCap")
	}
	failScript := gate_replica(t, "checker_audit.sh", body, failing)
	out, _, code = gate_exec(t, filepath.Dir(filepath.Dir(failScript)), "bash", failScript)
	if code == 0 {
		t.Fatalf("gate passed with a failing named test:\n%s", out)
	}
	if strings.Contains(out, "AUDIT-OK") {
		t.Fatalf("gate printed AUDIT-OK after a failing test:\n%s", out)
	}

	// A renamed test whose name only shares the old prefix must not stand in
	// for the vanished name: unanchored -run alternatives match substrings.
	lookalike := strings.Replace(gate_auditTest(names), "TestAuditRotatesAtCap", "TestAuditRotatesAtCapV2", 1)
	if lookalike == gate_auditTest(names) {
		t.Fatal("replica fixture no longer contains TestAuditRotatesAtCap")
	}
	lookScript := gate_replica(t, "checker_audit.sh", body, lookalike)
	out, errOut, code = gate_exec(t, filepath.Dir(filepath.Dir(lookScript)), "bash", lookScript)
	if code == 0 {
		t.Fatalf("gate accepted a lookalike -run name:\n%s", out)
	}
	if strings.Contains(out, "AUDIT-OK") {
		t.Fatalf("gate printed AUDIT-OK for a lookalike name:\n%s", out)
	}
	if !strings.Contains(errOut, "checker-audit: expected 5 named tests to pass, saw 4") {
		t.Fatalf("gate miscounted a lookalike name: stderr:\n%s\nstdout:\n%s", errOut, out)
	}

	// grep can print nothing (missing binary, or a failing pipe); an empty
	// count made `[ "" -lt 5 ]` error inside `if` and the script fell through
	// to AUDIT-OK with zero tests counted.
	emptyCount := strings.Replace(string(body), `| grep -c '^--- PASS: Test'`, "| true", 1)
	if emptyCount == string(body) {
		t.Fatal("checker_audit.sh no longer counts PASS lines with grep -c")
	}
	emptyCountScript := gate_replica(t, "checker_audit.sh", []byte(emptyCount), gate_auditTest(names))
	out, errOut, code = gate_exec(t, filepath.Dir(filepath.Dir(emptyCountScript)), "bash", emptyCountScript)
	if code == 0 {
		t.Fatalf("gate accepted an unparseable pass count:\n%s", out)
	}
	if strings.Contains(out, "AUDIT-OK") {
		t.Fatalf("gate printed AUDIT-OK with no pass count:\n%s", out)
	}
	if !strings.Contains(errOut, "could not count passing tests") {
		t.Fatalf("gate did not name the unparseable count: stderr:\n%s", errOut)
	}

	// The workflow guards are bash run blocks; a hostile `- uses:` line and
	// an empty workflows directory must both fail instead of printing "all
	// actions pinned", and an empty `git ls-files` must not scan nothing.
	shaBlock := gate_runBlock(t, filepath.Join(gate_repo(t), ".github", "workflows", "sha-pinned-actions.yml"))
	hostile := gate_workflowDir(t, "name: hostile\non: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: attacker/evil-action@main\n")
	out, errOut, code = gate_exec(t, hostile, "bash", "-c", shaBlock)
	if code == 0 {
		t.Fatalf("sha-pin scan accepted a dash-form unpinned action:\n%s", out)
	}
	if !strings.Contains(out, "unpinned action") {
		t.Fatalf("sha-pin scan did not name the unpinned action: stdout:\n%s\nstderr:\n%s", out, errOut)
	}

	emptyWF := gate_workflowDir(t, "")
	out, _, code = gate_exec(t, emptyWF, "bash", "-c", shaBlock)
	if code == 0 {
		t.Fatalf("sha-pin scan passed with zero workflow files:\n%s", out)
	}
	if !strings.Contains(out, "no workflow files inspected") {
		t.Fatalf("sha-pin scan did not demand a file floor: stdout:\n%s", out)
	}

	pinned := gate_workflowDir(t, "name: pinned\non: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout@1af3b93b6815bc44a9784bd300feb67ff0d1eeb3 # v6\n")
	out, errOut, code = gate_exec(t, pinned, "bash", "-c", shaBlock)
	if code != 0 {
		t.Fatalf("sha-pin scan rejected a pinned dash-form action: stdout:\n%s\nstderr:\n%s", out, errOut)
	}
	if !strings.Contains(out, "all actions pinned") {
		t.Fatalf("sha-pin scan lost its success line:\n%s", out)
	}

	secBlock := gate_runBlock(t, filepath.Join(gate_repo(t), ".github", "workflows", "secret-scanning-push-protection.yml"))
	out, errOut, code = gate_exec(t, t.TempDir(), "bash", "-c", secBlock)
	if code == 0 {
		t.Fatalf("secret scan passed with no tracked files:\n%s", out)
	}
	if !strings.Contains(out, "no tracked files scanned") {
		t.Fatalf("secret scan did not demand a file floor: stdout:\n%s\nstderr:\n%s", out, errOut)
	}

	// verify.sh must refuse to run when a tool it counts with is absent.
	out, errOut, code = gate_execEnv(t, gate_repo(t), []string{"PATH=" + t.TempDir()}, "bash", filepath.Join(gate_repo(t), "scripts", "verify.sh"))
	if code == 0 {
		t.Fatalf("verify.sh ran without go/gofmt/grep on PATH:\n%s", out)
	}
	if !strings.Contains(errOut, "verify: missing required tool: go") {
		t.Fatalf("verify.sh did not name the missing tool: stderr:\n%s", errOut)
	}
	if !strings.Contains(out, "EXIT=1") {
		t.Fatalf("verify.sh lost its EXIT verdict line: stdout:\n%s", out)
	}
}

func TestVerifyStage6ScansWorkingTreeGoFiles(t *testing.T) {
	root := gate_repo(t)
	lines := strings.Split(string(gate_scriptBody(t, "verify.sh")), "\n")
	header := gate_headerLines(lines)
	if len(header) == 0 {
		t.Fatal("verify.sh header missing")
	}
	script := append([]string{}, header...)
	inStage := false
	for _, line := range lines[len(header):] {
		if strings.HasPrefix(line, `echo "== 6/10`) {
			inStage = true
		}
		if inStage {
			if strings.HasPrefix(line, `echo "== 7/10`) {
				break
			}
			script = append(script, line)
		}
	}
	for i, line := range script {
		if strings.HasPrefix(line, `cd "$(dirname "$0")/.."`) {
			script[i] = "cd " + fmt.Sprintf("%q", root)
		}
	}
	script = append(script, "echo STAGE6-REACHED")
	scriptPath := filepath.Join(t.TempDir(), "stage6.sh")
	if err := os.WriteFile(scriptPath, []byte(strings.Join(script, "\n")+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	out, errOut, code := gate_exec(t, root, "bash", scriptPath)
	if code != 0 || !strings.Contains(out, "STAGE6-REACHED") {
		t.Fatalf("stage 6: code=%d stdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	want := 0
	for _, pattern := range []string{"internal/app/*.go", "internal/app/web/*", "cmd/*/*.go"} {
		matches, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			t.Fatal(err)
		}
		want += len(matches)
	}
	err := filepath.WalkDir(filepath.Join(root, "scripts"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			want++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got := 0
	for _, line := range strings.Split(out, "\n") {
		if _, err := fmt.Sscanf(line, "ascii clean: %d files", &got); err == nil {
			break
		}
	}
	if got != want {
		t.Fatalf("stage 6 scanned %d files, want %d: stdout:\n%s", got, want, out)
	}

	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	git := "#!/usr/bin/env bash\nif [ \"$1\" = ls-files ]; then echo injected-git-failure >&2; exit 1; fi\nexec /usr/bin/git \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(git), 0o755); err != nil {
		t.Fatal(err)
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	out, errOut, code = gate_execEnv(t, root, []string{"PATH=" + bin + ":" + filepath.Dir(goBin) + ":/usr/bin:/bin"}, "bash", scriptPath)
	if code != 0 || !strings.Contains(out, "STAGE6-REACHED") {
		t.Fatalf("stage 6 depended on git: code=%d stdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	if strings.Contains(errOut, "injected-git-failure") {
		t.Fatalf("stage 6 invoked git ls-files: stderr:\n%s", errOut)
	}
}

func TestVerifyStage4FailsOnMissingTestGlob(t *testing.T) {
	lines := strings.Split(string(gate_scriptBody(t, "verify.sh")), "\n")
	header := gate_headerLines(lines)
	if len(header) == 0 {
		t.Fatal("verify.sh header missing")
	}
	script := append([]string{}, header...)
	var block []string
	for _, line := range lines[len(header):] {
		if block == nil {
			if strings.HasPrefix(line, "app_tests=") {
				block = append(block, line)
			}
			continue
		}
		block = append(block, line)
		if strings.HasPrefix(line, `echo "app test functions`) {
			break
		}
	}
	if len(block) == 0 {
		t.Fatal("verify.sh stage 4 count block missing")
	}
	empty := t.TempDir()
	for i, line := range script {
		if strings.HasPrefix(line, `cd "$(dirname "$0")/.."`) {
			script[i] = "cd " + fmt.Sprintf("%q", empty)
		}
	}
	script = append(append(script, block...), "echo STAGE4-REACHED")
	scriptPath := filepath.Join(t.TempDir(), "stage4.sh")
	if err := os.WriteFile(scriptPath, []byte(strings.Join(script, "\n")+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	out, _, code := gate_execEnv(t, empty, []string{"PATH=" + filepath.Dir(goBin) + ":/usr/bin:/bin"}, "bash", scriptPath)
	if code == 0 {
		t.Fatalf("stage 4 passed with missing test glob: stdout:\n%s", out)
	}
	if strings.Contains(out, "STAGE4-REACHED") {
		t.Fatalf("stage 4 continued after empty count: stdout:\n%s", out)
	}
}

// The recondigest gate must exit 0 on a report that carries the file hash
// and non-zero without a digest line when the report carries none. A
// top-level digest is reported metadata, not the file hash, so it does not
// stand in for it.
func TestGateRecondigestExitCodes(t *testing.T) {
	bin := gate_buildCLI(t, "./scripts/recondigest")
	dir := t.TempDir()
	hash := strings.Repeat("a", 64)
	good := filepath.Join(dir, "good.json")
	if err := os.WriteFile(good, []byte(`{"kind":"macho","target":{"file_sha256":"`+hash+`"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code := gate_exec(t, dir, bin, good)
	if code != 0 {
		t.Fatalf("good report exit = %d, want 0", code)
	}
	for _, want := range []string{"artifact digest: " + hash, "artifact kind: macho"} {
		if !strings.Contains(out, want) {
			t.Fatalf("good report missing %q:\n%s", want, out)
		}
	}

	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte(`{"kind":"macho"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := gate_exec(t, dir, bin, bad)
	if code == 0 {
		t.Fatal("gate passed with no digest")
	}
	if strings.Contains(out, "artifact digest:") {
		t.Fatalf("digest line printed with no digest:\n%s", out)
	}
	if !strings.Contains(errOut, "no target.file_sha256") {
		t.Fatalf("stderr = %q, want no-digest error", errOut)
	}

	metadata := filepath.Join(dir, "metadata.json")
	if err := os.WriteFile(metadata, []byte(`{"digest":"sha-main","uuid":"u-1","kind":"macho"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut, code = gate_exec(t, dir, bin, metadata)
	if code == 0 {
		t.Fatal("gate passed on metadata alone")
	}
	if strings.Contains(out, "artifact digest:") {
		t.Fatalf("digest line printed from reported metadata:\n%s", out)
	}
	if !strings.Contains(errOut, "no target.file_sha256") {
		t.Fatalf("stderr = %q, want no-digest error", errOut)
	}

	if _, _, code := gate_exec(t, dir, bin); code != 2 {
		t.Fatalf("usage exit = %d, want 2", code)
	}
}

// The asciiscan gate must exit 0 on clean files, 1 naming the line on a high
// byte, and 2 on an empty list (verify.sh builds the list from globs).
func TestGateAsciiscanExitCodes(t *testing.T) {
	bin := gate_buildCLI(t, "./scripts/asciiscan")
	dir := t.TempDir()
	clean := filepath.Join(dir, "clean.go")
	if err := os.WriteFile(clean, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code := gate_exec(t, dir, bin, clean)
	if code != 0 {
		t.Fatalf("clean exit = %d, want 0", code)
	}
	if out != "ascii clean: 1 files\n" {
		t.Fatalf("clean stdout = %q", out)
	}

	bad := filepath.Join(dir, "bad.go")
	if err := os.WriteFile(bad, []byte("ok\n\xff\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, errOut, code := gate_exec(t, dir, bin, bad)
	if code != 1 {
		t.Fatalf("bad exit = %d, want 1", code)
	}
	if !strings.Contains(errOut, "non-ascii: "+bad+":2") {
		t.Fatalf("stderr = %q, want non-ascii at line 2", errOut)
	}

	if _, _, code := gate_exec(t, dir, bin); code != 2 {
		t.Fatalf("empty list exit = %d, want 2", code)
	}
}

// A test bundle that collects zero files would still upload a MANIFEST and
// pass the upload step, so the workflow must fail on an empty collection.
func TestGateTestBundleRequiresFiles(t *testing.T) {
	block := gate_runBlock(t, filepath.Join(gate_repo(t), ".github", "workflows", "test-bundle.yml"))
	run := func(dir string) (string, string, int) {
		return gate_execEnv(t, dir, []string{
			"RUNNER_TEMP=" + filepath.Join(dir, "tmp"),
			"GITHUB_SHA=deadbeef",
		}, "bash", "-c", block)
	}

	empty := t.TempDir()
	_, errOut, code := run(empty)
	if code == 0 {
		t.Fatal("empty test tree passed the bundle step")
	}
	if !strings.Contains(errOut, "no test files collected") {
		t.Fatalf("stderr = %q, want no-test-files error", errOut)
	}

	good := t.TempDir()
	if err := os.MkdirAll(filepath.Join(good, "tests", "testdata"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(good, "tests", "testdata", "x_test.go"), []byte("package x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code := run(good)
	if code != 0 {
		t.Fatalf("one-test tree exit = %d, want 0", code)
	}
	if !strings.Contains(out, "files: 1") {
		t.Fatalf("manifest missing file count:\n%s", out)
	}
}

// collect-tests.sh must fail when find cannot enumerate the tree, instead of
// silently passing a --check run that never saw a stray test file.
func TestGateCollectTestsFailsWhenFindFails(t *testing.T) {
	root := t.TempDir()
	scriptDir := filepath.Join(root, "scripts")
	binDir := filepath.Join(root, "bin")
	for _, dir := range []string{scriptDir, binDir, filepath.Join(root, "tests", "testdata")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script := filepath.Join(scriptDir, "collect-tests.sh")
	if err := os.WriteFile(script, gate_scriptBody(t, "collect-tests.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "find"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "real_test.go"), []byte("package x\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, errOut, code := gate_execEnv(t, root, []string{"PATH=" + binDir + ":/usr/bin:/bin"}, "bash", script, "--check")
	if code == 0 {
		t.Fatalf("collect-tests --check passed after find failed:\n%s", out)
	}
	if !strings.Contains(errOut, "test layout: find failed") {
		t.Fatalf("stderr = %q, want find failure", errOut)
	}
}
func TestRepinEvidenceUsesRepoRootAndRecordsEvidencecheckExit(t *testing.T) {
	script, err := os.ReadFile("repin-evidence.sh")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("bash", "-n", "repin-evidence.sh").CombinedOutput(); err != nil {
		t.Fatalf("bash -n: %v\n%s", err, out)
	}
	root := t.TempDir()
	outPath := filepath.Join(root, "fg-final.txt")
	rendered := strings.ReplaceAll(string(script), "/tmp/fg-final.txt", outPath)
	scriptPath := filepath.Join(root, "scripts", "repin-evidence.sh")
	if err := os.MkdirAll(filepath.Join(root, "scripts", "finalgate", "evidence"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "scripts", "verifykit", "cmd", "evidencecheck"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scriptPath, []byte(rendered), 0700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	fakeGo := `#!/bin/sh
if [ ! -d scripts/finalgate ] || [ ! -d scripts/verifykit/cmd/evidencecheck ]; then
  echo "BAD_CWD=$PWD" >&2
  exit 9
fi
case "$*" in
  *evidencecheck*) exit 7 ;;
  *finalgate*) echo "VERDICT PASS"; exit 0 ;;
  *) exit 8 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(fakeGo), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "pgrep"), []byte("#!/bin/sh\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "sleep"), []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", scriptPath)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("repin script: %v\n%s", err, out)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	if !strings.Contains(text, "FINALGATE_EXIT=0") || !strings.Contains(text, "EVIDENCECHECK_EXIT=7") {
		t.Fatalf("log = %q, want FINALGATE_EXIT=0 and EVIDENCECHECK_EXIT=7", text)
	}
	cur, err := os.ReadFile(filepath.Join(root, "scripts", "finalgate", "evidence", "FINALGATE-CURRENT.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cur), "VERDICT PASS") {
		t.Fatalf("FINALGATE-CURRENT.txt = %q, want VERDICT PASS", cur)
	}
}
