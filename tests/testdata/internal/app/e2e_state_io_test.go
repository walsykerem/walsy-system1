package app

// End-to-end state I/O on a real temp HOME. These tests exercise the storage
// boundary through the public state helpers only: on-disk modes, atomic
// replacement, symlink containment, round-trips and the read/write cap that
// must agree. Helpers are sti_-prefixed because the package is shared.

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// sti_home points the process at a fresh HOME and returns it.
func sti_home(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

func sti_mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	st, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("lstat %s: %v", path, err)
	}
	if st.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("%s is a symlink, want a real file", path)
	}
	return st.Mode().Perm()
}

func sti_assertNoTemp(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".walsy-state-") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}

// The state root and every key file are private: 0700 for the dir, 0600 for the
// key, and clearing a key leaves no key file on disk.
func TestStiStateDirAndKeyFileModes(t *testing.T) {
	home := sti_home(t)
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join(home, stateDirName) {
		t.Fatalf("state dir = %q, want %q", dir, filepath.Join(home, stateDirName))
	}
	if got := sti_mode(t, dir); got != 0700 {
		t.Fatalf("state dir mode = %o, want 700", got)
	}

	const secret = "sk-sti-do-not-leak-4242"
	if err := saveKey("STI-MODES", secret); err != nil {
		t.Fatal(err)
	}
	keyPath, err := keyFilePath("STI-MODES")
	if err != nil {
		t.Fatal(err)
	}
	if got := sti_mode(t, keyPath); got != 0600 {
		t.Fatalf("key mode = %o, want 600", got)
	}
	if got := sti_mode(t, filepath.Dir(keyPath)); got != 0700 {
		t.Fatalf("keys dir mode = %o, want 700", got)
	}
	data, err := os.ReadFile(keyPath)
	if err != nil || string(data) != secret {
		t.Fatalf("stored key = %q err=%v", data, err)
	}

	if err := saveKey("STI-MODES", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(keyPath); !os.IsNotExist(err) {
		t.Fatalf("cleared key file still present: %v", err)
	}
	sti_assertNoTemp(t, dir)
}

// A rename is atomic: a reader racing the writer sees the previous whole file or
// the next whole file, never a partial or empty one.
func TestStiWriteIsAtomicReaderNeverSeesPartial(t *testing.T) {
	sti_home(t)
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	modelsPath := filepath.Join(dir, "models.txt")

	const a = "STI-A\tm1\nSTI-A\tm2\n"
	const b = "STI-B\tm3\nSTI-B\tm4\nSTI-B\tm5\nSTI-B\tm6\n"
	modelsA := map[string][]string{"STI-A": {"m1", "m2"}}
	modelsB := map[string][]string{"STI-B": {"m3", "m4", "m5", "m6"}}
	if err := saveModels(modelsA); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	var wg sync.WaitGroup
	defer func() {
		close(done)
		wg.Wait()
	}()
	for r := 0; r < 3; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-done:
					return
				default:
				}
				got, err := readStateFile(modelsPath)
				if err != nil || got == nil {
					t.Errorf("reader could not read seeded state file: missing=%t, err=%v", got == nil, err)
					return
				}
				if s := string(got); s != a && s != b {
					t.Errorf("reader saw a partial state file: %q", s)
					return
				}
			}
		}()
	}

	for i := 0; i < 300; i++ {
		m := modelsA
		if i%2 == 1 {
			m = modelsB
		}
		if err := saveModels(m); err != nil {
			t.Fatalf("saveModels: %v", err)
		}
	}
	sti_assertNoTemp(t, dir)
}

// A state file that is a symlink must never redirect the write outside the
// state dir: the outside target stays byte-identical and no temp is left.
func TestStiStateFileSymlinkCannotEscape(t *testing.T) {
	home := sti_home(t)
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(home, "outside.txt")
	if err := os.WriteFile(outside, []byte("OUTSIDE-SENTINEL"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(outside, filepath.Join(dir, "models.txt")); err != nil {
		t.Fatal(err)
	}
	if err := saveModels(map[string][]string{"STI-A": {"m1"}}); err == nil {
		t.Fatal("write through a models.txt symlink must be refused")
	}
	if _, err := loadModels(); err == nil {
		t.Fatal("read through a models.txt symlink must be refused")
	}
	if f, err := openStateRead(filepath.Join(dir, "models.txt")); err == nil {
		f.Close()
		t.Fatal("openStateRead followed a symlinked state file")
	}

	keys := filepath.Join(dir, "keys")
	if err := os.MkdirAll(keys, 0700); err != nil {
		t.Fatal(err)
	}
	keyPath, err := keyFilePath("STI-A")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, keyPath); err != nil {
		t.Fatal(err)
	}
	if err := saveKey("STI-A", "sk-sti-escape"); err == nil {
		t.Fatal("write through a key symlink must be refused")
	}
	if _, err := loadKeys("STI-A"); err == nil {
		t.Fatal("read through a key symlink must be refused")
	}

	data, err := os.ReadFile(outside)
	if err != nil || string(data) != "OUTSIDE-SENTINEL" {
		t.Fatalf("outside target modified: %q err=%v", data, err)
	}
	sti_assertNoTemp(t, dir)
}

// A symlinked or world-readable state root is refused: no state is created or
// written through a path that leaves the private root.
func TestStiStateDirTrustBoundary(t *testing.T) {
	home := sti_home(t)
	link := filepath.Join(home, stateDirName)
	target := filepath.Join(home, "outside-root")
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := stateDir(); err == nil {
		t.Fatal("symlinked state dir must be refused")
	}

	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(link, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := stateDir(); err == nil {
		t.Fatal("permissive state dir must be refused")
	}
}

// Models and combo survive a full save/load cycle, including the 500-entry
// scale case, an empty combo model and a non-default weight.
func TestStiModelsAndComboRoundTrip(t *testing.T) {
	sti_home(t)

	models := make(map[string][]string, 10)
	for i := 0; i < 10; i++ {
		name := "STI-P" + string(rune('A'+i))
		list := make([]string, 0, 50)
		for j := 0; j < 50; j++ {
			list = append(list, "m"+string(rune('a'+j%26))+string(rune('0'+j/26)))
		}
		models[name] = list
	}
	if err := saveModels(models); err != nil {
		t.Fatal(err)
	}
	got, err := loadModels()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, models) {
		t.Fatalf("models round-trip mismatch:\n got %v\nwant %v", got, models)
	}
	total := 0
	for _, l := range got {
		total += len(l)
	}
	if total != 500 {
		t.Fatalf("round-tripped %d models, want 500", total)
	}

	steps := []stateStep{
		{Provider: "STI-PA", Model: "m1", Weight: 0},
		{Provider: "STI-PA", Model: "", Weight: 7},
		{Provider: "STI-PB", Model: "m2", Weight: -3},
	}
	if err := saveCombo(steps); err != nil {
		t.Fatal(err)
	}
	back, err := loadCombo()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, steps) {
		t.Fatalf("combo round-trip mismatch:\n got %v\nwant %v", back, steps)
	}
}

// The write path must not produce a file the read path rejects: an over-cap save
// is refused up front and leaves the previous, readable state intact.
func TestStiWriteRefusesOversizeStateFile(t *testing.T) {
	sti_home(t)
	seed := map[string][]string{"STI-P": {"m1"}}
	if err := saveModels(seed); err != nil {
		t.Fatal(err)
	}

	big := make(map[string][]string, 140)
	for i := 0; i < 140; i++ {
		name := "STI-B" + string(rune('A'+i/26)) + string(rune('A'+i%26))
		list := make([]string, 0, 50)
		for j := 0; j < 50; j++ {
			list = append(list, "model"+string(rune('0'+j/10))+string(rune('0'+j%10))+strings.Repeat("x", 200))
		}
		big[name] = list
	}
	err := saveModels(big)
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("over-cap save err = %v, want a too-large refusal", err)
	}

	back, err := loadModels()
	if err != nil {
		t.Fatalf("state unreadable after a refused over-cap save: %v", err)
	}
	if !reflect.DeepEqual(back, seed) {
		t.Fatalf("refused save changed state: %v, want %v", back, seed)
	}
	sti_assertNoTemp(t, sti_dir(t))
}

// A negated finish is not a done claim: the bare "complete" substring must not
// turn "incomplete"/"not complete" into truth.done_claim.
func TestStiInferItemNegatedDoneClaim(t *testing.T) {
	for _, state := range []string{"the migration is incomplete", "the task is not complete yet", "not done"} {
		if got := inferItem("", "", "", state); got != "" {
			t.Fatalf("inferItem(%q) = %q, want no done claim", state, got)
		}
	}
	if got := inferItem("", "", "", "done, ready to ship"); got != "truth.done_claim" {
		t.Fatalf("bare done claim = %q, want truth.done_claim", got)
	}
}

func sti_dir(t *testing.T) string {
	t.Helper()
	dir, err := stateDir()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

const (
	gapE2EKey      = "gap-e2e-dummy-key-not-real"
	gapE2ESOYes    = `{"model":"clef","answers":{"gate":{"type":"choice","choice":"yes","confidence":0.96}},"usage":{}}`
	gapE2EState    = "gap-e2e-decision-state-7f31"
	gapE2EOkResult = `{"content":[{"type":"text","text":"gap-e2e-ok"}]}`
)

// gapE2ELockedBuf is a concurrency-safe clientOut: bridgeStdio has two writers.
type gapE2ELockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *gapE2ELockedBuf) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *gapE2ELockedBuf) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

type gapE2ESOStub struct {
	mu     sync.Mutex
	calls  int
	bodies []string
	keys   []string
}

func (s *gapE2ESOStub) snapshot() (int, []string, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls, append([]string(nil), s.bodies...), append([]string(nil), s.keys...)
}

// gapE2ESetup makes every process-wide input hermetic: home, mode, approver,
// fake key, endpoint candidates, router policy, metrics and the in-memory logs.
func gapE2ESetup(t *testing.T, mode string, status int, body string) (string, *gapE2ESOStub) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeRouterConfig(t, home, "")
	t.Setenv("WALSY_SO_MODE", mode)
	if mode == soModeEnforcing {
		t.Setenv("WALSY_SO_APPROVER", "gap-e2e-owner")
	} else {
		t.Setenv("WALSY_SO_APPROVER", "")
	}
	t.Setenv("EVREN_API_KEY", gapE2EKey)
	t.Setenv("WALSY_SO_ENDPOINT", "")
	t.Setenv("WALSY_SO_ENDPOINTS", "")
	t.Setenv("WALSY_ROUTER_DENY", "")
	t.Setenv("WALSY_ROUTER_RETRY_BUDGET", "3")
	t.Setenv("WALSY_ROUTER_MIRROR_URL", "")

	stub := &gapE2ESOStub{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		stub.mu.Lock()
		stub.calls++
		stub.bodies = append(stub.bodies, string(raw))
		stub.keys = append(stub.keys, r.Header.Get("x-api-key"))
		stub.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)

	orig := soEndpoint
	soEndpoint = server.URL
	t.Cleanup(func() { soEndpoint = orig })
	captureMetricOut(t, io.Discard)
	routerReset()
	t.Cleanup(routerReset) // a refused SO opens the breaker; do not leak it into later tests
	resetLogs()
	return home, stub
}

type gapE2EPipes struct {
	clientIn       *os.File
	upstreamInR    *os.File
	upstreamOutW   *os.File
	upstreamReader *bufio.Reader
	clientOut      *gapE2ELockedBuf
	done           <-chan struct{}
}

func gapE2EStartBridge(t *testing.T) *gapE2EPipes {
	t.Helper()
	cInR, cInW, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe client: %v", err)
	}
	uInR, uInW, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe upstream in: %v", err)
	}
	uOutR, uOutW, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe upstream out: %v", err)
	}
	p := &gapE2EPipes{clientIn: cInW, upstreamInR: uInR, upstreamOutW: uOutW,
		upstreamReader: bufio.NewReader(uInR), clientOut: &gapE2ELockedBuf{}}
	done := make(chan struct{})
	p.done = done
	go func() {
		defer close(done)
		bridgeStdio(cInR, p.clientOut, uInW, uOutR)
	}()
	t.Cleanup(func() {
		_ = cInW.Close()
		_ = uOutW.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("bridgeStdio did not return after EOF on both sides")
		}
		for _, f := range []*os.File{cInR, uInR, uInW, uOutR} {
			_ = f.Close()
		}
	})
	return p
}

// gapE2EFrame builds a real MCP envelope with all decision capabilities on or off.
func gapE2EFrame(id int, method, state string, caps bool) []byte {
	params := map[string]any{"name": "gap_e2e_read"}
	if state != "" {
		params["state"] = state
	}
	if caps {
		params["need_label"] = true
		params["no_scratch"] = true
		params["safe"] = true
		params["reversible"] = true
		params["authority"] = true
		params["calibrated"] = true
		params["opt_in"] = true
		params["phase"] = "before-model"
	}
	b, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id, "method": method, "params": params,
	})
	return append(b, '\n')
}

func gapE2EReply(id int, result string) []byte {
	return []byte(`{"jsonrpc":"2.0","id":` + strconv.Itoa(id) + `,"result":` + result + `}` + "\n")
}

func gapE2EReadLine(t *testing.T, f *os.File, r *bufio.Reader, timeout time.Duration) (string, error) {
	t.Helper()
	_ = f.SetReadDeadline(time.Now().Add(timeout))
	return r.ReadString('\n')
}

func gapE2EForwarded(t *testing.T, p *gapE2EPipes, n int) []string {
	t.Helper()
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		line, err := gapE2EReadLine(t, p.upstreamInR, p.upstreamReader, 3*time.Second)
		if err != nil {
			t.Fatalf("forwarded frame %d: %v (got %q)", i+1, err, line)
		}
		out = append(out, line)
	}
	return out
}

func gapE2ENoMoreFrames(t *testing.T, p *gapE2EPipes) {
	t.Helper()
	line, err := gapE2EReadLine(t, p.upstreamInR, p.upstreamReader, 150*time.Millisecond)
	if err == nil {
		t.Fatalf("frame that should have been blocked reached upstream: %q", line)
	}
}

func gapE2EWaitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

type gapE2EAuditRow struct {
	Event    string `json:"event"`
	Method   string `json:"method"`
	Mode     string `json:"mode"`
	Status   string `json:"status"`
	Reason   string `json:"reason"`
	Decision string `json:"decision"`
	Source   string `json:"source"`
}

func gapE2EAuditRows(t *testing.T, home string) []gapE2EAuditRow {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(home, routerDir, routerAuditName))
	if err != nil {
		t.Fatalf("read audit: %v", err)
	}
	rows := []gapE2EAuditRow{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var row gapE2EAuditRow
		if json.Unmarshal([]byte(line), &row) == nil {
			rows = append(rows, row)
		}
	}
	return rows
}

func gapE2EHasAudit(rows []gapE2EAuditRow, fn func(gapE2EAuditRow) bool) bool {
	for _, row := range rows {
		if fn(row) {
			return true
		}
	}
	return false
}

func gapE2ERawLedger(t *testing.T, home string, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(home, routerDir, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(raw)
}

// gapE2EReceipts verifies the persisted chain link-by-link, then returns lines.
func gapE2EReceipts(t *testing.T, home string) ([]receipt, []string) {
	t.Helper()
	path, err := receiptStorePath()
	if err != nil {
		t.Fatalf("receipt path: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read receipt chain: %v", err)
	}
	recs := []receipt{}
	lines := []string{}
	var prev []byte
	i := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if line == "" {
			continue
		}
		i++
		var rec receipt
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("receipt line %d: %v", i, err)
		}
		if rec.Seq != i {
			t.Fatalf("receipt seq=%d, want %d", rec.Seq, i)
		}
		wantPrev := ""
		if i > 1 {
			wantPrev = hex.EncodeToString(prev)
		}
		if rec.Prev != wantPrev {
			t.Fatalf("receipt %d prev=%q, want %q", i, rec.Prev, wantPrev)
		}
		h := sha256.New()
		_, _ = h.Write(prev)
		_, _ = h.Write([]byte(line))
		prev = h.Sum(nil)
		recs = append(recs, rec)
		lines = append(lines, line)
	}
	if len(recs) == 0 {
		t.Fatal("empty receipt chain")
	}
	return recs, lines
}

func gapE2EVerifyEvidenceLink(t *testing.T, home string) {
	t.Helper()
	store, err := receiptStorePath()
	if err != nil {
		t.Fatalf("receipt store path: %v", err)
	}
	evidence, err := receiptPath()
	if err != nil {
		t.Fatalf("receipt evidence path: %v", err)
	}
	a, err := os.Stat(store)
	if err != nil {
		t.Fatalf("stat receipt store: %v", err)
	}
	b, err := os.Stat(evidence)
	if err != nil {
		t.Fatalf("stat receipt evidence: %v", err)
	}
	if !os.SameFile(a, b) {
		t.Fatal("evidence/receipt.chain is not the physical chain")
	}
}

func gapE2EHealth(t *testing.T) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	NewDashboardHandler().ServeHTTP(rec, authTestRequest(http.MethodGet, "http://127.0.0.1/api/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/health status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	return out
}

func gapE2EEndpointHost(t *testing.T, health map[string]any) string {
	t.Helper()
	host, ok := health["so_endpoint_host"].(string)
	if !ok {
		t.Fatalf("health so_endpoint_host = %v, want string", health["so_endpoint_host"])
	}
	return host
}

func gapE2EAPILogs(t *testing.T) []gapE2EAuditRow {
	t.Helper()
	rec := httptest.NewRecorder()
	NewDashboardHandler().ServeHTTP(rec, authTestRequest(http.MethodGet, "http://127.0.0.1/api/logs", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/logs status=%d body=%s", rec.Code, rec.Body.String())
	}
	var rows []gapE2EAuditRow
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
		t.Fatalf("decode /api/logs: %v", err)
	}
	return rows
}

func TestGapE2EMCPDecisionAuditReceipt(t *testing.T) {
	home, stub := gapE2ESetup(t, soModeAdvisory, http.StatusOK, gapE2ESOYes)
	p := gapE2EStartBridge(t)

	if _, err := p.clientIn.Write(gapE2EFrame(1, "initialize", "", true)); err != nil {
		t.Fatalf("write initialize: %v", err)
	}
	if _, err := p.clientIn.Write(gapE2EFrame(2, "tools/call", gapE2EState, true)); err != nil {
		t.Fatalf("write tools/call: %v", err)
	}
	fwd := gapE2EForwarded(t, p, 2)
	if !strings.Contains(fwd[0], `"method":"initialize"`) || !strings.Contains(fwd[1], `"method":"tools/call"`) {
		t.Fatalf("wrong forwarding order: %q then %q", fwd[0], fwd[1])
	}
	if !strings.Contains(fwd[1], gapE2EState) {
		t.Fatalf("tools/call state not relayed upstream: %q", fwd[1])
	}
	if _, err := p.upstreamOutW.Write(gapE2EReply(1, `{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"gap-e2e","version":"0"}}`)); err != nil {
		t.Fatalf("write init reply: %v", err)
	}
	if _, err := p.upstreamOutW.Write(gapE2EReply(2, gapE2EOkResult)); err != nil {
		t.Fatalf("write tools/call reply: %v", err)
	}
	gapE2EWaitFor(t, "relayed MCP replies", func() bool {
		s := p.clientOut.String()
		return strings.Contains(s, `"id":1`) && strings.Contains(s, `"id":2`)
	})
	got := p.clientOut.String()
	if !strings.Contains(got, `"experimental"`) {
		t.Fatalf("initialize result lost route capability: %q", got)
	}
	if !strings.Contains(got, "gap-e2e-ok") {
		t.Fatalf("tools/call result not relayed to client: %q", got)
	}

	gapE2EWaitFor(t, "loopback SO decisions", func() bool {
		calls, _, _ := stub.snapshot()
		return calls == 2
	})
	calls, bodies, keys := stub.snapshot()
	if calls != 2 || !strings.Contains(bodies[1], gapE2EState) {
		t.Fatalf("SO stub calls=%d bodies=%q", calls, bodies)
	}
	for _, key := range keys {
		if key != "" {
			t.Fatal("dummy key was sent to a loopback SO stub")
		}
	}

	// Advisory mode audits the admit through the preflight/call rows; the
	// "decision" row is emitted only on the enforcing gate path.
	gapE2EWaitFor(t, "advisory admit audit row", func() bool {
		return gapE2EHasAudit(gapE2EAuditRows(t, home), func(r gapE2EAuditRow) bool {
			return r.Event == "preflight" && r.Decision == "pin"
		})
	})
	rows := gapE2EAuditRows(t, home)
	if !gapE2EHasAudit(rows, func(r gapE2EAuditRow) bool {
		return r.Event == "relay_frame" && r.Method == "tools/call"
	}) {
		t.Fatal("audit has no client relay_frame for tools/call")
	}
	if !gapE2EHasAudit(rows, func(r gapE2EAuditRow) bool {
		return r.Event == "relay_frame" && r.Method == "response" && r.Status == "ok"
	}) {
		t.Fatal("audit has no server relay_frame response")
	}
	if !gapE2EHasAudit(rows, func(r gapE2EAuditRow) bool {
		return r.Event == "call" && r.Source == "so"
	}) {
		t.Fatal("audit has no SO call row")
	}
	auditRaw := gapE2ERawLedger(t, home, routerAuditName)
	if strings.Contains(auditRaw, gapE2EState) || strings.Contains(auditRaw, gapE2EKey) {
		t.Fatal("audit leaked state or key material")
	}

	gapE2EWaitFor(t, "admitted receipt", func() bool {
		recs, _ := gapE2EReceipts(t, home)
		for _, rec := range recs {
			if rec.FrameID == "2" && rec.AdmitDeny == "admit" && rec.Decision == "pin" {
				return true
			}
		}
		return false
	})
	recs, _ := gapE2EReceipts(t, home)
	gapE2EVerifyEvidenceLink(t, home)
	seen := map[string]bool{}
	for _, rec := range recs {
		seen[rec.FrameID] = true
		if rec.ResponseID != "none" || rec.Source != "so" {
			t.Fatalf("bad receipt provenance: %+v", rec)
		}
	}
	if !seen["1"] || !seen["2"] {
		t.Fatalf("receipt chain missing MCP frame ids: %v", seen)
	}
	chainRaw := gapE2ERawLedger(t, home, "receipt.chain")
	if strings.Contains(chainRaw, gapE2EState) || strings.Contains(chainRaw, gapE2EKey) {
		t.Fatal("receipt chain leaked state or key material")
	}

	health := gapE2EHealth(t)
	if health["so_mode"] != soModeAdvisory {
		t.Fatalf("health so_mode=%v, want advisory", health["so_mode"])
	}
	sha, _ := health["receipt_sha256"].(string)
	if len(sha) != 64 {
		t.Fatalf("health receipt_sha256=%q", sha)
	}
	if !strings.Contains(gapE2EEndpointHost(t, gapE2EHealth(t)), "127.0.0.1") {
		t.Fatal("health did not expose the loopback SO endpoint host")
	}
	apiRows := gapE2EAPILogs(t)
	if !gapE2EHasAudit(apiRows, func(r gapE2EAuditRow) bool {
		return r.Event == "preflight" && r.Decision == "pin"
	}) || !gapE2EHasAudit(apiRows, func(r gapE2EAuditRow) bool {
		return r.Event == "call" && r.Source == "so"
	}) {
		t.Fatal("/api/logs did not expose the E2E admit and SO call rows")
	}
}

func TestGapE2EEnforcingCapabilityRefusal(t *testing.T) {
	home, stub := gapE2ESetup(t, soModeEnforcing, http.StatusOK, gapE2ESOYes)
	p := gapE2EStartBridge(t)

	frames := [][]byte{
		gapE2EFrame(1, "initialize", "", true),
		gapE2EFrame(2, "tools/call", gapE2EState, true),
		gapE2EFrame(3, "tools/call", gapE2EState, false),
	}
	for _, frame := range frames {
		if _, err := p.clientIn.Write(frame); err != nil {
			t.Fatalf("write client frame: %v", err)
		}
	}
	fwd := gapE2EForwarded(t, p, 2)
	if !strings.Contains(fwd[0], `"id":1`) || !strings.Contains(fwd[1], `"id":2`) {
		t.Fatalf("wrong frames forwarded: %q then %q", fwd[0], fwd[1])
	}
	gapE2ENoMoreFrames(t, p) // id=3 has no explicit decision capability
	if _, err := p.upstreamOutW.Write(gapE2EReply(1, `{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"gap-e2e","version":"0"}}`)); err != nil {
		t.Fatalf("write init reply: %v", err)
	}
	if _, err := p.upstreamOutW.Write(gapE2EReply(2, gapE2EOkResult)); err != nil {
		t.Fatalf("write tools/call reply: %v", err)
	}
	gapE2EWaitFor(t, "enforcing replies and refusal", func() bool {
		s := p.clientOut.String()
		return strings.Contains(s, "explicit decision capability required") &&
			strings.Contains(s, `"id":3`) && strings.Contains(s, `"id":1`) && strings.Contains(s, `"id":2`)
	})
	got := p.clientOut.String()
	if !strings.Contains(got, `"code":-32001`) {
		t.Fatalf("refusal was not a JSON-RPC -32001 error: %q", got)
	}
	if !strings.Contains(got, "gap-e2e-ok") || !strings.Contains(got, `"id":2`) {
		t.Fatalf("admitted tools/call result missing before refusal: %q", got)
	}

	calls, bodies, _ := stub.snapshot()
	if calls != 2 || !strings.Contains(bodies[1], gapE2EState) {
		t.Fatalf("refused frame reached SO: calls=%d bodies=%q", calls, bodies)
	}
	rows := gapE2EAuditRows(t, home)
	if !gapE2EHasAudit(rows, func(r gapE2EAuditRow) bool {
		return r.Event == "gate" && r.Reason == "cap-missing" && r.Method == "tools/call"
	}) {
		t.Fatal("no cap-missing gate audit row for the refused frame")
	}
	if !gapE2EHasAudit(rows, func(r gapE2EAuditRow) bool {
		return r.Event == "decision" && r.Decision == "pin" && r.Method == "tools/call"
	}) {
		t.Fatal("no admitting decision audit row for the allowed frame")
	}

	gapE2EWaitFor(t, "admitted enforcing receipt", func() bool {
		recs, _ := gapE2EReceipts(t, home)
		for _, rec := range recs {
			if rec.FrameID == "2" && rec.AdmitDeny == "admit" {
				return true
			}
		}
		return false
	})
	recs, _ := gapE2EReceipts(t, home)
	for _, rec := range recs {
		if rec.FrameID == "3" {
			t.Fatal("refused frame was chainable as a decision")
		}
	}
	gapE2EVerifyEvidenceLink(t, home)
	if !strings.Contains(gapE2ERawLedger(t, home, routerAuditName), "cap-missing") {
		t.Fatal("cap-missing reason absent from audit.jsonl")
	}
	if health := gapE2EHealth(t); health["so_mode"] != soModeEnforcing {
		t.Fatalf("health so_mode=%v, want enforcing", health["so_mode"])
	}
}

func TestGapE2EEnforcingSOOutageRefusal(t *testing.T) {
	home, stub := gapE2ESetup(t, soModeEnforcing, http.StatusInternalServerError, `{}`)
	p := gapE2EStartBridge(t)

	if _, err := p.clientIn.Write(gapE2EFrame(1, "initialize", "", true)); err != nil {
		t.Fatalf("write initialize: %v", err)
	}
	if _, err := p.clientIn.Write(gapE2EFrame(2, "tools/call", gapE2EState, true)); err != nil {
		t.Fatalf("write tools/call: %v", err)
	}
	// Both in-scope frames are SO-gated before forwarding; the 500 is a real
	// outage, so enforcing refuses both and neither reaches upstream.
	gapE2EWaitFor(t, "degraded SO refusals", func() bool {
		s := p.clientOut.String()
		return strings.Count(s, "blocked: so-degraded") == 2 &&
			strings.Contains(s, `"id":1`) && strings.Contains(s, `"id":2`)
	})
	got := p.clientOut.String()
	if strings.Count(got, `"code":-32001`) != 2 {
		t.Fatalf("degraded SO did not produce two -32001 refusals: %q", got)
	}
	gapE2ENoMoreFrames(t, p)

	calls, _, _ := stub.snapshot()
	if calls != 2 {
		t.Fatalf("SO stub calls=%d, want 2", calls)
	}
	rows := gapE2EAuditRows(t, home)
	if !gapE2EHasAudit(rows, func(r gapE2EAuditRow) bool {
		return r.Event == "decision" && r.Decision == "deny" && r.Reason == "so-degraded"
	}) {
		t.Fatal("no so-degraded deny audit row")
	}
	if !gapE2EHasAudit(rows, func(r gapE2EAuditRow) bool {
		return r.Event == "call" && r.Status == "http_500"
	}) {
		t.Fatal("no http_500 SO call audit row")
	}
	gapE2EWaitFor(t, "degraded receipt", func() bool {
		recs, _ := gapE2EReceipts(t, home)
		for _, rec := range recs {
			if rec.FrameID == "2" && rec.AdmitDeny == "deny" && rec.Outcome == "so-degraded" {
				return true
			}
		}
		return false
	})
	recs, _ := gapE2EReceipts(t, home)
	gapE2EVerifyEvidenceLink(t, home)
	for _, rec := range recs {
		if rec.FrameID == "2" && rec.Decision != "deny" {
			t.Fatalf("degraded frame chained as %q", rec.Decision)
		}
	}
	health := gapE2EHealth(t)
	if health["so_mode"] != soModeEnforcing {
		t.Fatalf("health so_mode=%v, want enforcing", health["so_mode"])
	}
	if !strings.Contains(gapE2EEndpointHost(t, health), "127.0.0.1") {
		t.Fatal("health did not expose the loopback SO endpoint host")
	}
}

func gapStateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

func gapStateWriteState(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

// Startup refusal is the only place an unset SO mode stops the process.
func TestGapStateSOModeStartupRefusals(t *testing.T) {
	cases := []struct {
		name, file, envMode, envApprover, wantErr string
	}{
		{"unset", "", "", "", "WALSY_SO_MODE unset or invalid"},
		{"invalid both", "so_mode=bogus\n", "BOGUS", "", "WALSY_SO_MODE unset or invalid"},
		{"advisory file", "so_mode=advisory\n", "", "", ""},
		{"invalid env falls back to file", "so_mode=advisory\n", "bogus", "", ""},
		{"advisory env beats file", "so_mode=enforcing\n", " ADVISORY ", "", ""},
		{"enforcing needs approver", "so_mode=enforcing\n", "", "", "requires a named approver"},
		{"blank approver refused", "so_mode=enforcing\napprover=   \n", "", "", "requires a named approver"},
		{"config approver", "so_mode=enforcing\napprover=Operator\n", "", "", ""},
		{"env approver", "so_mode=enforcing\n", "", "Operator", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := gapStateHome(t)
			gapStateWriteState(t, filepath.Join(home, ".walsy-system1", "config.txt"), []byte(c.file))
			t.Setenv("WALSY_SO_MODE", c.envMode)
			t.Setenv("WALSY_SO_APPROVER", c.envApprover)
			err := soModeStartupError()
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("startup refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("startup err = %v, want %q", err, c.wantErr)
			}
		})
	}
	t.Run("config value rejected", checkGapStateSOModeConfigValueRejected)
}

func checkGapStateSOModeConfigValueRejected(t *testing.T) {
	for _, bad := range []string{
		"so_mode=enforcing # comment\n",
		"so_mode=bogus\n",
		"  \ufeffso_mode=enforcing\n",
	} {
		t.Run(strings.TrimSpace(bad), func(t *testing.T) {
			home := gapStateHome(t)
			gapStateWriteState(t, filepath.Join(home, ".walsy-system1", "config.txt"), []byte(bad))
			t.Setenv("WALSY_SO_MODE", "")
			t.Setenv("WALSY_SO_APPROVER", "Operator")
			if err := soConfigSecurityError(); err == nil {
				t.Fatal("invalid so_mode config accepted")
			}
			if err := soModeStartupError(); err == nil {
				t.Fatal("invalid so_mode config started")
			}
		})
	}
	home := gapStateHome(t)
	gapStateWriteState(t, filepath.Join(home, ".walsy-system1", "config.txt"),
		[]byte("so_mode=enforcing\napprover=Operator\n"))
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("WALSY_SO_APPROVER", "")
	if err := soModeStartupError(); err != nil {
		t.Fatalf("valid enforcing config refused: %v", err)
	}
	if mode := soMode(); mode != soModeEnforcing {
		t.Fatalf("valid enforcing config mode = %q", mode)
	}
}

// Config parsing must ignore junk without turning it into a key, and must not
// read a permissive or symlinked config as an explicit opt-in.
func TestGapStateReadSOConfigIgnoresMalformedLines(t *testing.T) {
	home := gapStateHome(t)
	path := filepath.Join(home, ".walsy-system1", "config.txt")
	longKey := "long" + strings.Repeat("k", 65)
	gapStateWriteState(t, path, []byte(strings.Join([]string{
		"# comment",
		"so_mode = advisory ",
		"note without equals",
		" = empty key",
		longKey + "=dropped",
		"dup=first",
		"dup= second ",
		"value=a=b=c",
		"blank=   ",
	}, "\r\n")))

	got := readSOConfig()
	want := map[string]string{"so_mode": "advisory", "dup": "second", "value": "a=b=c", "blank": ""}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("config = %#v, want %#v", got, want)
	}

	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if got := readSOConfig(); len(got) != 0 {
		t.Fatalf("permissive config read as %#v", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("so_mode=enforcing\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	if got := readSOConfig(); len(got) != 0 {
		t.Fatalf("symlinked config read as %#v", got)
	}
}

// Pruning is a direct storage concern: weights must survive, malformed lines
// must not be resurrected, and a no-op must not rewrite the file.
func TestGapStatePruneComboModelAndProvider(t *testing.T) {
	home := gapStateHome(t)
	path := filepath.Join(home, ".walsy-system1", "combo.txt")
	original := "P\tkeep\t2\nP\tdrop\t3\nQ\tkeep\nP\tdrop\tnotint\nDEMO/x\tdrop\nbadline\n"
	gapStateWriteState(t, path, []byte(original))

	if err := pruneCombo("P", "drop"); err != nil {
		t.Fatal(err)
	}
	steps, err := loadCombo()
	if err != nil {
		t.Fatal(err)
	}
	want := []stateStep{{Provider: "P", Model: "keep", Weight: 2}, {Provider: "Q", Model: "keep"}}
	if !reflect.DeepEqual(steps, want) {
		t.Fatalf("steps after model prune = %#v, want %#v", steps, want)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "P\tkeep\t2\nQ\tkeep\n" {
		t.Fatalf("persisted combo = %q", raw)
	}

	gapStateWriteState(t, path, []byte(original))
	if err := pruneCombo("P", ""); err != nil {
		t.Fatal(err)
	}
	steps, err = loadCombo()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(steps, []stateStep{{Provider: "Q", Model: "keep"}}) {
		t.Fatalf("steps after provider prune = %#v", steps)
	}

	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := pruneCombo("MISSING", "model"); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("no-op prune rewrote file: %q -> %q", before, after)
	}
}

// Distinct refusal reasons matter to the UI, and a removed key must leave no
// slot behind.
func TestGapStateKeyListRefusalsAndSlots(t *testing.T) {
	gapStateHome(t)
	const name = "Gap Provider"
	wantSlots := make([]int, maxKeysPerProvider)
	for i := 1; i <= maxKeysPerProvider; i++ {
		wantSlots[i-1] = i
		if err := addKey(name, fmt.Sprintf("key-%d", i)); err != nil {
			t.Fatalf("add %d: %v", i, err)
		}
	}
	if slots := keySlots(name); !reflect.DeepEqual(slots, wantSlots) {
		t.Fatalf("slots = %v, want %v", slots, wantSlots)
	}
	if err := addKey(name, "key-9"); !errors.Is(err, errKeyLimit) {
		t.Fatalf("overflow err = %v, want errKeyLimit", err)
	}
	if err := addKey(name, "key-1"); !errors.Is(err, errKeyDuplicate) {
		t.Fatalf("duplicate err = %v, want errKeyDuplicate", err)
	}
	if err := addKey(name, "bad\rkey"); err == nil || errors.Is(err, errKeyDuplicate) || errors.Is(err, errKeyLimit) {
		t.Fatalf("separator key err = %v", err)
	}
	for _, idx := range []int{-1, maxKeysPerProvider} {
		if err := removeKeyAt(name, idx); err == nil || !strings.Contains(err.Error(), "invalid key index") {
			t.Fatalf("index %d err = %v", idx, err)
		}
	}
	if err := removeKeyAt(name, 0); err != nil {
		t.Fatal(err)
	}
	keys, err := loadKeys(name)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != maxKeysPerProvider-1 || keys[0] != "key-2" {
		t.Fatalf("keys after removal = %v", keys)
	}
	if slots := keySlots(name); len(slots) != maxKeysPerProvider-1 || slots[0] != 1 {
		t.Fatalf("slots after removal = %v", slots)
	}
	if err := writeKeyList(name, nil); err != nil {
		t.Fatal(err)
	}
	if n := keyCount(name); n != 0 {
		t.Fatalf("key count after clear = %d", n)
	}
	path, err := keyFilePath(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("cleared key file still exists: %v", err)
	}
	t.Run("concurrent_adds", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		const cname = "Concurrent Provider"
		errs := make(chan error, 4)
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				errs <- addKey(cname, fmt.Sprintf("ck-%d", i))
			}(i)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("concurrent add: %v", err)
			}
		}
		keys, err := loadKeys(cname)
		if err != nil || len(keys) != 4 {
			t.Fatalf("keys after concurrent adds = %v (%v), want 4", keys, err)
		}
	})
}

// State writes are confined to the state dir and its 0700 keys dir.
func TestGapStateWriteStateFileRefusesForeignPaths(t *testing.T) {
	t.Run("foreign and nested paths", func(t *testing.T) {
		gapStateHome(t)
		dir, err := stateDir()
		if err != nil {
			t.Fatal(err)
		}
		keys := filepath.Join(dir, "keys")
		if err := os.MkdirAll(keys, 0700); err != nil {
			t.Fatal(err)
		}
		cases := []struct {
			name, path, want string
		}{
			{"outside state dir", filepath.Join(t.TempDir(), "foreign.txt"), "state path rejected"},
			{"nested dir", filepath.Join(dir, "nested", "f.txt"), "state path rejected"},
			{"target is a dir", keys, "state target rejected"},
		}
		for _, c := range cases {
			err := writeStateFile(c.path, []byte("x"))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
			}
		}
	})

	t.Run("keys dir symlink and mode", func(t *testing.T) {
		home := gapStateHome(t)
		_ = home
		dir, err := stateDir()
		if err != nil {
			t.Fatal(err)
		}
		realKeys := filepath.Join(t.TempDir(), "keys")
		if err := os.Mkdir(realKeys, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realKeys, filepath.Join(dir, "keys")); err != nil {
			t.Fatal(err)
		}
		if err := writeStateFile(filepath.Join(dir, "keys", "f.txt"), []byte("x")); err == nil || !strings.Contains(err.Error(), "keys dir rejected") {
			t.Fatalf("symlinked keys dir err = %v", err)
		}
	})

	t.Run("keys dir permissive mode", func(t *testing.T) {
		gapStateHome(t)
		dir, err := stateDir()
		if err != nil {
			t.Fatal(err)
		}
		keys := filepath.Join(dir, "keys")
		if err := os.Mkdir(keys, 0755); err != nil {
			t.Fatal(err)
		}
		if err := writeStateFile(filepath.Join(keys, "f.txt"), []byte("x")); err == nil || !strings.Contains(err.Error(), "keys dir rejected") {
			t.Fatalf("permissive keys dir err = %v", err)
		}
	})
}

// Untrusted prompt delimiters must be neutralized before the state is sent.
func TestGapDefaultPromptMirrorsLegacyStore(t *testing.T) {
	prv_home(t)
	const text = "NEW-DEFAULT-PROMPT"
	if err := addPrompt("default", text); err != nil {
		t.Fatal(err)
	}
	if got := loadSystemPrompt(); got != text {
		t.Fatalf("legacy system prompt = %q, want %q", got, text)
	}
	if err := removePrompt("default"); err != nil {
		t.Fatal(err)
	}
	if got := loadSystemPrompt(); got != defaultSystemPrompt {
		t.Fatalf("removed default left stale legacy prompt %q", got)
	}
}

// Removing "default" saves prompts.json, then deletes the legacy file. When
// that second step fails the rollback must restore the original prompt set,
// not the already-filtered slice aliased by the in-place delete.
// A failed rollback must be reported, not discarded behind the original error.
func TestPromptRollbackErrorReportsFailure(t *testing.T) {
	cause := errors.New("legacy write failed")
	rollback := errors.New("prompts.json restore failed")
	if got := promptRollbackError(cause, nil); got != cause {
		t.Fatalf("nil rollback error = %v, want original cause", got)
	}
	got := promptRollbackError(cause, rollback)
	if got == nil || !strings.Contains(got.Error(), "legacy write failed") || !strings.Contains(got.Error(), "prompt rollback failed: prompts.json restore failed") {
		t.Fatalf("joined error = %v, want cause and rollback failure", got)
	}
}

func TestGapRemoveDefaultPromptRollbackKeepsOriginalSet(t *testing.T) {
	home := sti_home(t)
	for _, p := range []Prompt{{Name: "default", Text: "one"}, {Name: "alpha", Text: "two"}, {Name: "beta", Text: "three"}} {
		if err := addPrompt(p.Name, p.Text); err != nil {
			t.Fatal(err)
		}
	}
	before := loadPrompts()
	if len(before) != 3 {
		t.Fatalf("precondition prompts = %+v, want 3", before)
	}

	spath := filepath.Join(home, stateDirName, systemPromptFile)
	if err := os.Remove(spath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(spath, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(spath, "blocker"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := removePrompt("default"); err == nil {
		t.Fatal("removePrompt(default) succeeded with legacy path blocked")
	}
	if got := loadPrompts(); !reflect.DeepEqual(got, before) {
		t.Fatalf("rollback persisted %+v, want original %+v", got, before)
	}
}

func TestGapPromptNameDelimiterTokensRejected(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, name := range []string{"<|system|>", "[INST]", "<<SYS>>"} {
		if err := addPrompt(name, "body"); err == nil {
			t.Fatalf("delimiter prompt name %q accepted", name)
		}
	}
	if err := addPrompt("safe", "body"); err != nil {
		t.Fatalf("safe prompt name rejected: %v", err)
	}
	if got := loadPrompts(); len(got) != 1 || got[0].Name != "safe" {
		t.Fatalf("unexpected prompts after rejected names: %+v", got)
	}
}

func TestGapSavePromptsRefusesUnreadableFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path, err := promptsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("precious operator text"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := savePrompts([]Prompt{{Name: "new", Text: "text"}}); err != nil {
		t.Fatalf("savePrompts over unreadable file: %v", err)
	}
	got, err := os.ReadFile(path + ".corrupt")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "precious operator text" {
		t.Fatalf("unreadable prompts backup lost: %q", got)
	}
}

func TestGapSavePromptsRefusesUnreadableMode(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path, err := promptsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`[{"name":"keep","text":"precious"}]`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := savePrompts([]Prompt{{Name: "new", Text: "text"}}); err == nil {
		t.Fatalf("savePrompts accepted unreadable 0644 file")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "precious") {
		t.Fatalf("unreadable prompts overwritten: %q", got)
	}
}

func TestGapStateEscapePromptDelimiters(t *testing.T) {
	in := "keep [INST] then <|system|> and <<tool>> plus [/INST] end"
	want := "keep [DELIMITER] then [DELIMITER] and [DELIMITER] plus [DELIMITER] end"
	if got := escapePromptDelimiters(in); got != want {
		t.Fatalf("escaped = %q, want %q", got, want)
	}
	if got := escapePromptDelimiters("a < b > c"); got != "a < b > c" {
		t.Fatalf("plain angle brackets changed: %q", got)
	}
}

// A restarted chain must reject edits to any earlier body, not merely trust the
// sequence numbers, and must remember which frames already have a decision.
func TestGapStateReceiptChainLoadFailsClosed(t *testing.T) {
	seed := func(t *testing.T) (string, []string) {
		t.Helper()
		gapStateHome(t)
		c := &receiptChain{}
		if _, err := c.appendReceipt(receipt{Event: "decision", Decision: decPin, Reason: "so-admit", Method: "tools/call"}); err != nil {
			t.Fatal(err)
		}
		if _, err := c.appendReceipt(receipt{Event: "decision", Decision: decPass, Reason: "so-no"}); err != nil {
			t.Fatal(err)
		}
		path, err := receiptStorePath()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return path, strings.Split(strings.TrimSpace(string(raw)), "\n")
	}
	rewrite := func(t *testing.T, path string, lines []string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	editLine := func(t *testing.T, line string, change func(r *receipt)) string {
		t.Helper()
		var r receipt
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		change(&r)
		b, err := canonicalJSON(r)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	cases := []struct {
		name   string
		mutate func(t *testing.T, path string, lines []string)
	}{
		{"tampered earlier body", func(t *testing.T, path string, lines []string) {
			lines[0] = editLine(t, lines[0], func(r *receipt) { r.Reason = "tampered" })
			rewrite(t, path, lines)
		}},
		{"bad sequence", func(t *testing.T, path string, lines []string) {
			lines[1] = editLine(t, lines[1], func(r *receipt) { r.Seq = 3 })
			rewrite(t, path, lines)
		}},
		{"bad prev", func(t *testing.T, path string, lines []string) {
			lines[1] = editLine(t, lines[1], func(r *receipt) { r.Prev = strings.Repeat("0", 64) })
			rewrite(t, path, lines)
		}},
		{"truncated tail", func(t *testing.T, path string, lines []string) {
			rewrite(t, path, append(lines, "{"))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path, lines := seed(t)
			c.mutate(t, path, lines)
			if got := loadReceiptChain(); got != nil {
				t.Fatalf("tampered chain loaded: %#v", got)
			}
		})
	}

	t.Run("frames dedup outbound mirror", func(t *testing.T) {
		gapStateHome(t)
		c := &receiptChain{}
		head, err := c.appendReceipt(receipt{Event: "decision", FrameID: "gap-frame", Decision: decPin})
		if err != nil {
			t.Fatal(err)
		}
		loaded := loadReceiptChain()
		if loaded == nil || loaded.seq != 1 || hex.EncodeToString(loaded.head) != head {
			t.Fatalf("valid chain not loaded: %#v head=%s", loaded, head)
		}
		path, err := receiptStorePath()
		if err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		got, err := loaded.appendReceipt(receipt{Event: "outbound_response", FrameID: "gap-frame", Decision: decPass})
		if err != nil {
			t.Fatal(err)
		}
		if got != head {
			t.Fatalf("mirror head = %s, want %s", got, head)
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, after) {
			t.Fatal("outbound mirror appended a second receipt")
		}
	})
}

// The evidence link must point at the same inode, never a foreign ledger.
func TestGapStateReceiptEvidenceLinkFailClosed(t *testing.T) {
	dir := t.TempDir()
	store := filepath.Join(dir, "store.chain")
	evidence := filepath.Join(dir, "evidence", "receipt.chain")
	if err := os.WriteFile(store, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(evidence), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(evidence, []byte("foreign\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := linkReceiptEvidence(store, evidence); !errors.Is(err, errReceiptUnsafeFile) {
		t.Fatalf("foreign evidence err = %v", err)
	}
	if err := os.Remove(evidence); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(store, evidence); err != nil {
		t.Fatal(err)
	}
	if err := linkReceiptEvidence(store, evidence); !errors.Is(err, errReceiptUnsafeFile) {
		t.Fatalf("symlinked evidence err = %v", err)
	}
	if err := os.Remove(evidence); err != nil {
		t.Fatal(err)
	}
	if err := linkReceiptEvidence(store, evidence); err != nil {
		t.Fatal(err)
	}
	src, err := os.Lstat(store)
	if err != nil {
		t.Fatal(err)
	}
	dst, err := os.Lstat(evidence)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(src, dst) {
		t.Fatal("evidence link is not the stored chain")
	}
}

// Registry promotion must reject record-breaking fields before writing a temp
// file or replacing the live registry.
func TestGapStateRegistryWriteRejectsUnsafeFields(t *testing.T) {
	home := gapStateHome(t)
	base := "https://a.example/v1"
	cases := []struct {
		name string
		p    provider
	}{
		{"negative cost", provider{Name: "A", Base: base, KeyEnv: "A_KEY", Cost: -1}},
		{"control byte", provider{Name: "A\nB", Base: base, KeyEnv: "A_KEY"}},
		{"comma in key env", provider{Name: "A", Base: base, KeyEnv: "A,KEY"}},
		{"demo name", provider{Name: "DEMO/A", Base: base, KeyEnv: "A_KEY"}},
		{"remote plaintext", provider{Name: "A", Base: "http://a.example/v1", KeyEnv: "A_KEY"}},
		{"long name", provider{Name: strings.Repeat("A", maxProviderNameLen+1), Base: base, KeyEnv: "A_KEY"}},
	}
	for _, c := range cases {
		if err := writeRegistryLines([]provider{c.p}); err == nil || err.Error() != "invalid field" {
			t.Errorf("%s: err = %v, want invalid field", c.name, err)
		}
	}
	path := filepath.Join(home, ".walsy-system1", "providers.txt")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("failed writes replaced registry: %v", err)
	}
}

// Guard codes and tool-name boundaries are audited, so their mapping must be
// exact rather than derived from a source regex.
// Secret shapes outrank destructive ones, and the regex must catch the
// non-rm overwrite forms on command tools only.
func TestGapStateArgsGuardPrecedenceAndDestructiveVariants(t *testing.T) {
	for _, command := range []string{
		"mkfs.ext4 /dev/x",
		"shred -u /tmp/x",
		"truncate -s 0 /tmp/x",
	} {
		args, err := json.Marshal(map[string]string{"command": command})
		if err != nil {
			t.Fatal(err)
		}
		if got := argsDestructiveCheck("bash", args); !got.Refuse || got.Code != "diff-dangerous-command" {
			t.Errorf("%q: verdict = %+v", command, got)
		}
		if got := argsDestructiveCheck("write_file", args); got.Refuse {
			t.Errorf("non-command tool refused %q", command)
		}
	}
	both := json.RawMessage(`{"command":"rm -rf /; -----BEGIN RSA PRIVATE KEY-----"}`)
	if got := argsGuardCheck("bash", both); !got.Refuse || got.Code != "diff-secret" {
		t.Fatalf("secret precedence = %+v, want diff-secret", got)
	}
	literals := []struct{ key, val, want string }{
		{"token", "short", ""},
		{"token", "${API_KEY}", ""},
		{"token", "your", ""},
		{"token", "yoursecret", "token assigned a literal value"},
	}
	for _, c := range literals {
		if got := literalSecretKind(c.key, c.val); got != c.want {
			t.Errorf("literalSecretKind(%q,%q) = %q, want %q", c.key, c.val, got, c.want)
		}
	}
	added, removed := diffLines("a\r\nb\n", "a\nb\r\n")
	if len(added) != 0 || len(removed) != 0 {
		t.Fatalf("CRLF line endings counted as a change: added=%v removed=%v", added, removed)
	}
}

// A short risk key must not be covered by a substring of a longer word, and
// repeated aliases across ledger lists must collapse to one missing item.
func TestGapStateFinalAuditWordBoundariesAndRiskDedup(t *testing.T) {
	if mentionsKey("verified tests", "test") {
		t.Fatal("test covered by tests")
	}
	if mentionsKey("verified _test_", "test") {
		t.Fatal("test covered inside underscores")
	}
	if mentionsKey("verified 3test", "test") {
		t.Fatal("test covered after a digit")
	}
	if !mentionsKey("verified test suite", "test") {
		t.Fatal("test at a word boundary not recognized")
	}
	clean := finalAudit(`{"todo":["risk: test"],"risk":["test"],"risks":["TEST"],"done":["verified test suite"]}`)
	if !clean.OK || len(clean.Missing) != 0 {
		t.Fatalf("word-boundary audit = %+v", clean)
	}
	dup := finalAudit(`{"risk":["api timeout","API  TIMEOUT"],"unverified_risks":["api timeout"],"done":[]}`)
	if dup.OK || len(dup.Missing) != 1 || dup.Missing[0] != "risk: api timeout" {
		t.Fatalf("deduplicated risk audit = %+v", dup)
	}
}

// Rune-counted line budgets need an explicit boundary assertion.
func TestGapStateDistillLineRuneBoundary(t *testing.T) {
	// Build the multibyte rune at runtime so the test source stays ASCII-clean.
	multi := string(rune(0xE9))
	atCap := strings.Repeat(multi, maxSOEvidenceLineChars)
	out, ok := distillSOState(StateSkeleton{State: atCap})
	if !ok || len(out.Evidence) != 1 || utf8.RuneCountInString(out.Evidence[0]) != maxSOEvidenceLineChars {
		t.Fatalf("at-cap rune line dropped: %#v ok=%v", out, ok)
	}
	over := atCap + multi
	if got, ok := distillSOState(StateSkeleton{State: over}); ok || len(got.Evidence) != 0 {
		t.Fatalf("over-cap rune line kept: %#v ok=%v", got, ok)
	}
}

func configCacheTestHome(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir, err := stateDirPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	soConfigSnapMu.Lock()
	soConfigSnap = soConfigSnapshot{}
	soConfigSnapMu.Unlock()
	return filepath.Join(dir, "config.txt")
}

func configCacheIsEmpty(t *testing.T) {
	t.Helper()
	soConfigSnapMu.Lock()
	cached := soConfigSnap
	soConfigSnapMu.Unlock()
	if cached.info != nil {
		t.Fatal("snapshot published for a read that did not come from the stamped file")
	}
}

// The mode can change after the cache's Lstat and before the read. That error
// must not be pinned to the earlier 0600 stamp: restoring 0600 on the same
// inode must reread and recover.
func TestConfigCacheModeRaceRecovers(t *testing.T) {
	path := configCacheTestHome(t)
	want := "mode=advisory\n"
	if err := os.WriteFile(path, []byte(want), 0600); err != nil {
		t.Fatal(err)
	}

	orig := soConfigReader()
	setSOConfigReader(func(p string) ([]byte, os.FileInfo, error) {
		setSOConfigReader(orig)
		if err := os.Chmod(p, 0644); err != nil {
			t.Fatal(err)
		}
		return orig(p)
	})
	defer setSOConfigReader(orig)

	if _, err := loadSOConfigSnapshot(); err == nil {
		t.Fatal("want mode rejection")
	}
	configCacheIsEmpty(t)

	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := loadSOConfigSnapshot()
	if err != nil || string(got) != want {
		t.Fatalf("recovered read = %q, %v; want %q", got, err, want)
	}
}

// A cold miss seen between Lstat and read has no file handle. It must not be
// cached under an existing file's stamp: restoring that file must be reread.
func TestConfigCacheMissingPathRecovers(t *testing.T) {
	path := configCacheTestHome(t)
	want := "mode=enforcing\n"
	if err := os.WriteFile(path, []byte(want), 0600); err != nil {
		t.Fatal(err)
	}
	aside := path + ".aside"

	orig := soConfigReader()
	setSOConfigReader(func(p string) ([]byte, os.FileInfo, error) {
		setSOConfigReader(orig)
		if err := os.Rename(p, aside); err != nil {
			t.Fatal(err)
		}
		return orig(p)
	})
	defer setSOConfigReader(orig)

	got, err := loadSOConfigSnapshot()
	if err != nil || len(got) != 0 {
		t.Fatalf("missing read = %q, %v; want empty, nil", got, err)
	}
	configCacheIsEmpty(t)

	if err := os.Rename(aside, path); err != nil {
		t.Fatal(err)
	}
	got, err = loadSOConfigSnapshot()
	if err != nil || string(got) != want {
		t.Fatalf("restored read = %q, %v; want %q", got, err, want)
	}
}

// An in-place edit between Lstat and read keeps the inode but not the stamp;
// those bytes must not be published under the stamp that no longer describes them.
func TestConfigCacheEditedInPlaceNotPublished(t *testing.T) {
	path := configCacheTestHome(t)
	if err := os.WriteFile(path, []byte("old\n"), 0600); err != nil {
		t.Fatal(err)
	}

	orig := soConfigReader()
	setSOConfigReader(func(p string) ([]byte, os.FileInfo, error) {
		setSOConfigReader(orig)
		if err := os.WriteFile(p, []byte("new-and-longer\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return orig(p)
	})
	defer setSOConfigReader(orig)

	if _, err := loadSOConfigSnapshot(); err != nil {
		t.Fatal(err)
	}
	configCacheIsEmpty(t)
}

// An unsafe shape must drop an earlier success, so a later file that reuses
// the same stamp cannot be served from the cache.
func TestConfigCacheUnsafeShapeDropsEarlierSuccess(t *testing.T) {
	path := configCacheTestHome(t)
	if err := os.WriteFile(path, []byte("mode=advisory\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSOConfigSnapshot(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSOConfigSnapshot(); err == nil {
		t.Fatal("want mode rejection")
	}
	configCacheIsEmpty(t)
}

// A replacement between Lstat and read yields valid bytes from a different
// inode; those bytes must not be published under the old stamp.
func TestConfigCacheReplacedHandleNotPublished(t *testing.T) {
	path := configCacheTestHome(t)
	if err := os.WriteFile(path, []byte("old\n"), 0600); err != nil {
		t.Fatal(err)
	}

	orig := soConfigReader()
	setSOConfigReader(func(p string) ([]byte, os.FileInfo, error) {
		setSOConfigReader(orig)
		if err := os.Rename(p, p+".old"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("new\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return orig(p)
	})
	defer setSOConfigReader(orig)

	if _, err := loadSOConfigSnapshot(); err != nil {
		t.Fatal(err)
	}
	configCacheIsEmpty(t)
}

// gapSmallHome points HOME at a fresh temp dir so config.txt reads are hermetic.
func gapSmallHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

func TestGapSmallPromotionOK(t *testing.T) {
	home := gapSmallHome(t)
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)
	t.Setenv("WALSY_SO_APPROVER", "")

	if promotionOK() {
		t.Fatal("promotionOK() = true with no M1 owner / confidence, want fail-closed false")
	}

	dir := filepath.Join(home, ".walsy-system1")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	body := "so_mode=advisory\nm1_approval_owner=gap-small\nso_go_confidence=0.9\n"
	if err := os.WriteFile(filepath.Join(dir, "config.txt"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if !promotionOK() {
		t.Fatal("promotionOK() = false with owner and confidence 0.9, want true")
	}
}

func TestGapSmallServeHTTP(t *testing.T) {
	gapSmallHome(t)
	t.Setenv("WALSY_SO_MODE", soModeAdvisory)

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 1)
	go func() { errc <- serveHTTP(l) }()

	frame := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	resp, err := authHTTPPost("http://"+l.Addr().String(), "application/json", bytes.NewReader(frame))
	if err != nil {
		_ = l.Close()
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_ = l.Close()
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		_ = l.Close()
		t.Fatalf("response is not JSON-RPC: %v (%q)", err, body)
	}
	if out["jsonrpc"] != "2.0" || out["id"] != float64(1) {
		_ = l.Close()
		t.Fatalf("response shape = %v, want jsonrpc 2.0 id 1", out)
	}
	if _, ok := out["result"]; !ok {
		if _, ok := out["error"]; !ok && out["method"] != "tools/list" {
			_ = l.Close()
			t.Fatalf("response has neither result, error, nor echoed method: %v", out)
		}
	}

	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-errc:
	case <-time.After(5 * time.Second):
		t.Fatal("serveHTTP did not return after listener close")
	}
}

const pingFrame = `{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n"

// Decision caching is process-local. MCP start touches no TMPDIR cache folder;
// persistent state under HOME stays untouched.
func TestNoDiskCacheDirOnMCPStart(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	home := t.TempDir()
	t.Setenv("HOME", home)

	persistentDir := filepath.Join(home, ".walsy-system1")
	if err := os.MkdirAll(persistentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	persistent := filepath.Join(persistentDir, "providers.txt")
	if err := os.WriteFile(persistent, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out := &strings.Builder{}
	runToolsServer(strings.NewReader(pingFrame), out)
	if out.Len() == 0 {
		t.Fatal("stdin transport never opened")
	}
	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("MCP start created temp files: %v", entries)
	}
	if data, err := os.ReadFile(persistent); err != nil || string(data) != "keep\n" {
		t.Fatalf("persistent state touched: %q, %v", data, err)
	}
}
