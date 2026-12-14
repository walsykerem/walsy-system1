package app

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// z1DeadlineWriter records the last deadline armTransportWriteDeadline /
// armWriteDeadline set on it.
type z1DeadlineWriter struct {
	got  time.Time
	hits int
}

func (w *z1DeadlineWriter) Write(p []byte) (int, error) { return len(p), nil }

func (w *z1DeadlineWriter) SetWriteDeadline(t time.Time) error {
	w.got = t
	w.hits++
	return nil
}

// TestZ1RouterBudgetOK drives routerBudgetOK/routerBudgetCap through the real
// env-configured budget. A budget of 2 admits exactly two retries.
func TestZ1RouterBudgetOK(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_ROUTER_RETRY_BUDGET", "2")
	routerReset()
	t.Cleanup(routerReset)

	if cap := routerBudgetCap(); cap != 2 {
		t.Fatalf("routerBudgetCap() = %d, want 2", cap)
	}
	if cap := routerBudgetCap(); cap != 2 {
		t.Fatalf("routerBudgetCap() spent a token: %d, want 2", cap)
	}
	if !routerBudgetOK() {
		t.Fatalf("first routerBudgetOK() = false, want true")
	}
	if !routerBudgetOK() {
		t.Fatalf("second routerBudgetOK() = false, want true")
	}
	if routerBudgetOK() {
		t.Fatalf("third routerBudgetOK() = true, want false (budget spent)")
	}
	if left := routerBudgetLeft(); left != 0 {
		t.Fatalf("routerBudgetLeft() = %d, want 0", left)
	}
}

// TestZ1OpenAuditFile opens the real audit path twice: the second open proves
// the append flag and the 0600 mode survive a reopen.
func TestZ1OpenAuditFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, routerDir, routerAuditName)

	f, err := openAuditFile(path)
	if err != nil {
		t.Fatalf("openAuditFile() error = %v", err)
	}
	if _, err := f.WriteString("first\n"); err != nil {
		t.Fatalf("write first row: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat audit file: %v", err)
	}
	if st.Mode().Perm() != 0600 {
		t.Fatalf("audit mode = %o, want 600", st.Mode().Perm())
	}

	f2, err := openAuditFile(path)
	if err != nil {
		t.Fatalf("reopen openAuditFile() error = %v", err)
	}
	if _, err := f2.WriteString("second\n"); err != nil {
		t.Fatalf("write second row: %v", err)
	}
	f2.Close()

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read audit file: %v", err)
	}
	if string(got) != "first\nsecond\n" {
		t.Fatalf("audit contents = %q, want %q", got, "first\nsecond\n")
	}

	blocker := filepath.Join(home, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if f, err := openAuditFile(filepath.Join(blocker, "audit.jsonl")); err == nil {
		f.Close()
		t.Fatalf("openAuditFile under a file parent succeeded, want MkdirAll error")
	}
}

// TestZ1ReadStateFile covers the exported state trust boundary: missing,
// valid, wrong mode, symlink and oversize.
func TestZ1ReadStateFile(t *testing.T) {
	dir := t.TempDir()

	missing := filepath.Join(dir, "absent.json")
	data, err := ReadStateFile(missing)
	if err != nil || data != nil {
		t.Fatalf("ReadStateFile(missing) = (%q, %v), want (nil, nil)", data, err)
	}

	good := filepath.Join(dir, "good.json")
	if err := os.WriteFile(good, []byte(`{"ok":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	data, err = ReadStateFile(good)
	if err != nil {
		t.Fatalf("ReadStateFile(good) error = %v", err)
	}
	if string(data) != `{"ok":true}` {
		t.Fatalf("ReadStateFile(good) = %q", data)
	}

	loose := filepath.Join(dir, "loose.json")
	if err := os.WriteFile(loose, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStateFile(loose); err == nil || err.Error() != "state file mode rejected" {
		t.Fatalf("ReadStateFile(mode 0644) error = %v, want mode rejected", err)
	}

	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStateFile(link); err == nil || err.Error() != "state file symlink rejected" {
		t.Fatalf("ReadStateFile(symlink) error = %v, want symlink rejected", err)
	}

	big := filepath.Join(dir, "big.json")
	if err := os.WriteFile(big, bytes.Repeat([]byte("a"), maxStateFileBytes+1), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStateFile(big); err == nil || err.Error() != "state file too large" {
		t.Fatalf("ReadStateFile(oversize) error = %v, want too large", err)
	}
}

// TestZ1WrapperOutputTargets unit-tests the pure time-wrapper target walker.
// It has no production caller after commandName inlined the time case, so this
// drives it directly.
func TestZ1WrapperOutputTargets(t *testing.T) {
	got := wrapperOutputTargets(shellWords("time -o /tmp/z1a.out true"), 0)
	if strings.Join(got, "|") != "/tmp/z1a.out" {
		t.Fatalf("time -o targets = %q", got)
	}
	got = wrapperOutputTargets(shellWords("time -a /tmp/z1b.out true"), 0)
	if strings.Join(got, "|") != "/tmp/z1b.out" {
		t.Fatalf("time -a targets = %q", got)
	}
	got = wrapperOutputTargets(shellWords("time --output=/tmp/z1c.out true"), 0)
	if strings.Join(got, "|") != "/tmp/z1c.out" {
		t.Fatalf("time --output= targets = %q", got)
	}
	got = wrapperOutputTargets(shellWords("time --output /tmp/z1d.out true"), 0)
	if strings.Join(got, "|") != "/tmp/z1d.out" {
		t.Fatalf("time --output targets = %q", got)
	}
	if got = wrapperOutputTargets(shellWords("time true"), 0); len(got) != 0 {
		t.Fatalf("time with no output = %q, want none", got)
	}
	got = wrapperOutputTargets(shellWords("Z=1 time -o /tmp/z1e.out true"), 0)
	if strings.Join(got, "|") != "/tmp/z1e.out" {
		t.Fatalf("assignment-prefixed time targets = %q", got)
	}
	if got = wrapperOutputTargets(shellWords("echo hi"), 0); len(got) != 0 {
		t.Fatalf("non-wrapper = %q, want none", got)
	}
	if got = wrapperOutputTargets(shellWords("time"), 0); len(got) != 0 {
		t.Fatalf("bare time = %q, want none", got)
	}
	if got = wrapperOutputTargets(shellWords("time -o"), 0); len(got) != 0 {
		t.Fatalf("time -o with no value = %q, want none", got)
	}
}

// TestZ1CommandExtractorTargets drives dd/compression/failClosed/shortCluster
// through shellWriteTargets, the real command-body path the write guard uses.
func TestZ1CommandExtractorTargets(t *testing.T) {
	targets, ok := shellWriteTargets("dd if=/dev/zero of=/tmp/z1dd.out bs=1 count=1")
	if !ok || strings.Join(targets, "|") != "/tmp/z1dd.out" {
		t.Fatalf("dd targets = (%q, %v), want (/tmp/z1dd.out, true)", targets, ok)
	}
	targets, ok = shellWriteTargets("dd if=/dev/zero bs=1 count=1")
	if !ok || len(targets) != 0 {
		t.Fatalf("dd without of= = (%q, %v), want (none, true)", targets, ok)
	}

	targets, ok = shellWriteTargets("gzip /tmp/z1f.txt")
	if !ok || strings.Join(targets, "|") != "/tmp/z1f.txt" {
		t.Fatalf("gzip targets = (%q, %v)", targets, ok)
	}
	targets, ok = shellWriteTargets("gunzip /tmp/z1g.gz")
	if !ok || strings.Join(targets, "|") != "/tmp/z1g.gz" {
		t.Fatalf("gunzip targets = (%q, %v)", targets, ok)
	}
	targets, ok = shellWriteTargets("gzip -c /tmp/z1f.txt")
	if !ok || len(targets) != 0 {
		t.Fatalf("gzip -c targets = (%q, %v), want (none, true)", targets, ok)
	}
	targets, ok = shellWriteTargets("gzip --list /tmp/z1f.txt")
	if !ok || len(targets) != 0 {
		t.Fatalf("gzip --list targets = (%q, %v), want (none, true)", targets, ok)
	}

	if targets, ok = shellWriteTargets("xargs -0 rm -f"); ok || targets != nil {
		t.Fatalf("xargs = (%q, %v), want fail-closed (nil, false)", targets, ok)
	}

	if targets, ok = shellWriteTargets("perl -Ei -ne 's/a/b/' /tmp/z1h.txt"); ok || targets != nil {
		t.Fatalf("perl -Ei = (%q, %v), want fail-closed (nil, false)", targets, ok)
	}
}

// TestZ1ShortClusterHas unit-tests the short-option scan.
func TestZ1ShortClusterHas(t *testing.T) {
	cases := []struct {
		w    string
		r    byte
		want bool
	}{
		{"-Ei", 'i', true},
		{"-ri", 'i', true},
		{"-ni", 'i', true},
		{"-i", 'i', false},
		{"-i.bak", 'i', false},
		{"--in-place", 'i', false},
		{"-e", 'i', false},
		{"e", 'i', false},
		{"", 'i', false},
		{"-E", 'i', false},
	}
	for _, c := range cases {
		if got := shortClusterHas(c.w, c.r); got != c.want {
			t.Fatalf("shortClusterHas(%q, %q) = %v, want %v", c.w, c.r, got, c.want)
		}
	}
}

// TestZ1RefuseRedirect pins both redirect guards to the same HTTP contract.
func TestZ1RefuseRedirect(t *testing.T) {
	if err := refuseRedirect(nil, nil); err != http.ErrUseLastResponse {
		t.Fatalf("refuseRedirect() = %v, want ErrUseLastResponse", err)
	}
	if err := transportRefuseRedirect(nil, nil); err != http.ErrUseLastResponse {
		t.Fatalf("transportRefuseRedirect() = %v, want ErrUseLastResponse", err)
	}
}

// TestZ1ArmWriteDeadlines proves a socket-like writer receives a future
// deadline, and a writer without the method is left untouched (no panic).
func TestZ1ArmWriteDeadlines(t *testing.T) {
	w := &z1DeadlineWriter{}
	before := time.Now()
	armTransportWriteDeadline(w, 50*time.Millisecond)
	if w.hits != 1 {
		t.Fatalf("armTransportWriteDeadline hits = %d, want 1", w.hits)
	}
	if !w.got.After(before) || w.got.After(before.Add(2*time.Second)) {
		t.Fatalf("deadline = %v, want ~now+50ms", w.got)
	}

	w2 := &z1DeadlineWriter{}
	armWriteDeadline(w2, 75*time.Millisecond)
	if w2.hits != 1 {
		t.Fatalf("armWriteDeadline hits = %d, want 1", w2.hits)
	}
	if !w2.got.After(before) {
		t.Fatalf("armWriteDeadline deadline = %v, want future", w2.got)
	}

	var plain bytes.Buffer
	armTransportWriteDeadline(&plain, time.Second)
	armWriteDeadline(&plain, time.Second)
}

// TestZ1ListenHTTPError drives the httpListenError.Error method through the
// real listener constructor for both rejection reasons.
func TestZ1ListenHTTPError(t *testing.T) {
	_, err := listenHTTP("203.0.113.9:0")
	if err == nil || err.Error() != "http listen host must be loopback" {
		t.Fatalf("listenHTTP(non-loopback) error = %v, want loopback message", err)
	}
	_, err = listenHTTP("127.0.0.1:99999")
	if err == nil || err.Error() != "invalid http listen port" {
		t.Fatalf("listenHTTP(bad port) error = %v, want port message", err)
	}
	_, err = listenHTTP("127.0.0.1:notaport")
	if err == nil || err.Error() != "invalid http listen port" {
		t.Fatalf("listenHTTP(garbage port) error = %v, want port message", err)
	}

	l, err := listenHTTP("127.0.0.1:0")
	if err != nil {
		t.Fatalf("listenHTTP(loopback) error = %v", err)
	}
	l.Close()
}

// z1SOAnswer is a full-distribution approval for the generic gate question.
const z1SOAnswer = `{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95,` +
	`"probabilities":{"yes":0.9,"no":0.07,"other":0.03}}}}`

func z1SO(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(handler)
	orig := soEndpoint
	soEndpoint = srv.URL
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WALSY_SO_MODE", "advisory")
	t.Setenv("EVREN_API_KEY", "z1-key-not-a-real-credential")
	routerReset()
	t.Cleanup(func() {
		soEndpoint = orig
		srv.Close()
		routerReset()
	})
}

// TestZ1ActFailClosed pins the layer0 refusal before any SO call.
func TestZ1ActFailClosed(t *testing.T) {
	var a soAutonomy
	calls := 0
	res := a.act("s", soQuestion{Type: "choice"}, layer0{}, "suggestion",
		func() error { calls++; return nil })
	if res.Acted || res.Reason != "layer0-gate" || res.ID != "" {
		t.Fatalf("act(layer0 refused) = %+v, want reason layer0-gate", res)
	}
	if calls != 0 {
		t.Fatalf("op called %d times on a refused gate, want 0", calls)
	}
}

// TestZ1ActApprovedAndDuplicate drives the full act path: a strong SO approval
// runs op once, and a repeat suggestion is refused as a duplicate.
func TestZ1ActApprovedAndDuplicate(t *testing.T) {
	z1SO(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, z1SOAnswer)
	})

	var a soAutonomy
	q := soQuestion{Type: "choice", Criteria: map[string]string{
		"yes": "in scope", "no": "out of scope", "other": "unknown"}}
	calls := 0
	res := a.act("state text", q, layer0{NeedLabel: true, NoScratch: true, Safe: true, Reversible: true, CleanRename: true},
		"do the reversible thing", func() error { calls++; return nil })
	if !res.Acted || res.Reason != "" || res.ID == "" {
		t.Fatalf("act(approved) = %+v, want acted", res)
	}
	if calls != 1 {
		t.Fatalf("op called %d times, want 1", calls)
	}

	dup := a.act("state text", q, layer0{NeedLabel: true, NoScratch: true, Safe: true, Reversible: true, CleanRename: true},
		"do the reversible thing", func() error { calls++; return nil })
	if dup.Acted || dup.Reason != "duplicate" || dup.ID != res.ID {
		t.Fatalf("act(duplicate) = %+v, want duplicate with id %q", dup, res.ID)
	}
	if calls != 1 {
		t.Fatalf("op called %d times after duplicate, want 1", calls)
	}
}

// TestZ1ActDegraded covers the degraded-answer refusal: a malformed SO body
// never reaches op.
func TestZ1ActDegraded(t *testing.T) {
	z1SO(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, "not json")
	})

	var a soAutonomy
	q := soQuestion{Type: "choice", Criteria: map[string]string{
		"yes": "in scope", "no": "out of scope", "other": "unknown"}}
	f := layer0{NeedLabel: true, NoScratch: true, Safe: true, Reversible: true, CleanRename: true}

	calls := 0
	res := a.act("state text", q, f, "degraded suggestion", func() error { calls++; return nil })
	if res.Acted || res.Reason != "so-degraded" || calls != 0 {
		t.Fatalf("act(degraded) = %+v calls=%d, want reason so-degraded", res, calls)
	}
}

// TestZ1ActActionFailed covers the failed-action refusal after a strong
// approval.
func TestZ1ActActionFailed(t *testing.T) {
	z1SO(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, z1SOAnswer)
	})

	var a soAutonomy
	q := soQuestion{Type: "choice", Criteria: map[string]string{
		"yes": "in scope", "no": "out of scope", "other": "unknown"}}
	f := layer0{NeedLabel: true, NoScratch: true, Safe: true, Reversible: true, CleanRename: true}

	failed := false
	res := a.act("state text", q, f, "failing suggestion", func() error {
		failed = true
		return io.EOF
	})
	if res.Acted || res.Reason != "action-failed" || !failed {
		t.Fatalf("act(action failed) = %+v failed=%v, want reason action-failed", res, failed)
	}
}

// TestZ1ActProbabilityRefusals pins the malformed-distribution and low-confidence
// refusals. Each is a trust-boundary check that must never reach op.
func TestZ1ActProbabilityRefusals(t *testing.T) {
	f := layer0{NeedLabel: true, NoScratch: true, Safe: true, Reversible: true, CleanRename: true}
	q := soQuestion{Type: "choice", Criteria: map[string]string{
		"yes": "in scope", "no": "out of scope", "other": "unknown"}}
	cases := []struct{ name, body, want string }{
		{"empty probabilities",
			`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95}}}`,
			"invalid_probabilities"},
		{"distribution does not sum to one",
			`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.95,"probabilities":{"yes":0.9,"no":0.9,"other":0.9}}}}`,
			"so-degraded"},
		{"confidence below threshold",
			`{"answers":{"gate":{"type":"choice","choice":"yes","confidence":0.5,"probabilities":{"yes":0.9,"no":0.07,"other":0.03}}}}`,
			"so-low-conf"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := c.body
			z1SO(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				_, _ = io.WriteString(w, body)
			})
			var a soAutonomy
			calls := 0
			res := a.act("state text", q, f, "suggestion-"+c.name, func() error { calls++; return nil })
			if res.Acted || res.Reason != c.want || calls != 0 {
				t.Fatalf("act = %+v calls=%d, want reason %q", res, calls, c.want)
			}
		})
	}
}
