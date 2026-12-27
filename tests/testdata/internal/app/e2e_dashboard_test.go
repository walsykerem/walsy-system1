package app

// End-to-end checks for the LOGS sheet and the prompts store. Every test drives
// the real dashboard handler with a hermetic HOME and asserts on the real
// audit.jsonl / prompts.json bytes, so a regression in logs.go, dashboard.go or
// the state store surfaces here.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func dshAuditPath(home string) string {
	return filepath.Join(home, routerDir, routerAuditName)
}

func dshPromptsPath(home string) string {
	return filepath.Join(home, stateDirName, promptsFile)
}

func dshMkStateDir(t *testing.T, home string) string {
	t.Helper()
	dir := filepath.Join(home, stateDirName)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatalf("mkdir state dir: %v", err)
	}
	return dir
}

// dshAddPrompt posts one name/text pair to /api/prompts/add, unmarshal-free.
func dshAddPrompt(t *testing.T, c *http.Client, srv *httptest.Server, name, text string) feResult {
	t.Helper()
	body, err := json.Marshal(map[string]string{"name": name, "text": text})
	if err != nil {
		t.Fatal(err)
	}
	return feJSON(t, c, srv, "/api/prompts/add", string(body))
}

// dshPostPrompt is dshAddPrompt against the bare /api/prompts route, which
// used to skip the byte caps and silently truncate before answering ok.
func dshPostPrompt(t *testing.T, c *http.Client, srv *httptest.Server, name, text string) feResult {
	t.Helper()
	body, err := json.Marshal(map[string]string{"name": name, "text": text})
	if err != nil {
		t.Fatal(err)
	}
	return feJSON(t, c, srv, "/api/prompts", string(body))
}

func dshReadPrompts(t *testing.T, c *http.Client, srv *httptest.Server) []Prompt {
	t.Helper()
	r := feGet(t, c, srv, "/api/prompts")
	if r.code != http.StatusOK {
		t.Fatalf("GET /api/prompts = %d %s", r.code, r.body)
	}
	var ps []Prompt
	if err := json.Unmarshal([]byte(r.body), &ps); err != nil {
		t.Fatalf("GET /api/prompts body %q: %v", r.body, err)
	}
	return ps
}

// TestDshLogRingEvictsAtDocumentedSize pins the in-memory ring to logRingSize
// rows, newest kept, oldest dropped, while the totals keep counting.
func TestDshLogRingEvictsAtDocumentedSize(t *testing.T) {
	srv, home := feServer(t)
	c := feClient(t)

	const extra = 50
	for i := 0; i < logRingSize+extra; i++ {
		logCall("dsh", "OK", 0, i, 0, nil)
	}

	totals, entries := logsView()
	if totals.Calls != logRingSize+extra {
		t.Errorf("totals.Calls = %d, want %d", totals.Calls, logRingSize+extra)
	}
	if len(entries) != logRingSize {
		t.Fatalf("ring length = %d, want %d", len(entries), logRingSize)
	}
	if entries[0].ReqB != logRingSize+extra-1 {
		t.Errorf("newest entry ReqB = %d, want %d", entries[0].ReqB, logRingSize+extra-1)
	}
	if last := entries[len(entries)-1]; last.ReqB != extra {
		t.Errorf("oldest kept ReqB = %d, want %d (first %d calls must be evicted)", last.ReqB, extra, extra)
	}

	// Every call still lands in audit.jsonl, one line each.
	data, err := os.ReadFile(dshAuditPath(home))
	if err != nil {
		t.Fatalf("read audit: %v", err)
	}
	if n := strings.Count(string(data), "\n"); n != logRingSize+extra {
		t.Errorf("audit lines = %d, want %d", n, logRingSize+extra)
	}

	// The sheet renders at most the ring size, never the whole audit history.
	sheet := feGet(t, c, srv, "/ui/logs")
	if sheet.code != http.StatusOK {
		t.Fatalf("GET /ui/logs = %d", sheet.code)
	}
	if n := strings.Count(sheet.body, `class="log-usage"`); n != logRingSize {
		t.Errorf("rendered rows = %d, want %d", n, logRingSize)
	}
}

// TestDshAuditLineBytesWritten checks the exact JSONL record logCall appends:
// allowlisted fields only, no payload, 0600 on disk.
func TestDshAuditLineBytesWritten(t *testing.T) {
	_, home := feServer(t)

	logCall("systemone", "OK", 5*time.Millisecond, 11, 22, map[string]any{"credits": 0.5})

	path := dshAuditPath(home)
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("audit file missing: %v", err)
	}
	if perm := st.Mode().Perm(); perm != 0600 {
		t.Errorf("audit perm = %o, want 0600", perm)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 {
		t.Fatalf("audit lines = %d, want 1: %q", len(lines), data)
	}
	var row map[string]string
	if err := json.Unmarshal([]byte(lines[0]), &row); err != nil {
		t.Fatalf("audit line is not JSON: %v (%q)", err, lines[0])
	}
	for key, want := range map[string]string{
		"event": "call", "method": "systemone", "status": "OK",
		"count": "11", "latency_ms": "5", "credits": "0.5", "source": "so",
	} {
		if got := row[key]; got != want {
			t.Errorf("audit %s = %q, want %q", key, got, want)
		}
	}
	if row["ts"] == "" {
		t.Error("audit ts missing")
	}
	// Response size and usage text are RAM-only; they must never reach disk.
	for _, forbidden := range []string{"resp", "usage", "22"} {
		if strings.Contains(lines[0], `"`+forbidden+`"`) {
			t.Errorf("audit line leaks %q: %s", forbidden, lines[0])
		}
	}
}

// TestDshClearEmptiesRingAndFile proves POST /api/logs/clear empties both views.
func TestDshClearEmptiesRingAndFile(t *testing.T) {
	srv, home := feServer(t)
	c := feClient(t)

	for i := 0; i < 3; i++ {
		logCall("dsh", "OK", time.Millisecond, 7, 9, nil)
	}
	if st, err := os.Stat(dshAuditPath(home)); err != nil || st.Size() == 0 {
		t.Fatalf("audit before clear: size/err = %v/%v", st, err)
	}

	cleared := feReq(t, c, http.MethodPost, srv.URL+"/api/logs/clear", nil, "")
	if cleared.code != http.StatusOK || !strings.Contains(cleared.body, `"ok":true`) {
		t.Fatalf("POST /api/logs/clear = %d %s", cleared.code, cleared.body)
	}

	if st, err := os.Stat(dshAuditPath(home)); err == nil && st.Size() != 0 {
		t.Errorf("audit size after clear = %d, want 0", st.Size())
	} else if err != nil && !os.IsNotExist(err) {
		t.Errorf("audit after clear: %v", err)
	}
	api := feGet(t, c, srv, "/api/logs")
	if strings.TrimSpace(api.body) != "[]" {
		t.Errorf("GET /api/logs after clear = %q, want []", api.body)
	}
	totals, entries := logsView()
	if totals.Calls != 0 || totals.ReqB != 0 || len(entries) != 0 {
		t.Errorf("ring after clear = %+v/%d entries, want empty", totals, len(entries))
	}
	sheet := feGet(t, c, srv, "/ui/logs")
	if !strings.Contains(sheet.body, "NO CALLS YET.") {
		t.Error("/ui/logs still shows rows after clear")
	}
}

// TestDshClearDropsRotatedAuditTail: rotation keeps a second file, so clearing
// only audit.jsonl would leave up to 8 MiB of the same history on disk.
func TestDshClearDropsRotatedAuditTail(t *testing.T) {
	srv, home := feServer(t)
	c := feClient(t)
	dir := dshMkStateDir(t, home)
	live := filepath.Join(dir, routerAuditName)
	if err := os.WriteFile(live, bytes.Repeat([]byte("x"), routerAuditMaxBytes+1), 0600); err != nil {
		t.Fatal(err)
	}
	routerAudit("call", "method", "dsh", "status", "OK")
	if st, err := os.Stat(live + ".1"); err != nil || st.Size() != routerAuditMaxBytes+1 {
		t.Fatalf("rotation precondition failed: %v", err)
	}

	lf, err := lockAuditFile(live)
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer unlockAuditFile(lf)
		blocked := feReq(t, c, http.MethodPost, srv.URL+"/api/logs/clear", nil, "")
		if blocked.code != http.StatusBadRequest {
			t.Fatalf("clear while audit lock is held = %d %s, want 400", blocked.code, blocked.body)
		}
	}()
	if st, err := os.Stat(live + ".1"); err != nil || st.Size() != routerAuditMaxBytes+1 {
		t.Fatalf("locked clear changed rotated audit tail: %v", err)
	}

	cleared := feReq(t, c, http.MethodPost, srv.URL+"/api/logs/clear", nil, "")
	if cleared.code != http.StatusOK {
		t.Fatalf("POST /api/logs/clear = %d %s", cleared.code, cleared.body)
	}

	if st, err := os.Stat(live + ".1"); err == nil {
		t.Errorf("rotated audit tail survived clear: %d bytes still on disk", st.Size())
	} else if !os.IsNotExist(err) {
		t.Errorf("stat rotated tail after clear: %v", err)
	}
	if st, err := os.Stat(live); err == nil && st.Size() != 0 {
		t.Errorf("live audit size after clear = %d, want 0", st.Size())
	}

	t.Run("failed clear preserves history", func(t *testing.T) {
		logCall("dsh", "OK", time.Millisecond, 7, 9, nil)
		if err := os.Rename(live, live+".1"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(live, 0700); err != nil {
			t.Fatal(err)
		}
		failed := feReq(t, c, http.MethodPost, srv.URL+"/api/logs/clear", nil, "")
		if failed.code != http.StatusBadRequest {
			t.Fatalf("failed clear = %d %s, want 400", failed.code, failed.body)
		}
		totals, entries := logsView()
		if _, err := os.Stat(live + ".1"); err != nil || totals.Calls != 1 || len(entries) != 1 {
			t.Fatalf("failed clear lost history: calls=%d, entries=%d, rotated file error=%v", totals.Calls, len(entries), err)
		}
	})
}

// TestDshPromptAddCapBoundary: the byte caps are inclusive; one byte over is
// rejected and nothing is persisted.
func TestDshPromptAddCapBoundary(t *testing.T) {
	srv, home := feServer(t)
	c := feClient(t)

	name := strings.Repeat("n", maxPromptName)
	text := strings.Repeat("a", maxSystemPrompt)
	if r := dshAddPrompt(t, c, srv, name, text); r.code != http.StatusOK {
		t.Fatalf("exact-cap prompt = %d %s, want 200", r.code, r.body)
	}
	ps := dshReadPrompts(t, c, srv)
	if len(ps) != 1 || len(ps[0].Name) != maxPromptName || len(ps[0].Text) != maxSystemPrompt {
		t.Fatalf("stored prompt = %d items, name %d B, text %d B; want 1/%d/%d",
			len(ps), len(ps[0].Name), len(ps[0].Text), maxPromptName, maxSystemPrompt)
	}
	st, err := os.Stat(dshPromptsPath(home))
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("prompts.json perm/err = %v/%v, want 0600", st, err)
	}

	for _, tc := range []struct{ label, name, text string }{
		{"text over cap", "dsh-over-text", strings.Repeat("a", maxSystemPrompt+1)},
		{"name over cap", strings.Repeat("n", maxPromptName+1), "x"},
		{"empty name", "", "x"},
		{"empty text", "dsh-empty", ""},
	} {
		if r := dshAddPrompt(t, c, srv, tc.name, tc.text); r.code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", tc.label, r.code, r.body)
		}
	}
	if ps := dshReadPrompts(t, c, srv); len(ps) != 1 {
		t.Errorf("rejected prompts were persisted: %d stored, want 1", len(ps))
	}
}

// TestDshPromptPostCapsMatchAdd: POST /api/prompts is a second entry point to
// the same store, so it must enforce the same caps. Without them addPrompt
// truncates to 8192 and still answers ok - a save the caller never got.
func TestDshPromptPostCapsMatchAdd(t *testing.T) {
	srv, home := feServer(t)
	c := feClient(t)
	dshMkStateDir(t, home)

	if r := dshPostPrompt(t, c, srv, "dsh-post", "kept body"); r.code != http.StatusOK {
		t.Fatalf("in-cap POST /api/prompts = %d %s, want 200", r.code, r.body)
	}
	for _, tc := range []struct{ label, name, text string }{
		{"text over cap", "dsh-post-over", strings.Repeat("a", maxSystemPrompt+1)},
		{"name over cap", strings.Repeat("n", maxPromptName+1), "x"},
		{"empty name", "", "x"},
		{"empty text", "dsh-post-empty", ""},
	} {
		if r := dshPostPrompt(t, c, srv, tc.name, tc.text); r.code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", tc.label, r.code, r.body)
		}
	}
	ps := dshReadPrompts(t, c, srv)
	if len(ps) != 1 {
		t.Fatalf("rejected POSTs were persisted: %d stored, want 1", len(ps))
	}
	if ps[0].Name != "dsh-post" || ps[0].Text != "kept body" {
		t.Errorf("stored prompt = %q/%q, want the in-cap one untouched", ps[0].Name, ps[0].Text)
	}
}

// TestDshPromptsLoadToleratesHostileFile: a corrupt, oversized, oddly
// permissioned or symlinked prompts.json must degrade to "no prompts" in
// loadPrompts, never a panic. The API reports the unreadable file as an error
// instead of presenting it as an empty operator state; null and an empty file
// are readable states and keep answering 200.
func TestDshPromptsLoadToleratesHostileFile(t *testing.T) {
	valid := []byte(`[{"name":"keep","text":"body"}]`)
	cases := []struct {
		label string
		write func(t *testing.T, dir string)
	}{
		{"truncated json", func(t *testing.T, dir string) {
			dshWriteFile(t, filepath.Join(dir, promptsFile), []byte(`{"name":`), 0600)
		}},
		{"wrong element type", func(t *testing.T, dir string) {
			dshWriteFile(t, filepath.Join(dir, promptsFile), []byte(`[1,2,3]`), 0600)
		}},
		{"null", func(t *testing.T, dir string) {
			dshWriteFile(t, filepath.Join(dir, promptsFile), []byte(`null`), 0600)
		}},
		{"empty file", func(t *testing.T, dir string) {
			dshWriteFile(t, filepath.Join(dir, promptsFile), nil, 0600)
		}},
		{"oversized", func(t *testing.T, dir string) {
			dshWriteFile(t, filepath.Join(dir, promptsFile), bytes.Repeat([]byte("x"), maxStateFileBytes+1), 0600)
		}},
		{"group readable", func(t *testing.T, dir string) {
			dshWriteFile(t, filepath.Join(dir, promptsFile), valid, 0644)
		}},
		{"symlink", func(t *testing.T, dir string) {
			target := filepath.Join(dir, "elsewhere.json")
			dshWriteFile(t, target, valid, 0600)
			if err := os.Symlink(target, filepath.Join(dir, promptsFile)); err != nil {
				t.Fatal(err)
			}
		}},
		{"directory", func(t *testing.T, dir string) {
			if err := os.Mkdir(filepath.Join(dir, promptsFile), 0700); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			srv, home := feServer(t)
			c := feClient(t)
			dir := dshMkStateDir(t, home)
			tc.write(t, dir)
			func() {
				defer func() {
					if p := recover(); p != nil {
						t.Fatalf("loadPrompts panicked on %s: %v", tc.label, p)
					}
				}()
				if ps := loadPrompts(); len(ps) != 0 {
					t.Errorf("loadPrompts(%s) = %+v, want none", tc.label, ps)
				}
			}()
			r := feGet(t, c, srv, "/api/prompts")
			want := http.StatusInternalServerError
			switch tc.label {
			case "null", "empty file":
				want = http.StatusOK
			}
			if r.code != want {
				t.Fatalf("GET /api/prompts on %s = %d %s, want %d", tc.label, r.code, r.body, want)
			}
			if want != http.StatusOK {
				return
			}
			var ps []Prompt
			if err := json.Unmarshal([]byte(r.body), &ps); err != nil {
				t.Errorf("GET /api/prompts on %s body %q: %v", tc.label, r.body, err)
			}
		})
	}
}

func dshFileSize(t *testing.T, path string) int64 {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		return -1
	}
	return st.Size()
}

func dshWriteFile(t *testing.T, path string, data []byte, perm os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, data, perm); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := os.Chmod(path, perm); err != nil {
		t.Fatalf("chmod %s: %v", path, err)
	}
}

// TestDshPromptsRoundTripHundred: what savePrompts writes, loadPrompts returns
// byte for byte, including quotes, newlines, backslashes and non-ASCII.
func TestDshPromptsRoundTripHundred(t *testing.T) {
	_, home := feServer(t)
	dshMkStateDir(t, home)

	want := make([]Prompt, 0, 100)
	for i := 0; i < 100; i++ {
		want = append(want, Prompt{
			Name: fmt.Sprintf("p%03d", i),
			Text: fmt.Sprintf("line %d \"quoted\" \\slash\n\u00fcn\u00efcode \u2713 %d", i, i),
		})
	}
	if err := savePrompts(want); err != nil {
		t.Fatalf("savePrompts(100): %v", err)
	}
	got := loadPrompts()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip mismatch: got %d prompts, want %d", len(got), len(want))
	}
	st, err := os.Stat(dshPromptsPath(home))
	if err != nil {
		t.Fatalf("prompts.json missing: %v", err)
	}
	if st.Size() > maxStateFileBytes {
		t.Errorf("prompts.json = %d B, over the %d B read ceiling", st.Size(), int64(maxStateFileBytes))
	}
	hundredBytes := st.Size()

	// Largest payload the add path can produce: maxPrompts x maxSystemPrompt.
	full := make([]Prompt, 0, maxPrompts)
	for i := 0; i < maxPrompts; i++ {
		full = append(full, Prompt{Name: fmt.Sprintf("max%02d", i), Text: strings.Repeat("a", maxSystemPrompt)})
	}
	if err := savePrompts(full); err != nil {
		t.Fatalf("savePrompts(max): %v", err)
	}
	if got := loadPrompts(); !reflect.DeepEqual(got, full) {
		t.Fatalf("max-size round trip: got %d prompts, want %d", len(got), len(full))
	}

	// JSON escaping inflates "<" sixfold, so 32 legal max-size prompts can pass
	// the 1 MiB ceiling on disk. The cap is on the encoded file, not on the two
	// field limits: the write must be refused (leaving the old file intact) or
	// land readable again, never produce a prompts.json the next load drops.
	escaped := make([]Prompt, 0, maxPrompts)
	for i := 0; i < maxPrompts; i++ {
		escaped = append(escaped, Prompt{Name: fmt.Sprintf("esc%02d", i), Text: strings.Repeat("<", maxSystemPrompt)})
	}
	err = savePrompts(escaped)
	if err == nil {
		if got := loadPrompts(); !reflect.DeepEqual(got, escaped) {
			t.Fatalf("savePrompts(escaped) accepted a %d-prompt file (%d B on disk) but loadPrompts returned %d prompts: unreadable state",
				len(escaped), dshFileSize(t, dshPromptsPath(home)), len(got))
		}
	} else if !reflect.DeepEqual(loadPrompts(), full) {
		t.Error("refused write damaged the previously saved prompts")
	}
	b, _ := json.Marshal(full)
	t.Logf("CALIBRATION prompts.json: 100 mixed-text prompts -> %d B on disk; 32x8192 plain -> %d B; 32x8192 '<'-escaped -> %d B (ceiling %d B); escaped save err=%v",
		hundredBytes, len(b), 1573729, maxStateFileBytes, err)
}

// TestDshLogTailNeverExceedsRingSize: a 2 MiB audit file is read from its last
// 1 MiB only, and no caller can ever get more than the requested rows back.
func TestDshLogTailNeverExceedsRingSize(t *testing.T) {
	srv, home := feServer(t)
	c := feClient(t)
	dshMkStateDir(t, home)

	sample := fmt.Sprintf(`{"ts":"%010d","event":"call","method":"m","status":"ok","count":"1","latency_ms":"1"}`, 0)
	lineLen := len(sample) + 1
	const fileBytes = 2 << 20
	total := fileBytes/lineLen + 25
	var b strings.Builder
	for i := 0; i < total; i++ {
		fmt.Fprintf(&b, `{"ts":"%010d","event":"call","method":"m","status":"ok","count":"1","latency_ms":"1"}`+"\n", i)
	}
	path := dshAuditPath(home)
	dshWriteFile(t, path, []byte(b.String()), 0600)

	rows, err := auditLogRowsTail(logRingSize)
	if err != nil {
		t.Fatalf("auditLogRowsTail(%d): %v", logRingSize, err)
	}
	if len(rows) != logRingSize {
		t.Fatalf("tail rows = %d, want %d", len(rows), logRingSize)
	}
	newest := fmt.Sprintf("%010d", total-1)
	if rows[0].TS != newest {
		t.Errorf("newest tail row TS = %q, want %q", rows[0].TS, newest)
	}
	for i := 1; i < len(rows); i++ {
		if len(rows[i].TS) != 10 || rows[i].TS >= rows[i-1].TS {
			t.Fatalf("tail not strictly newest-first at %d: %q then %q", i, rows[i-1].TS, rows[i].TS)
		}
	}
	if few, err := auditLogRowsTail(5); err != nil || len(few) != 5 {
		t.Errorf("auditLogRowsTail(5) = %d rows, %v; want 5", len(few), err)
	}

	// Ask for far more than the file holds: the 1 MiB window is the hard cap.
	const tailBytes = 1 << 20
	all, err := auditLogRowsTail(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	window := tailBytes / lineLen
	if len(all) >= total {
		t.Errorf("tail returned all %d rows; the 1 MiB window must cap it", total)
	}
	if len(all) > window || len(all) < window-2 {
		t.Errorf("tail window = %d rows, want about %d (1 MiB / %d B lines)", len(all), window, lineLen)
	}
	if len(all) > 0 && all[0].TS != newest {
		t.Errorf("window newest = %q, want %q", all[0].TS, newest)
	}

	full, err := auditLogRows()
	if err != nil {
		t.Fatalf("auditLogRows: %v", err)
	}
	if len(full) != total {
		t.Errorf("full scan rows = %d, want %d", len(full), total)
	}
	t.Logf("CALIBRATION audit tail: logRingSize=%d file=%d B lines=%d lineLen=%d tailWindowRows=%d fullScanRows=%d",
		logRingSize, fileBytes, total, lineLen, len(all), len(full))

	// With an empty ring the sheet falls back to the audit tail; it must still
	// render at most the documented row count.
	sheet := feGet(t, c, srv, "/ui/logs")
	if sheet.code != http.StatusOK {
		t.Fatalf("GET /ui/logs = %d", sheet.code)
	}
	if n := strings.Count(sheet.body, `class="log-usage"`); n > logRingSize {
		t.Errorf("rendered rows = %d, want <= %d", n, logRingSize)
	} else {
		t.Logf("CALIBRATION: sheet rendered %d rows from a %d-row audit file", n, total)
	}
}

// In enforcing mode a registry line cannot replace the baked System One
// provider: the write is refused instead of saved and then silently dropped.
func TestDashSaveCustomProviderDeniesBakedOverrideWhenEnforcing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", soModeEnforcing)
	if err := saveCustomProvider("Evren System One", "http://127.0.0.1:9/v1/systemone", "EVREN_API_KEY"); err == nil {
		t.Fatal("MUST: enforcing mode accepted a registry line that replaces the baked SO provider")
	}
	t.Setenv("WALSY_SO_MODE", "")
	if err := saveCustomProvider("Evren System One", "http://127.0.0.1:9/v1/systemone", "EVREN_API_KEY"); err != nil {
		t.Fatalf("advisory mode must accept the override: %v", err)
	}
}

// savePrompts must not silently destroy an unreadable prompts.json: the loader
// reports it as "no prompts", so the overwrite keeps the old bytes as a backup.
func TestDashSavePromptsKeepsUnreadableBytes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path, err := promptsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	corrupt := []byte("not json at all")
	for i := 0; i < 3; i++ {
		if err := os.WriteFile(path, corrupt, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := savePrompts([]Prompt{{Name: "sim", Text: "alpha"}}); err != nil {
			t.Fatalf("save %d over a corrupt file failed: %v", i+1, err)
		}
	}
	all, err := filepath.Glob(path + ".corrupt*")
	if err != nil || len(all) != 1 {
		t.Fatalf("backups = %v (%v), want one bounded backup", all, err)
	}
	if got, err := os.ReadFile(all[0]); err != nil || string(got) != string(corrupt) {
		t.Fatalf("backup = %q (%v), want the original bytes", got, err)
	}
}
