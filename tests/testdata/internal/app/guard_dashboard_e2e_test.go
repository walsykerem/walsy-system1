package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func checkGEWriteGuard(t *testing.T) {
	g := newWriteGuard()
	path := filepath.Join(t.TempDir(), "a.txt")
	if reason, blocked := g.check("read_file", geArgs("path", path)); reason != "" || blocked {
		t.Fatalf("licensing read = %q %v, want clean allow", reason, blocked)
	}
	if reason, blocked := g.check("write_file", geArgs("path", path, "content", "ok")); reason != "" || blocked {
		t.Fatalf("licensed write = %q %v, want clean allow", reason, blocked)
	}
	other := filepath.Join(t.TempDir(), "b.txt")
	want := "write to a path this session never touched: " + other + ": read it first, or state why it is new"
	if reason, blocked := g.check("write_file", geArgs("path", other, "content", "ok")); reason != want || !blocked {
		t.Fatalf("unread write = %q %v, want %q true", reason, blocked, want)
	}
	if got := guardReasonCode(want); got != "unread-write" {
		t.Fatalf("guardReasonCode = %q, want unread-write", got)
	}
	if got := guardReasonCode("write with no readable path"); got != "unread-path" {
		t.Fatalf("guardReasonCode no path = %q, want unread-path", got)
	}
	if got := guardReasonCode("writing secrets to a file is not allowed"); got != "guard" {
		t.Fatalf("guardReasonCode fallback = %q, want guard", got)
	}
	repeatGuard := newWriteGuard()
	if reason, blocked := repeatGuard.check("read_file", geArgs("path", path)); reason != "" || blocked {
		t.Fatalf("repeat licensing = %q %v", reason, blocked)
	}
	repeatArgs := geArgs("path", path, "content", "ok")
	for i := 0; i < guardRepeatLimit; i++ {
		if _, blocked := repeatGuard.check("write_file", repeatArgs); blocked {
			t.Fatalf("write %d blocked early", i+1)
		}
	}
	wantRepeat := "repeated identical call 8 times: change the arguments or say why it must repeat"
	if reason, blocked := repeatGuard.check("write_file", repeatArgs); reason != wantRepeat || !blocked {
		t.Fatalf("repeat = %q %v, want %q true", reason, blocked, wantRepeat)
	}
	if got := guardReasonCode(wantRepeat); got != "repeat" {
		t.Fatalf("repeat reason code = %q, want repeat", got)
	}
}

func checkGEDiffGuard(t *testing.T) {
	v := argsGuardCheck("bash", geArgs("command", "rm -rf /tmp/x"))
	if !v.Refuse || v.Code != "diff-dangerous-command" {
		t.Fatalf("dangerous command = %+v", v)
	}
	wantCommand := "this command deletes or overwrites files wholesale: do it deliberately outside the relay, or narrow it to the exact paths and files you mean."
	if v.Steer != wantCommand {
		t.Fatalf("dangerous command steer = %q, want %q", v.Steer, wantCommand)
	}
	secret := "AKIA1234567890ABCDEF"
	v = argsSecretCheck(geArgs("text", "api_key="+secret))
	if !v.Refuse || v.Code != "diff-secret" {
		t.Fatalf("secret args = %+v", v)
	}
	wantSecret := "keep the secret in the environment or a key store and write a reference instead; the credential-shaped literal stays in local history."
	if v.Steer != wantSecret {
		t.Fatalf("secret steer = %q, want %q", v.Steer, wantSecret)
	}
	if v := argsGuardCheck("write_file", geArgs("path", "x.txt", "content", "hello")); v.Refuse {
		t.Fatalf("ordinary write refused: %+v", v)
	}
	if v := diffSecurityCheck("f.txt", "", "added line\n"); v.Refuse {
		t.Fatalf("clean addition refused: %+v", v)
	}
	v = diffSecurityCheck("f.txt", "old line\n", "")
	if !v.Refuse || v.Code != "diff-wipe" {
		t.Fatalf("wipe = %+v", v)
	}
	wantWipe := "this write empties f.txt: delete the file deliberately, or write the content it should hold."
	if v.Steer != wantWipe {
		t.Fatalf("wipe steer = %q, want %q", v.Steer, wantWipe)
	}
	old := "keep\n" + strings.Repeat("drop\n", 20)
	v = diffSecurityCheck("f.txt", old, "keep\n")
	if !v.Refuse || v.Code != "diff-destructive" {
		t.Fatalf("pure deletion = %+v", v)
	}
	wantDelete := "this diff only removes lines from f.txt: confirm the deletion is intended, or split it into a smaller reviewed change."
	if v.Steer != wantDelete {
		t.Fatalf("deletion steer = %q, want %q", v.Steer, wantDelete)
	}
	if added, removed := diffLines("a\n", "a\nb\n"); len(added) != 1 || added[0] != "b" || len(removed) != 0 {
		t.Fatalf("diffLines = %q %q", added, removed)
	}
}

func checkGEDestructive(t *testing.T) {
	intent := destructiveIntent{Action: "force push", Target: "origin/fix4", Reason: "redo audit", Undo: "restore old ref"}
	first := destructiveQuestion(1, false)
	if !strings.Contains(first.Instructions, "Independent decision 1 of 3.") {
		t.Fatalf("first question = %q", first.Instructions)
	}
	if len(first.Criteria) != 2 || first.Criteria["approve"] == "" || first.Criteria["deny"] == "" {
		t.Fatalf("first criteria = %v", first.Criteria)
	}
	second := destructiveQuestion(2, true)
	if second.Instructions == first.Instructions || !strings.Contains(second.Instructions, "Tighter re-check") {
		t.Fatalf("tightened question = %q", second.Instructions)
	}
	yes := func(id string) soDecision {
		return soDecision{Choice: "approve", AnswerType: "choice", Conf: 0.9, ResponseID: id}
	}
	if destructiveFingerprint(yes("a")) == destructiveFingerprint(yes("b")) {
		t.Fatal("distinct response ids must have distinct fingerprints")
	}
	if destructiveFingerprint(yes("a")) != destructiveFingerprint(yes("a")) {
		t.Fatal("same verdict must fingerprint the same")
	}
	if destructiveApproved(soDecision{Choice: "approve", Conf: 0.79}) {
		t.Fatal("0.79 confidence must not approve")
	}
	if destructiveApproved(soDecision{Choice: "approve", Conf: 0.9, TimedOut: true}) {
		t.Fatal("timed-out verdict must not approve")
	}
	runCalls := 0
	rollbacks := 0
	votes := 0
	out := approveDestructive(destructiveRequest{
		Intent: intent,
		Ask: func(_ string, q soQuestion) soDecision {
			votes++
			return yes("vote-" + strconv.Itoa(votes))
		},
		Run:      func() error { runCalls++; return nil },
		Rollback: func() { rollbacks++ },
	})
	if !out.Approved || out.Reason != "" || out.Calls != 3 || len(out.Verdicts) != 3 {
		t.Fatalf("approval = %+v", out)
	}
	if runCalls != 1 || rollbacks != 0 {
		t.Fatalf("run=%d rollback=%d, want 1/0", runCalls, rollbacks)
	}
	for i, v := range out.Verdicts {
		if v.Slot != i+1 || v.Label != "approve" || v.Confidence != 0.9 || v.StateDigest == "" || v.Fingerprint == "" || v.Retried {
			t.Fatalf("verdict %d = %+v", i, v)
		}
	}
	same := approveDestructive(destructiveRequest{
		Intent:   intent,
		Ask:      func(string, soQuestion) soDecision { return yes("same") },
		Run:      func() error { t.Fatal("must not run on duplicate verdict"); return nil },
		Rollback: func() { rollbacks++ },
	})
	if same.Approved || same.Reason != "duplicate-verdict" || len(same.Verdicts) != 2 {
		t.Fatalf("duplicate approval = %+v", same)
	}
	if rollbacks != 1 {
		t.Fatalf("rollback calls = %d, want 1", rollbacks)
	}
	weak := approveDestructive(destructiveRequest{
		Intent: intent,
		Ask: func(_ string, q soQuestion) soDecision {
			if strings.Contains(q.Instructions, "Tighter re-check") {
				return soDecision{Choice: "deny", Conf: 0.9, ResponseID: "no"}
			}
			return soDecision{Choice: "approve", Conf: 0.5, ResponseID: "weak"}
		},
		Run: func() error { t.Fatal("must not run after cancelled approval"); return nil },
	})
	if weak.Approved || weak.Reason != "approval-cancelled" || weak.Calls != 2 || !weak.Verdicts[0].Retried {
		t.Fatalf("weak approval = %+v", weak)
	}
	invalid := approveDestructive(destructiveRequest{Intent: destructiveIntent{Target: "x"}})
	if invalid.Reason != "invalid-request" || invalid.Calls != 0 {
		t.Fatalf("invalid request = %+v", invalid)
	}
}

func checkGEFinalAudit(t *testing.T) {
	ok := finalAudit(`{"todo":["write tests"],"done":["write tests","verified api timeout under load"],"risk":["api timeout"]}`)
	if !ok.OK || len(ok.Missing) != 0 || ok.Steer != "" {
		t.Fatalf("audited pass = %+v", ok)
	}
	alias := finalAudit(`{"risks":["disk full"],"unverified_risks":["disk full"],"done":["verified disk full"]}`)
	if !alias.OK {
		t.Fatalf("alias pass = %+v", alias)
	}
	missing := finalAudit(`{"todo":["a","b","c","d"],"done":[]}`)
	if missing.OK || len(missing.Missing) != 4 || missing.Missing[0] != "a" {
		t.Fatalf("missing = %+v", missing)
	}
	wantSteer := "do not claim done: finish or verify a; b; c (+1 more), then audit again."
	if missing.Steer != wantSteer {
		t.Fatalf("steer = %q, want %q", missing.Steer, wantSteer)
	}
	risk := finalAudit(`{"unverified_risk":["disk full"],"done":[]}`)
	if risk.OK || len(risk.Missing) != 1 || risk.Missing[0] != "risk: disk full" {
		t.Fatalf("risk = %+v", risk)
	}
	boundary := finalAudit(`{"risk":["test"],"done":["untested test"]}`)
	if boundary.OK {
		t.Fatalf("substring must not count as evidence: %+v", boundary)
	}
	if !wordBefore("\u00e9test", utf8.RuneLen('\u00e9')) || wordBefore("\u2713test", utf8.RuneLen('\u2713')) {
		t.Fatal("wordBefore must treat a Unicode letter as a word byte and a symbol as a boundary")
	}
	if !wordAfter("test\u00e9", 4) || wordAfter("test\u2713", 4) {
		t.Fatal("wordAfter must treat a Unicode letter as a word byte and a symbol as a boundary")
	}
	unreadable := finalAudit(`{`)
	if unreadable.OK || len(unreadable.Missing) == 0 {
		t.Fatalf("unreadable audit must fail closed: %+v", unreadable)
	}
}

func checkGEPreflight(t *testing.T) {
	audCEnv(t)
	if v := preflight(stateEnvelope{}); v.Reason != "layer0-scope" || v.Ambiguous {
		t.Fatalf("empty envelope = %+v", v)
	}
	complete := stateEnvelope{Method: "tools/call", State: "ping", Phase: "pre",
		NeedLabel: true, NoScratch: true, Safe: true, Reversible: true,
		Authority: true, Calibrated: true, OptIn: true}
	if v := preflight(complete); v.Reason != "layer0-static" {
		t.Fatalf("static = %+v", v)
	}
	complete.State = "please classify the ticket"
	if v := preflight(complete); v.Reason != "so-pending" || v.Ambiguous {
		t.Fatalf("decision-shaped = %+v", v)
	}
	complete.NeedLabel = false
	if v := preflight(complete); v.Reason != "so-pending" || !v.Ambiguous {
		t.Fatalf("ambiguous = %+v", v)
	}
	complete.Item = "reasoning.priority"
	if v := preflight(complete); v.Reason != "registry-local" {
		t.Fatalf("registry item = %+v", v)
	}
	if v := preflightFromState(`{"method":"tools/call","state":"ping","phase":"pre"}`); v.Reason != "layer0-scope" {
		t.Fatalf("partial state = %+v", v)
	}
	ring := newPreflightCalibration()
	buf := &bytes.Buffer{}
	old := metricOut
	metricOut = buf
	defer func() { metricOut = old }()
	recordPreflight(preflightVerdict{Reason: "so-pending"}, routeResult{Decision: "allow", Reason: "ok", Covered: true, ConfBucket: "0.9"}, ring)
	line := strings.TrimSpace(buf.String())
	if strings.Contains(line, "api_key") || !strings.Contains(line, `"source":"preflight"`) {
		t.Fatalf("advisory metric = %q", line)
	}
	var m metric
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatal(err)
	}
	if m.Route != "preflight" || m.Source != "preflight" || m.Decision != "allow" || m.Label != "allow" || !m.Covered || m.ConfBucket != "0.9" {
		t.Fatalf("advisory metric fields = %+v", m)
	}
	if ring.counts["so-pending|ok"] != 1 {
		t.Fatalf("ring counts = %v", ring.counts)
	}
}

func checkGEDashboard(t *testing.T) {
	audCEnv(t)
	h := NewDashboardHandler()
	r := httptest.NewRequest(http.MethodPost, "/api/health", nil)
	r.Host = "127.0.0.1:8080"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("POST /api/health status = %d, want 400", w.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["error"] != "method not allowed" || body["ok"] != false {
		t.Fatalf("POST /api/health body = %v", body)
	}
	r = httptest.NewRequest(http.MethodGet, "/api/unknown-route", nil)
	r.Host = "127.0.0.1:8080"
	r.Header.Set("Accept", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusNotFound || strings.TrimSpace(w.Body.String()) != `{"error":"not found","ok":false}` {
		t.Fatalf("unknown JSON = %d %q", w.Code, w.Body.String())
	}
	r = httptest.NewRequest(http.MethodGet, "/api/unknown-route", nil)
	r.Host = "127.0.0.1:8080"
	r.Header.Set("Accept", "text/html")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), `<title>NOT FOUND</title>`) || !strings.Contains(w.Body.String(), `<h1 class="panel-title">NOT FOUND</h1>`) {
		t.Fatalf("unknown HTML = %d %q", w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		host, origin string
		wantHost     bool
		wantSame     bool
	}{
		{"127.0.0.1:8080", "http://127.0.0.1:8080", true, true},
		{"localhost:8080", "http://evil.example", true, false},
		{"evil.example:8080", "http://evil.example:8080", false, true},
		{"127.0.0.1:8080", "http://127.0.0.1:9090", true, false},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Host = tc.host
		r.Header.Set("Origin", tc.origin)
		if got := loopbackHost(r); got != tc.wantHost {
			t.Fatalf("loopbackHost(%q) = %v, want %v", tc.host, got, tc.wantHost)
		}
		if got := sameOrigin(r); got != tc.wantSame {
			t.Fatalf("sameOrigin(%q) = %v, want %v", tc.origin, got, tc.wantSame)
		}
	}
	r = httptest.NewRequest(http.MethodGet, "/api/health", nil)
	r.Host = "127.0.0.1:8080"
	r.Header.Set("Origin", "http://evil.example")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "origin not allowed") {
		t.Fatalf("cross-origin health = %d %q", w.Code, w.Body.String())
	}
	r = httptest.NewRequest(http.MethodGet, "/api/health", nil)
	r.Host = "127.0.0.1:8080"
	r.Header.Set("Origin", "http://127.0.0.1:8080")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("same-origin health = %d %q", w.Code, w.Body.String())
	}
}

func checkGEUI(t *testing.T) {
	audCEnv(t)
	steps := uiSteps([]stateStep{{Provider: "openai"}, {Provider: "anthropic", Model: "claude"}})
	if len(steps) != 2 || steps[0].Number != 1 || steps[0].Label != "openai" || !steps[0].First || steps[0].Last {
		t.Fatalf("first step = %+v", steps[0])
	}
	if steps[1].Index != 1 || steps[1].Number != 2 || steps[1].Label != "anthropic/claude" || steps[1].First || !steps[1].Last {
		t.Fatalf("second step = %+v", steps[1])
	}
	if got := uiSteps(nil); got == nil || len(got) != 0 {
		t.Fatalf("empty steps = %#v", got)
	}
	for _, tc := range []struct {
		query string
		want  int
	}{
		{"", 6000}, {"?ms=0", 1000}, {"?ms=99999", 30000}, {"?ms=abc", 6000}, {"?ms=2000", 2000},
	} {
		if got := uiMsgMs(httptest.NewRequest(http.MethodGet, "/"+tc.query, nil)); got != tc.want {
			t.Fatalf("uiMsgMs(%q) = %d, want %d", tc.query, got, tc.want)
		}
	}
	page := uiPage{Title: "Providers / Combo", Msg: "KEY ADDED", SheetMode: true, MsgOK: true,
		RefreshParent: true, BuildTarget: "darwin/arm64", SOMode: "choice"}
	w := httptest.NewRecorder()
	renderPage(w, page)
	body := w.Body.String()
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("renderPage status/type = %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if w.Header().Get("X-Frame-Options") != "SAMEORIGIN" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'self'") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("renderPage headers = %v", w.Header())
	}
	if !strings.Contains(body, `walsy-refresh|KEY\u002bADDED`) {
		t.Fatalf("renderPage missing refresh bridge: %q", body[:min(len(body), 1200)])
	}
	if !strings.Contains(body, `<span class="toast-text">KEY ADDED</span>`) || !strings.Contains(body, `<body class="sheet-document">`) {
		t.Fatalf("renderPage missing toast or sheet body")
	}
	w = httptest.NewRecorder()
	renderPage(w, uiPage{Title: "Providers / Combo", Msg: "INVALID FORM", SheetMode: true})
	if strings.Contains(w.Body.String(), "walsy-refresh|") {
		t.Fatal("refusal toast must not refresh the parent")
	}
}

func checkGEBuildVersion(t *testing.T) {
	audCEnv(t)
	if goos, goarch, err := resolveBuildTarget(" NATIVE "); err != nil || goos != runtime.GOOS || goarch != runtime.GOARCH {
		t.Fatalf("native target = %q/%q %v", goos, goarch, err)
	}
	if goos, goarch, err := resolveBuildTarget("linux/arm64"); err != nil || goos != "linux" || goarch != "arm64" {
		t.Fatalf("linux/arm64 = %q/%q %v", goos, goarch, err)
	}
	if _, _, err := resolveBuildTarget("plan9/mips"); err != errUnknownBuildTarget {
		t.Fatalf("unknown target = %v", err)
	}
	if err := saveBuildTarget("plan9/mips"); err != errUnknownBuildTarget {
		t.Fatalf("save invalid target = %v", err)
	}
	if err := saveBuildTarget("linux/arm64"); err != nil {
		t.Fatal(err)
	}
	if got := loadBuildTarget(); got != "linux/arm64" {
		t.Fatalf("loadBuildTarget = %q", got)
	}
	if goos, goarch := effectiveBuildTarget(); goos != "linux" || goarch != "arm64" {
		t.Fatalf("effectiveBuildTarget = %q/%q", goos, goarch)
	}
	if err := saveInstalledBuildVersion("v1.2.3"); err != nil {
		t.Fatal(err)
	}
	if got := installedBuildVersion(); got != "v1.2.3" {
		t.Fatalf("installedBuildVersion = %q", got)
	}
	versionPath := filepath.Join(t.TempDir(), "build-version.txt")
	if err := writeVersionAtomic(versionPath, "linux/arm64"); err != nil {
		t.Fatal(err)
	}
	versionData, err := os.ReadFile(versionPath)
	if err != nil || string(versionData) != "linux/arm64\n" {
		t.Fatalf("writeVersionAtomic = %q %v", versionData, err)
	}
	long := strings.Repeat("x", maxBuildTail+100)
	tail := buildOutputTail([]byte(long))
	if len(tail) != maxBuildTail || tail != long[100:] {
		t.Fatalf("buildOutputTail length = %d", len(tail))
	}
	w := httptest.NewRecorder()
	renderBuildResult(w, `<script>alert(1)</script>`)
	if !strings.Contains(w.Body.String(), "&lt;script&gt;") || strings.Contains(w.Body.String(), "<script>alert(1)") {
		t.Fatal("build status must be HTML-escaped")
	}
}

func checkGEVerify(t *testing.T) {
	if got := normalizeFailure("  ERROR\t at 12:34:56 from pid=42 in 3s\n"); got != "error at <time> from pid <n> in <dur>" {
		t.Fatalf("normalizeFailure = %q", got)
	}
	if got := normalizeFailure("  error loading shared libraries: libx.so"); got != "error loading shared libraries: libx.so" {
		t.Fatalf("normalizeFailure loader = %q", got)
	}
	a := "FAIL TestX\n/tmp/work-1234/x_test.go:12: got 1\ngoroutine 7 [running]"
	b := "FAIL TestX\n/tmp/work-9999/x_test.go:12: got 1\ngoroutine 42 [running]"
	if failureSignature(a) != failureSignature(b) {
		t.Fatalf("signatures differ: %q vs %q", failureSignature(a), failureSignature(b))
	}
	if classifyFailure("go: no required module provides package example.com/x") != "compile" {
		t.Fatal("dependency failure misclassified")
	}
	if classifyFailure("permission denied") != "env" {
		t.Fatal("environment failure misclassified")
	}
	if classifyFailure("--- FAIL: TestX") != "test" {
		t.Fatal("test failure misclassified")
	}
}

func checkGEAttempts(t *testing.T) {
	g := &attemptGuard{}
	if blocked, steer := g.fail("  "); blocked || steer != "" {
		t.Fatalf("blank failure = %v %q", blocked, steer)
	}
	if got := g.attempts("  "); got != 0 {
		t.Fatalf("blank failure attempts = %d", got)
	}
	sig := "TestX: got 1"
	for i := 0; i < 2; i++ {
		if blocked, _ := g.fail(sig); blocked {
			t.Fatalf("attempt %d blocked early", i+1)
		}
	}
	want := "revert: 3 fix attempts failed on the same failure (TestX: got 1); restore the last known-good state and change approach, do not resend the same patch."
	if blocked, steer := g.fail(sig); !blocked || steer != want {
		t.Fatalf("third failure = %v %q, want true %q", blocked, steer, want)
	}
	if got := g.attempts(sig); got != 0 {
		t.Fatalf("attempts after revert = %d, want 0", got)
	}
	if blocked, _ := g.fail(sig); blocked || g.attempts(sig) != 1 {
		t.Fatalf("fourth failure = %v %d, want false 1", blocked, g.attempts(sig))
	}
	g.ok(sig)
	if got := g.attempts(sig); got != 0 {
		t.Fatalf("attempts after ok = %d, want 0", got)
	}
	if got := shortSignature(strings.Repeat("q", 30)); got != strings.Repeat("q", 16) {
		t.Fatalf("shortSignature = %q", got)
	}
}

func geArgs(kv ...string) json.RawMessage {
	m := make(map[string]string, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	b, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return b
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
