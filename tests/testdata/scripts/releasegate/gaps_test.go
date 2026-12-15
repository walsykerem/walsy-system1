package main

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// decodeResponse rejects unknown fields; only the happy path was covered.
func TestGapScriptDecodeResponseUnknownFields(t *testing.T) {
	cases := []struct {
		name, raw, wantErr string
	}{
		{"unknown top field", `{"model":"clef","surprise":1}`, "surprise"},
		{"unknown nested field", `{"answers":{"final":{"choice":"complete","surprise":1}}}`, "surprise"},
		{"truncated json", `{"answers":{"final":`, "EOF"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeResponse(strings.NewReader(tc.raw))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("decodeResponse error = %v, want %q", err, tc.wantErr)
			}
		})
	}
	out, err := decodeResponse(strings.NewReader(`{}`))
	if err != nil || len(out.Answers) != 0 {
		t.Fatalf("empty object = %+v, %v", out, err)
	}
}

// findRoot picks the nearest release.tag and fails closed when none exists.
func TestGapScriptFindRootNearestTag(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "release.tag"), []byte("0.1.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	got, err := findRoot()
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	gotEval, err := filepath.EvalSymlinks(got)
	if err != nil || gotEval != want {
		t.Fatalf("findRoot = %q (%q), want %q: %v", got, gotEval, want, err)
	}
	nested := filepath.Join(root, "a")
	if err := os.WriteFile(filepath.Join(nested, "release.tag"), []byte("2.0.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = findRoot()
	if err != nil {
		t.Fatal(err)
	}
	want, err = filepath.EvalSymlinks(nested)
	if err != nil {
		t.Fatal(err)
	}
	gotEval, err = filepath.EvalSymlinks(got)
	if err != nil || gotEval != want {
		t.Fatalf("nearest findRoot = %q (%q), want %q: %v", got, gotEval, want, err)
	}
	t.Chdir(t.TempDir())
	if _, err := findRoot(); err == nil {
		t.Fatal("findRoot with no release.tag did not fail")
	}
}

// run() had no test at all: it must build the documented request from a local
// throwaway tree and accept a loopback verdict.
func gapReleaseSetup(t *testing.T, version, changelog, approval string) {
	t.Helper()
	root := t.TempDir()
	writeEvidence(t, root)
	if err := os.WriteFile(filepath.Join(root, "release.tag"), []byte(version+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "CHANGELOG.md"), []byte(changelog), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	home := t.TempDir()
	dir := filepath.Join(home, ".walsy-system1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Bind the approval to this fixture's tag and the manifest writeEvidence pins.
	cfg := "m1_approval_owner=" + approval + "\nm1_approval_tag=" + version + "\nm1_approval_digest=" + fixtureDigest + "\n"
	if err := os.WriteFile(filepath.Join(dir, "config.txt"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
}

func TestGapScriptRunBuildsRequestAndAcceptsVerdict(t *testing.T) {
	gapReleaseSetup(t, "9.9.9", "# 9.9.9\nlocal checks\n", "gap-approver")
	t.Setenv("RELEASE_APPROVAL", "gap-approver")
	t.Setenv("EVREN_API_KEY", "gap-dummy-key")
	var got struct {
		method, key, ctype string
		body               map[string]any
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method = r.Method
		got.key = r.Header.Get("x-api-key")
		got.ctype = r.Header.Get("content-type")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got.body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"clef","routed_model":"Cloudflare/clef","answers":{"final":{"type":"choice","choice":"complete","confidence":0.9}}}`)
	}))
	defer srv.Close()
	t.Setenv("WALSY_SO_ENDPOINT", srv.URL)

	if err := run(0.8); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got.method != http.MethodPost || got.key != "" || !strings.Contains(got.ctype, "application/json") {
		t.Fatalf("request = %s, key %q, ctype %q", got.method, got.key, got.ctype)
	}
	if got.body["model"] != "clef" {
		t.Fatalf("model = %v", got.body["model"])
	}
	state, _ := got.body["state"].(string)
	for _, want := range []string{"9.9.9", "NOT a release decision", "PENDING"} {
		if !strings.Contains(state, want) {
			t.Fatalf("state %q omits %q", state, want)
		}
	}
	q, ok := got.body["questions"].(map[string]any)
	if !ok {
		t.Fatalf("questions = %v", got.body["questions"])
	}
	final, ok := q["final"].(map[string]any)
	if !ok || final["type"] != "choice" {
		t.Fatalf("final question = %v", q["final"])
	}
	crit, ok := final["criteria"].(map[string]any)
	if !ok {
		t.Fatalf("criteria = %v", final["criteria"])
	}
	for _, label := range []string{"complete", "incomplete", "hold"} {
		if _, ok := crit[label]; !ok {
			t.Fatalf("criteria missing %q: %v", label, crit)
		}
	}
}

// Every precondition and rejection in run() must fail before a verdict is
// accepted, including the exact confidence boundary.
func TestGapScriptRunRejections(t *testing.T) {
	good := `{"model":"clef","answers":{"final":{"type":"choice","choice":"complete","confidence":0.9}}}`
	cases := []struct {
		name, changelog, approval, key, reply string
		status                                int
		thr                                   float64
		wantErr                               string
	}{
		{"tag absent from changelog", "# 2.0.0", "a", "k", good, 200, 0.8, "absent from CHANGELOG"},
		{"tag only in changelog body", "# Changelog\n\n0.1.0 mentioned in prose\n", "a", "k", good, 200, 0.8, "absent from CHANGELOG"},
		{"no approver", "## 0.1.0", "", "k", good, 200, 0.8, "approval requires both"},
		{"keyless override accepted", "## 0.1.0", "a", "", good, 200, 0.8, ""},
		{"http error", "## 0.1.0", "a", "k", "", 503, 0.8, "System One status 503"},
		{"no final answer", "## 0.1.0", "a", "k", `{"answers":{}}`, 200, 0.8, "no final answer"},
		{"bad label", "## 0.1.0", "a", "k", `{"model":"clef","answers":{"final":{"type":"choice","choice":"hold","confidence":0.99}}}`, 200, 0.8, "not complete"},
		{"low confidence", "## 0.1.0", "a", "k", `{"model":"clef","answers":{"final":{"type":"choice","choice":"complete","confidence":0.5}}}`, 200, 0.8, "not complete"},
		{"boundary passes", "## 0.1.0", "a", "k", `{"model":"clef","answers":{"final":{"type":"choice","choice":"complete","confidence":0.8}}}`, 200, 0.8, ""},
		// A threshold below the range would accept 0.0-confidence as complete.
		{"threshold below zero", "## 0.1.0", "a", "k", good, 200, -1, "threshold"},
		{"threshold above one", "## 0.1.0", "a", "k", good, 200, 1.5, "threshold"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gapReleaseSetup(t, "0.1.0", tc.changelog, tc.approval)
			t.Setenv("RELEASE_APPROVAL", tc.approval)
			t.Setenv("EVREN_API_KEY", tc.key)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.reply)
			}))
			defer srv.Close()
			t.Setenv("WALSY_SO_ENDPOINT", srv.URL)
			err := run(tc.thr)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("run: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("run error = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

// Only the compiled default endpoint receives the key. The override is a
// keyless mock path used by the gap tests, never a credential destination.
func TestGapScriptRunKeysOnlyDefaultEndpoint(t *testing.T) {
	gapReleaseSetup(t, "9.9.9", "# 9.9.9\nlocal checks\n", "gap-approver")
	t.Setenv("RELEASE_APPROVAL", "gap-approver")
	t.Setenv("EVREN_API_KEY", "gap-dummy-key")
	t.Setenv("WALSY_SO_ENDPOINT", "")
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	var gotKey, gotURL string
	http.DefaultTransport = gapRoundTrip(func(r *http.Request) (*http.Response, error) {
		gotKey = r.Header.Get("x-api-key")
		gotURL = r.URL.String()
		return &http.Response{
			StatusCode: 200,
			Body:       io.NopCloser(strings.NewReader(`{"model":"clef","answers":{"final":{"type":"choice","choice":"complete","confidence":0.9}}}`)),
			Header:     make(http.Header),
		}, nil
	})
	if err := run(0.8); err != nil {
		t.Fatal(err)
	}
	if gotURL != defaultEndpoint {
		t.Fatalf("url = %q, want %q", gotURL, defaultEndpoint)
	}
	if gotKey != "gap-dummy-key" {
		t.Fatalf("default endpoint key = %q", gotKey)
	}
}

func TestGapScriptRunRejectsUnsafeEndpoint(t *testing.T) {
	gapReleaseSetup(t, "9.9.9", "# 9.9.9\nlocal checks\n", "gap-approver")
	t.Setenv("RELEASE_APPROVAL", "gap-approver")
	t.Setenv("EVREN_API_KEY", "gap-dummy-key")
	t.Setenv("WALSY_SO_ENDPOINT", "http://evil.example/v1/systemone")
	called := false
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	http.DefaultTransport = gapRoundTrip(func(*http.Request) (*http.Response, error) {
		called = true
		return nil, io.EOF
	})
	err := run(0.8)
	if err == nil || !strings.Contains(err.Error(), "refuse SO endpoint") {
		t.Fatalf("run error = %v, want refusal", err)
	}
	if called {
		t.Fatal("request was sent to the unsafe endpoint")
	}
}

func TestGapScriptRunRejectsRemoteKeylessEndpoint(t *testing.T) {
	gapReleaseSetup(t, "9.9.9", "# 9.9.9\nlocal checks\n", "gap-approver")
	t.Setenv("RELEASE_APPROVAL", "gap-approver")
	t.Setenv("EVREN_API_KEY", "gap-dummy-key")
	t.Setenv("WALSY_SO_ENDPOINT", "https://mock.example/v1/systemone")
	called := false
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	http.DefaultTransport = gapTransport(func(*http.Request) (*http.Response, error) {
		called = true
		return nil, io.EOF
	})
	err := run(0.8)
	if err == nil || !strings.Contains(err.Error(), "keyless override must be loopback") {
		t.Fatalf("run error = %v, want loopback refusal", err)
	}
	if called {
		t.Fatal("request was sent to a keyless remote endpoint")
	}
}

// SO-derived strings can re-enter an error after the body is parsed; redaction
// must cover them before the release gate prints its failure.
func TestGapReleaseRedactsSOErrors(t *testing.T) {
	const sentinel = "release-sentinel-key-do-not-echo"
	t.Setenv("EVREN_API_KEY", sentinel)
	err := checkModel(soResponse{Model: sentinel, RoutedModel: "clef"})
	if err == nil || !strings.Contains(err.Error(), "not clef") {
		t.Fatalf("checkModel error = %v", err)
	}
	if strings.Contains(err.Error(), sentinel) || !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("checkModel error did not redact the key: %v", err)
	}
	_, derr := decodeResponse(strings.NewReader(`{"model":"clef","` + sentinel + `":1,"answers":{}}`))
	if derr == nil {
		t.Fatal("decodeResponse accepted an unknown key")
	}
	got := redactKey(derr.Error())
	if strings.Contains(got, sentinel) || !strings.Contains(got, "[REDACTED]") {
		t.Fatalf("decode error did not redact the key: %v", derr)
	}
}

func TestGapRedactKeyCoversConfigKey(t *testing.T) {
	const sentinel = "release-config-key-do-not-echo"
	t.Setenv("EVREN_API_KEY", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".walsy-system1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.txt"), []byte("evren_api_key="+sentinel+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := redactKey("echo " + sentinel + " done")
	if strings.Contains(got, sentinel) || !strings.Contains(got, "[REDACTED]") {
		t.Fatalf("redactKey = %q", got)
	}
}

type gapTransport func(*http.Request) (*http.Response, error)

func (f gapTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func gapRoundTrip(f func(*http.Request) (*http.Response, error)) http.RoundTripper {
	return gapTransport(f)
}

// testShape wants the exact test's PASS line; a test whose name merely starts
// with the wanted one must not satisfy it.
func TestTestShapeRequiresExactPassName(t *testing.T) {
	prefixed := "=== RUN   TestEveryDecisionPointSteers\n--- PASS: TestEveryDecisionPointSteersV2 (0.00s)\nok  \twalsy-system1/internal/app\t0.5s\n"
	if err := testShape("evidence.txt", prefixed, "TestEveryDecisionPointSteers"); err == nil {
		t.Fatal("prefixed test name satisfied the PASS line")
	}
	exact := "=== RUN   TestEveryDecisionPointSteers\n--- PASS: TestEveryDecisionPointSteers (0.00s)\nok  \twalsy-system1/internal/app\t0.5s\n"
	if err := testShape("evidence.txt", exact, "TestEveryDecisionPointSteers"); err != nil {
		t.Fatalf("exact PASS line rejected: %v", err)
	}
}

// A key that comes back escaped (quoted or JSON-encoded) is redacted too, so a
// round-tripped credential does not survive in a gate error.
func TestGapRedactKeyCoversEscapedForms(t *testing.T) {
	const sentinel = `rel"ease\key-do-not-echo`
	t.Setenv("EVREN_API_KEY", sentinel)
	for _, in := range []string{sentinel, strconv.Quote(sentinel), strings.ReplaceAll(strconv.Quote(sentinel), `\"`, `"`)} {
		got := redactKey("echo " + in + " done")
		if strings.Contains(got, sentinel) || strings.Contains(got, strings.ReplaceAll(strconv.Quote(sentinel), `"`, "")) {
			t.Fatalf("escaped key survived redaction: %q", got)
		}
	}
}

// A key echoed back base64/base64url-encoded must not survive either, since
// escaped-JSON echoes were only one of the wire forms seen from a mock SO.
func TestGapRedactKeyCoversBase64Forms(t *testing.T) {
	const sentinel = "release-base64-key-do-not-echo"
	t.Setenv("EVREN_API_KEY", sentinel)
	forms := []string{
		base64.StdEncoding.EncodeToString([]byte(sentinel)),
		base64.RawStdEncoding.EncodeToString([]byte(sentinel)),
		base64.URLEncoding.EncodeToString([]byte(sentinel)),
		base64.RawURLEncoding.EncodeToString([]byte(sentinel)),
	}
	for _, in := range forms {
		got := redactKey("echo " + in + " done")
		if strings.Contains(got, in) {
			t.Fatalf("base64 key form survived redaction: %q", got)
		}
		if !strings.Contains(got, "[REDACTED]") {
			t.Fatalf("base64 key form lacked redaction marker: %q", got)
		}
	}
}

func TestFix14FinalgateConfidenceAboveOneRejected(t *testing.T) {
	root := t.TempDir()
	writeEvidence(t, root)
	path := filepath.Join(root, filepath.FromSlash(evidenceFiles[0]))
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Replace(string(raw), "K1   done    0.9000", "K1   done    1.0001", 1)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("checkEvidence(out-of-range score) = %v, want outside", err)
	}
}

func TestFix14FreshEvidenceMalformedManifestFails(t *testing.T) {
	root := t.TempDir()
	writeEvidence(t, root)
	manifest := filepath.Join(root, "walsy-system1.digest.json")
	if err := os.WriteFile(manifest, []byte(`{"target":{"file_sha256":"nothex"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkEvidence(root); err == nil || !strings.Contains(err.Error(), "cannot read manifest") {
		t.Fatalf("checkEvidence(malformed manifest) = %v, want cannot read manifest", err)
	}
}
