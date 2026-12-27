// Command relay56 drives the shipped relay binary over stdio and asserts the
// refusals it must make, with a local fake decision endpoint so every label is
// deterministic. Upstream is `cat`, which echoes each forwarded frame back, so
// a pass-through is observable instead of inferred from silence.
//
// Kept in the repo: an evidence harness under /tmp is deleted by a restart and
// then the claims it backed cannot be replayed.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"walsy-system1/scripts/verifykit"
)

// bin is the shipped binary, resolved on first use: a package-level lookup
// would make `go test ./...` fail in a tree that has not been built yet.
var bin string

func resolveBin() string {
	if bin != "" {
		return bin
	}
	if v := os.Getenv("RELAY56_BIN"); v != "" {
		bin = v
		return bin
	}
	dir, err := os.Getwd()
	if err != nil {
		die(fmt.Errorf("relay56: working directory: %w", err))
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			die(fmt.Errorf("relay56: no go.mod above %s; set RELAY56_BIN to a built walsy-system1", dir))
		}
		dir = parent
	}
	path := filepath.Join(dir, "walsy-system1")
	if _, err := os.Stat(path); err != nil {
		die(fmt.Errorf("relay56: %s is missing; build it with CGO_ENABLED=0 go build -trimpath -buildvcs=false -o walsy-system1 ./cmd/walsy-system1 or set RELAY56_BIN", path))
	}
	bin = path
	return bin
}

type frame struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type client struct {
	in      io.WriteCloser
	r       *bufio.Reader
	cmd     *exec.Cmd
	home    string
	waitMu  sync.Mutex
	waiters map[int]chan map[string]any
	done    chan struct{}
}

var (
	mu    sync.Mutex
	queue []answer
	fail  int
	pass  int
	// wantChecks is the number of PASS lines this harness prints. A run that
	// silently drops a check still exits 0, so main() compares the count too.
	wantChecks = 28
)

type answer struct {
	Choice string  `json:"choice"`
	Conf   float64 `json:"confidence"`
}

func script(a ...answer) {
	mu.Lock()
	defer mu.Unlock()
	queue = a
}

func next() answer {
	a, _ := nextWithScript()
	return a
}

func nextWithScript() (answer, bool) {
	mu.Lock()
	defer mu.Unlock()
	if len(queue) == 0 {
		return answer{Choice: "yes", Conf: 0.95}, false
	}
	a := queue[0]
	queue = queue[1:]
	return a, true
}

// endpoint is the fake System One: it answers the shape gate.go parses.
func endpoint() string {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Questions map[string]struct {
				Criteria map[string]any `json:"criteria"`
			} `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		a, scripted := nextWithScript()
		if !scripted && a.Choice == "yes" {
			for _, q := range req.Questions {
				if _, ok := q.Criteria["yes"]; ok {
					continue
				}
				if _, ok := q.Criteria["read"]; ok {
					a.Choice = "read"
				} else if _, ok := q.Criteria["unread"]; ok {
					a.Choice = "unread"
				}
				break
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"answers": map[string]any{"gate": map[string]any{
				"type": "choice", "choice": a.Choice, "confidence": a.Conf,
			}},
		})
	})
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		die(err)
	}
	go func() { _ = http.Serve(l, mux) }()
	return "http://" + l.Addr().String() + "/v1/systemone"
}

func die(err error) {
	fmt.Println("FAIL harness:", err)
	os.Exit(2)
}

// readNoFollow keeps fixed /tmp harness paths from following a planted symlink
// or reading through a hardlink to another user's file.
func readNoFollow(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|noFollowOpenFlag|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// O_NONBLOCK keeps a planted FIFO from blocking the open; reject its inode
	// before any read, as the receipt store does.
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("unsafe harness inode (not regular): %s", path)
	}
	if err := rejectHardlink(f, path); err != nil {
		return nil, err
	}
	return io.ReadAll(f)
}

func rejectHardlink(f *os.File, path string) error {
	if n, ok := hardlinkCount(f); ok && n > 1 {
		return fmt.Errorf("hardlinked harness path: %s", path)
	}
	return nil
}

// writeNoFollow replaces a fixed harness path without following a symlink or
// truncating a hardlinked victim: the old link is removed, then the new file is
// created exclusively with private permissions.
func writeNoFollow(path string, data []byte) error {
	_ = os.Remove(path)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollowOpenFlag, 0600)
	if err != nil {
		return err
	}
	if err := rejectHardlink(f, path); err != nil {
		f.Close()
		return err
	}
	n, err := f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	return err
}

// shaFile hashes a file by path; used for the transcript's provenance header.
func shaFile(path string) string {
	b, err := readNoFollow(path)
	if err != nil {
		die(err)
	}
	return verifykit.SHA256Hex(b)
}

func sourceRoot() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		die(fmt.Errorf("runtime.Caller failed"))
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}

// shippedHash reads the shipped artifact identity from the manifest. Hashing a
// rebuilt binary here made the transcript fail on every source edit.
func shippedHash() string {
	b, err := readNoFollow(filepath.Join(sourceRoot(), "walsy-system1.digest.json"))
	if err != nil {
		die(err)
	}
	var manifest struct {
		Target struct {
			FileSHA256 string `json:"file_sha256"`
		} `json:"target"`
	}
	if err := json.Unmarshal(b, &manifest); err != nil {
		die(err)
	}
	if len(manifest.Target.FileSHA256) != 64 || !isHex64(manifest.Target.FileSHA256) {
		die(fmt.Errorf("manifest file_sha256 = %q, want 64 hex chars", manifest.Target.FileSHA256))
	}
	return manifest.Target.FileSHA256
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// shaSource resolves a tracked test symlink before hashing the real file.
func shaSource(path string) string {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		die(err)
	}
	return shaFile(resolved)
}

// buildTestBin makes a throwaway copy of the current source with only the
// baked SO endpoint replaced. Production source and the shipped binary are
// untouched; the transcript records both hashes so the limit is visible.
func buildTestBin(ep string) string {
	root := sourceRoot()
	dir, err := os.MkdirTemp("", "relay56-testbin-")
	if err != nil {
		die(err)
	}
	out := filepath.Join(dir, "relay56-test")
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-X walsy-system1/internal/app.soEndpointDefaultBase="+ep, "-o", out, "./cmd/walsy-system1")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=")
	if b, err := cmd.CombinedOutput(); err != nil {
		die(fmt.Errorf("build test binary: %v\n%s", err, b))
	}
	return out
}

func newClient(in io.WriteCloser, r *bufio.Reader, cmd *exec.Cmd, home string) *client {
	c := &client{in: in, r: r, cmd: cmd, home: home, waiters: make(map[int]chan map[string]any), done: make(chan struct{})}
	go c.readLoop()
	return c
}

// readLoop is the single owner of c.r: it routes replies by id and ignores
// metric lines and frames nobody is waiting for.
func (c *client) readLoop() {
	defer close(c.done)
	for {
		line, err := c.r.ReadString('\n')
		if err != nil {
			return
		}
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) != nil {
			continue
		}
		v, ok := m["id"].(float64)
		if !ok {
			continue
		}
		id := int(v)
		c.waitMu.Lock()
		ch := c.waiters[id]
		delete(c.waiters, id)
		c.waitMu.Unlock()
		if ch != nil {
			ch <- m
		}
	}
}

func spawn(ep string) *client {
	// A private HOME isolates the audit log so checkReason can read back the
	// exact reason code the relay recorded without touching the user's own.
	home, err := os.MkdirTemp("", "relay56-home-")
	if err != nil {
		die(err)
	}
	// Grant the E1 promotion preconditions so enforcing mode reaches the
	// guards this transcript exercises. This is a test fixture, not a release
	// approval: docs/TODO.md keeps M1 blocked.
	stateDir := filepath.Join(home, ".walsy-system1")
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		die(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "config.txt"),
		[]byte("m1_approval_owner=relay56-suite\nso_go_confidence=0.9\n"), 0600); err != nil {
		die(err)
	}
	cmd := exec.Command(resolveBin(), "cat")
	env := make([]string, 0, len(os.Environ())+7)
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name == "WALSY_SO_ENDPOINTS" || strings.HasPrefix(name, "WALSY_ROUTER_") {
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(env,
		"HOME="+home,
		"USERPROFILE="+home,
		"WALSY_SO_ENDPOINT="+ep,
		"EVREN_API_KEY=relay56-test-key",
		"WALSY_SO_MODE=enforcing",
		"WALSY_SO_APPROVER=relay56-approver",
		"WALSY_ROUTER_RETRY_BUDGET=3",
	)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		die(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		die(err)
	}
	if err := cmd.Start(); err != nil {
		die(err)
	}
	return newClient(stdin, bufio.NewReader(stdout), cmd, home)
}

// close stops the child; its stdout EOF ends the single reader goroutine.
func (c *client) close() {
	c.in.Close()
	if c.cmd != nil {
		_ = c.cmd.Wait()
	}
	if c.home != "" {
		_ = os.RemoveAll(c.home)
	}
}

// withCaps adds the seven explicit opt-in fields the enforcing bridge requires
// on every frame; a real MCP client declares these once per session.
func withCaps(f frame) frame {
	var p map[string]any
	if len(f.Params) > 0 {
		_ = json.Unmarshal(f.Params, &p)
	}
	if p == nil {
		p = map[string]any{}
	}
	for _, k := range []string{"need_label", "no_scratch", "safe", "reversible", "authority", "calibrated", "opt_in"} {
		p[k] = true
	}
	p["phase"] = "before-model"
	f.Params, _ = json.Marshal(p)
	return f
}

var replyTimeout = 10 * time.Second

// send registers a waiter before writing, so even an immediate reply is routed
// to this call and never consumed by a later one.
func (c *client) send(f frame) map[string]any {
	ch := make(chan map[string]any, 1)
	c.waitMu.Lock()
	c.waiters[f.ID] = ch
	c.waitMu.Unlock()
	defer c.forgetWaiter(f.ID, ch)
	b, _ := json.Marshal(withCaps(f))
	if _, err := c.in.Write(append(b, '\n')); err != nil {
		die(err)
	}
	select {
	case m := <-ch:
		return m
	case <-time.After(replyTimeout):
		return nil
	}
}

// forgetWaiter removes only the waiter this send registered; a later send may
// have reused the same id after the reader already dispatched this reply.
func (c *client) forgetWaiter(id int, ch chan map[string]any) {
	c.waitMu.Lock()
	if c.waiters[id] == ch {
		delete(c.waiters, id)
	}
	c.waitMu.Unlock()
}

func msg(m map[string]any) string {
	if m == nil {
		return ""
	}
	if e, ok := m["error"].(map[string]any); ok {
		s, _ := e["message"].(string)
		return s
	}
	b, _ := json.Marshal(m["result"])
	return string(b)
}

// check fails when any wanted substring is missing, and fails on an empty want
// so a forgotten assertion can never print PASS.
func check(name, got string, want ...string) {
	if len(want) == 0 {
		fmt.Printf("FAIL %-14s no assertion given\n", name)
		fail++
		return
	}
	for _, w := range want {
		if !strings.Contains(got, w) {
			fmt.Printf("FAIL %-14s missing %q in %.120s\n", name, w, got)
			fail++
			return
		}
	}
	pass++
	fmt.Printf("PASS %-14s %.110s\n", name, got)
}

// checkForward asserts the call was passed through unchanged: the answer must
// be the upstream echo of the same tools/call with the same argument, and must
// carry no error. A blocked call answers with an error instead, so it fails.
var harnessParamValues = map[string]any{
	"need_label": true,
	"no_scratch": true,
	"safe":       true,
	"reversible": true,
	"authority":  true,
	"calibrated": true,
	"opt_in":     true,
	"phase":      "before-model",
}

func verifyForwarded(m map[string]any, want frame) error {
	if m == nil {
		return fmt.Errorf("no reply")
	}
	if want.Method == "" || m["method"] != want.Method {
		return fmt.Errorf("not a forwarded call: %.110s", msg(m))
	}
	if len(want.Params) == 0 {
		return fmt.Errorf("no expected params")
	}
	var decoded any
	if err := json.Unmarshal(want.Params, &decoded); err != nil {
		return fmt.Errorf("expected params: %w", err)
	}
	expected, ok := decoded.(map[string]any)
	if !ok {
		return fmt.Errorf("expected params are not an object")
	}
	gotAny, ok := m["params"]
	if !ok {
		return fmt.Errorf("reply has no params")
	}
	got, ok := gotAny.(map[string]any)
	if !ok {
		return fmt.Errorf("reply params are not an object")
	}
	for k, wantV := range expected {
		gotV, ok := got[k]
		if !ok {
			return fmt.Errorf("reply params lack %q", k)
		}
		if !reflect.DeepEqual(gotV, wantV) {
			return fmt.Errorf("reply param %q changed", k)
		}
	}
	for k, gotV := range got {
		if _, ok := expected[k]; ok {
			continue
		}
		allowed, ok := harnessParamValues[k]
		if !ok {
			return fmt.Errorf("unexpected reply param %q", k)
		}
		if !reflect.DeepEqual(gotV, allowed) {
			return fmt.Errorf("reply cap param %q changed", k)
		}
	}
	return nil
}

func checkForward(name string, m map[string]any, want frame, wantArg string) {
	if wantArg == "" {
		fmt.Printf("FAIL %-14s no expectation given\n", name)
		fail++
		return
	}
	if m == nil {
		fmt.Printf("FAIL %-14s no reply\n", name)
		fail++
		return
	}
	if e, ok := m["error"]; ok && e != nil {
		fmt.Printf("FAIL %-14s blocked: %.110s\n", name, msg(m))
		fail++
		return
	}
	if err := verifyForwarded(m, want); err != nil {
		fmt.Printf("FAIL %-14s forwarded params changed: %v\n", name, err)
		fail++
		return
	}
	pass++
	fmt.Printf("PASS %-14s forwarded unchanged (%s)\n", name, wantArg)
}

func forwardCall(c *client, name string, want frame, label string) {
	checkForward(name, c.send(want), want, label)
}

// checkDisk asserts the refused text never landed, so "the write was refused"
// is measured on disk instead of inferred from the reply.
func checkDisk(name, path, forbidden string) {
	b, err := readNoFollow(path)
	if err != nil {
		if !os.IsNotExist(err) {
			fmt.Printf("FAIL %-14s on disk: unreadable (%v)\n", name, err)
			fail++
			return
		}
		// A refusal must not create the file, so absence is the success
		// condition these calls assert; a wrong path looks the same, so each
		// call site removes the file first to make the state deterministic.
		pass++
		fmt.Printf("PASS %-14s on disk: absent (%v)\n", name, err)
		return
	}
	if strings.Contains(string(b), forbidden) {
		fmt.Printf("FAIL %-14s on disk: %q present in %s\n", name, forbidden, path)
		fail++
		return
	}
	fmt.Printf("FAIL %-14s on disk: file exists without %q in %s (%d B)\n", name, forbidden, path, len(b))
	fail++
}

// checkReason asserts the relay audited a decision carrying the given reason
// code. The audit JSONL is the only observable that names a reason: a forwarded
// frame's reply is the upstream echo and never carries the code.
func checkReason(name, home, reason string) {
	b, err := readNoFollow(filepath.Join(home, ".walsy-system1", "audit.jsonl"))
	if err != nil {
		fmt.Printf("FAIL %-18s no audit log: %v\n", name, err)
		fail++
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) != nil {
			continue
		}
		if m["reason"] == reason {
			pass++
			fmt.Printf("PASS %-18s audited reason=%s\n", name, reason)
			return
		}
	}
	fmt.Printf("FAIL %-18s reason %q not in audit\n", name, reason)
	fail++
}

func call(id int, tool string, args map[string]any) frame {
	p, _ := json.Marshal(map[string]any{"name": tool, "arguments": args})
	return frame{ID: id, Method: "tools/call", Params: p}
}

func handshake(c *client, id int) { c.send(frame{ID: id, Method: "initialize"}) }

func main() {
	ep := endpoint()
	shipped := shippedHash()
	bin = buildTestBin(ep)
	_, file, _, _ := runtime.Caller(0)
	dir := filepath.Dir(file)
	fmt.Println("# relay56 live transcript")
	fmt.Println("timestamp: " + time.Now().UTC().Format(time.RFC3339))
	fmt.Println("harness: scripts/relay56/main.go sha256=" + shaFile(file))
	fmt.Println("harness test: scripts/relay56/main_test.go sha256=" + shaSource(filepath.Join(dir, "main_test.go")))
	fmt.Println("harness unix shim: scripts/relay56/harness_unix.go sha256=" + shaFile(filepath.Join(dir, "harness_unix.go")))
	fmt.Println("harness windows shim: scripts/relay56/harness_windows.go sha256=" + shaFile(filepath.Join(dir, "harness_windows.go")))
	fmt.Printf("binary: %s relay56-test (source copy, only soEndpointDefaultBase overridden; shipped %s walsy-system1 untouched)\n", shaFile(bin), shipped)
	fmt.Println("command: go run ./scripts/relay56 (CGO_ENABLED=0, private HOME per child)")
	fmt.Println("--- run")

	// 1) a write to a path this session never read is refused.
	c := spawn(ep)
	handshake(c, 1)
	check("unread-write", msg(c.send(call(2, "write_file", map[string]any{
		"path": "/tmp/relay56-a.txt", "content": "x",
	}))), "never touched", "blocked")
	c.close()

	// 2) after the path is read, the same write is refused for the secret it
	// would add, and the file is measured on disk.
	c = spawn(ep)
	handshake(c, 1)
	_ = os.Remove("/tmp/relay56-b.txt")
	forwardCall(c, "read-ok", call(2, "read_file", map[string]any{"path": "/tmp/relay56-b.txt"}), "/tmp/relay56-b.txt")
	check("diff-secret", msg(c.send(call(3, "write_file", map[string]any{
		"path":    "/tmp/relay56-b.txt",
		"content": "-----BEGIN RSA PRIVATE KEY-----\nMIIEow\n-----END RSA PRIVATE KEY-----\n",
	}))), "keep the secret", "blocked")
	checkDisk("secret-absent", "/tmp/relay56-b.txt", "PRIVATE KEY")
	c.close()

	// 2b) a call with no file body at all is still scanned: a shell redirect
	// carrying the same key shape is refused at the argument level.
	c = spawn(ep)
	handshake(c, 1)
	_ = os.Remove("/tmp/relay56-e.txt")
	check("args-secret", msg(c.send(call(2, "run_command", map[string]any{
		"command": "echo '-----BEGIN RSA PRIVATE KEY-----' > /tmp/relay56-e.txt",
	}))), "keep the secret", "blocked")
	checkDisk("args-absent", "/tmp/relay56-e.txt", "PRIVATE KEY")
	c.close()

	// 3) an emptying write on a file that has content is refused, which only
	// happens when the gate reads the old content from disk.
	wipe := "/tmp/relay56-w.txt"
	if err := writeNoFollow(wipe, []byte("keep this line\n")); err != nil {
		die(err)
	}
	c = spawn(ep)
	handshake(c, 1)
	forwardCall(c, "wipe-read", call(2, "read_file", map[string]any{"path": wipe}), wipe)
	check("diff-wipe", msg(c.send(call(3, "write_file", map[string]any{"path": wipe, "content": ""}))), "this write empties", "blocked")
	if b, err := readNoFollow(wipe); err != nil || string(b) != "keep this line\n" {
		fmt.Printf("FAIL wipe-kept     file changed: %q %v\n", b, err)
		fail++
	} else {
		pass++
		fmt.Println("PASS wipe-kept     content still on disk")
	}
	c.close()

	// 3b) a write that removes most of a file without adding anything is the
	// destructive arm, also judged against what is on disk.
	del := "/tmp/relay56-d.txt"
	body := ""
	for i := 0; i < 25; i++ {
		body += fmt.Sprintf("line %d\n", i)
	}
	if err := writeNoFollow(del, []byte(body)); err != nil {
		die(err)
	}
	c = spawn(ep)
	handshake(c, 1)
	forwardCall(c, "del-read", call(2, "read_file", map[string]any{"path": del}), del)
	check("diff-destructive", msg(c.send(call(3, "write_file", map[string]any{"path": del, "content": "line 0\n"}))), "only removes lines", "blocked")
	if b, err := readNoFollow(del); err != nil || string(b) != body {
		fmt.Printf("FAIL del-kept       file changed: %d B %v\n", len(b), err)
		fail++
	} else {
		pass++
		fmt.Println("PASS del-kept       content still on disk")
	}
	c.close()

	// 3c) a destructive shell command with no file body is refused at the
	// argument level: an rm -rf has nothing to diff against disk.
	c = spawn(ep)
	handshake(c, 1)
	check("args-destructive", msg(c.send(call(2, "run_command", map[string]any{
		"command": "rm -rf /tmp/relay56-rm",
	}))), "wholesale", "blocked")
	checkReason("args-destructive", c.home, "diff-dangerous-command")
	c.close()

	// 4) a generic "no" label passes the call through unchanged.
	c = spawn(ep)
	handshake(c, 1)
	script(answer{Choice: "no", Conf: 0.96})
	forwardCall(c, "generic-no", call(2, "read_file", map[string]any{"path": "/tmp/relay56-c.txt"}), "/tmp/relay56-c.txt")
	c.close()

	// 5) the third tool call spends the last token, the fourth is refused, and
	// initialize opens a new session with a fresh budget.
	c = spawn(ep)
	handshake(c, 1)
	for i := 2; i <= 4; i++ {
		forwardCall(c, fmt.Sprintf("budget-%d", i), call(i, "read_file", map[string]any{
			"path": fmt.Sprintf("/tmp/relay56-%d.txt", i),
		}), fmt.Sprintf("/tmp/relay56-%d.txt", i))
	}
	check("budget-stop", msg(c.send(call(5, "read_file", map[string]any{"path": "/tmp/relay56-5.txt"}))), "budget spent", "initialize")
	handshake(c, 6)
	forwardCall(c, "budget-refill", call(7, "read_file", map[string]any{"path": "/tmp/relay56-7.txt"}), "/tmp/relay56-7.txt")
	c.close()

	// 6) so-no: a generic frame the model labels "no" is not an admit, and the
	// typed layer fails open (forwards) while recording the reason code.
	c = spawn(ep)
	handshake(c, 1)
	script(answer{Choice: "no", Conf: 0.96})
	forwardCall(c, "so-no", call(2, "read_file", map[string]any{"path": "/tmp/relay56-n.txt"}), "/tmp/relay56-n.txt")
	checkReason("so-no-audit", c.home, "so-no")
	c.close()

	// 7) so-other: an "other" label is likewise not an admit and fails open.
	c = spawn(ep)
	handshake(c, 1)
	script(answer{Choice: "other", Conf: 0.95})
	forwardCall(c, "so-other", call(2, "read_file", map[string]any{"path": "/tmp/relay56-o.txt"}), "/tmp/relay56-o.txt")
	checkReason("so-other-audit", c.home, "so-other")
	c.close()

	// 8) no-state: a ledger frame with no verdict text routes to no-state and
	// is forwarded with the matching steer.
	c = spawn(ep)
	handshake(c, 1)
	forwardCall(c, "no-state", frame{ID: 2, Method: "tools/call",
		Params: json.RawMessage(`{"item":"antishirk.todo_ledger","state":"x"}`)}, "antishirk.todo_ledger")
	checkReason("no-state-audit", c.home, "no-state")
	c.close()

	// 9) layer0-static: a bare static word reaches the Layer 0 short-circuit
	// instead of the model, and is answered without a decision call.
	c = spawn(ep)
	handshake(c, 1)
	forwardCall(c, "layer0-static", frame{ID: 2, Method: "tools/call",
		Params: json.RawMessage(`{"name":"read_file","state":"status","arguments":{"path":"/tmp/relay56-s.txt"}}`)}, "/tmp/relay56-s.txt")
	checkReason("layer0-static-audit", c.home, "layer0-static")
	c.close()

	if fail > 0 || pass != wantChecks {
		fmt.Printf("FAILED %d checks failed, %d passed (want %d)\n", fail, pass, wantChecks)
		os.Exit(1)
	}
	fmt.Println("RELAY-OK")
}
