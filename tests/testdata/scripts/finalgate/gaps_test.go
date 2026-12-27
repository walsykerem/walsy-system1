package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type gapRoundTrip func(*http.Request) (*http.Response, error)

func (f gapRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// ask's wire format and failure branches were untested: the endpoint is baked
// into the command, so intercept DefaultTransport with a loopback-free stub.
func TestGapScriptAskParsesVerdictAndHeaders(t *testing.T) {
	t.Setenv("EVREN_API_KEY", "gap-dummy-key")
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()

	type captured struct {
		method, url, key, ctype string
		body                    map[string]any
	}
	cases := []struct {
		name, reply, wantErr, want string
		status                     int
		conf                       float64
		readErr                    bool
	}{
		{"done", `{"model":"clef","answers":{"claim":{"type":"choice","choice":"done","confidence":0.93}}}`, "", "done", 200, 0.93, false},
		{"missing label is returned", `{"model":"clef","answers":{"claim":{"type":"choice","choice":"missing","confidence":0.4}}}`, "", "missing", 200, 0.4, false},
		{"http error", `boom`, "http 503", "", 503, 0, false},
		{"malformed json", `{not json`, "invalid character", "", 200, 0, false},
		{"no answer", `{"model":"clef","answers":{}}`, "no label", "", 200, 0, false},
		{"empty choice", `{"model":"clef","answers":{"claim":{"type":"choice","choice":"","confidence":0.9}}}`, "no label", "", 200, 0, false},
		// A body that ends in a read error must not pass as a shorter reply.
		{"read error after body", `{"model":"clef","answers":{"claim":{"type":"choice","choice":"done","confidence":0.93}}}`, "unexpected EOF", "", 200, 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got captured
			http.DefaultTransport = gapRoundTrip(func(r *http.Request) (*http.Response, error) {
				got.method = r.Method
				got.url = r.URL.String()
				got.key = r.Header.Get("x-api-key")
				got.ctype = r.Header.Get("Content-Type")
				b, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(b, &got.body)
				body := io.Reader(strings.NewReader(tc.reply))
				if tc.readErr {
					body = io.MultiReader(strings.NewReader(tc.reply), gapFailReader{})
				}
				return &http.Response{
					StatusCode: tc.status,
					Body:       io.NopCloser(body),
					Header:     make(http.Header),
				}, nil
			})
			choice, conf, err := ask(claim{"KX", "claim text"})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ask error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if choice != tc.want || conf != tc.conf {
				t.Fatalf("ask = (%q, %v), want (%q, %v)", choice, conf, tc.want, tc.conf)
			}
			if got.method != http.MethodPost || got.url != "https://evren-llmapi.ssyz.org.tr/v1/systemone" {
				t.Fatalf("request = %s %s", got.method, got.url)
			}
			if got.key != "gap-dummy-key" || !strings.Contains(got.ctype, "application/json") {
				t.Fatalf("headers = key %q ctype %q", got.key, got.ctype)
			}
			if got.body["model"] != "clef" || got.body["state"] != "KX: claim text" {
				t.Fatalf("body = %v", got.body)
			}
			q, ok := got.body["questions"].(map[string]any)
			if !ok {
				t.Fatalf("questions = %v", got.body["questions"])
			}
			cq, ok := q["claim"].(map[string]any)
			if !ok || cq["type"] != "choice" {
				t.Fatalf("claim question = %v", q["claim"])
			}
			crit, ok := cq["criteria"].(map[string]any)
			if !ok {
				t.Fatalf("criteria = %v", cq["criteria"])
			}
			for _, label := range []string{"done", "missing"} {
				if _, ok := crit[label]; !ok {
					t.Fatalf("criteria missing %q: %v", label, crit)
				}
			}
		})
	}
}

// gapFailReader errors on its first Read, after the valid bytes before it.
type gapFailReader struct{}

func (gapFailReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

// key() has two sources; neither was pinned, and a stray real key would make
// the ask test depend on the developer's HOME.
func TestGapScriptKeyEnvAndFileFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("EVREN_API_KEY", "")
	if got := key(); got != "" {
		t.Fatalf("key with no env and no file = %q, want empty", got)
	}
	dir := filepath.Join(home, ".walsy-system1", "keys")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "f0c1452bcf623bb1")
	if err := os.WriteFile(path, []byte("file-key\nsecond line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := key(); got != "file-key" {
		t.Fatalf("key from file = %q, want file-key", got)
	}
	t.Setenv("EVREN_API_KEY", "env-key")
	if got := key(); got != "env-key" {
		t.Fatalf("key from env = %q, want env-key", got)
	}
}

// A planted symlink or a loose-mode file must never become the x-api-key the
// script sends to the endpoint.
func TestGapScriptKeyRejectsUnsafeFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("EVREN_API_KEY", "")
	dir := filepath.Join(home, ".walsy-system1", "keys")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "f0c1452bcf623bb1")
	if err := os.WriteFile(path, []byte("loose-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := key(); got != "" {
		t.Errorf("key from 0644 file = %q, want empty", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", path); err != nil {
		t.Fatal(err)
	}
	if got := key(); got != "" {
		t.Errorf("key from symlink = %q, want empty", got)
	}
}

// splitCite's ignored Atoi errors and range shape had no direct coverage.
func TestGapScriptSplitCite(t *testing.T) {
	cases := []struct {
		tok      string
		path     string
		from, to int
	}{
		{"a.go", "a.go", 0, 0},
		{"dir/a.go:7", "dir/a.go", 7, 0},
		{"dir/a.go:7-9", "dir/a.go", 7, 9},
		{"a.go:x", "a.go", 0, 0},
		{"a.go:7-x", "a.go", 7, 0},
		{"a.go:2-1", "a.go", 2, 1},
	}
	for _, tc := range cases {
		path, from, to := splitCite(tc.tok)
		if path != tc.path || from != tc.from || to != tc.to {
			t.Errorf("splitCite(%q) = (%q, %d, %d), want (%q, %d, %d)", tc.tok, path, from, to, tc.path, tc.from, tc.to)
		}
	}
}

// citations must skip runtime paths, dedupe, and only count a bare filename
// when that file exists.
func TestGapScriptCitationsFiltersAndDedupes(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "present.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	got := citations("see present.go:3-7, again present.go:3-7, /tmp/abs.go:2, absent.go, present.go")
	want := []citation{{path: "present.go", from: 3, to: 7}, {path: "present.go"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("citations = %v, want %v", got, want)
	}
}

// excerpt's window clamp and 40-line inline cap were untested.
func TestGapScriptExcerptWindowAndLimit(t *testing.T) {
	dir := t.TempDir()
	lines := make([]string, 100)
	for i := range lines {
		lines[i] = fmt.Sprintf("L%03d", i+1)
	}
	if err := os.WriteFile(filepath.Join(dir, "lines.txt"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "one.txt"), []byte("only\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	cases := []struct {
		name, header, present, absent string
		from, to                      int
	}{
		{"leading clamp", "--- lines.txt:1-4 ---", "L001", "L005", 0, 0},
		{"middle window", "--- lines.txt:47-53 ---", "L050", "L046", 50, 50},
		{"wide range capped", "--- lines.txt:1-40 ---", "L040", "L041", 1, 60},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ex, err := excerpt(citation{"lines.txt", tc.from, tc.to})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(ex, tc.header+"\n") {
				t.Fatalf("header = %q, want %q", ex, tc.header)
			}
			if !strings.Contains(ex, tc.present) || strings.Contains(ex, tc.absent) {
				t.Fatalf("window wrong:\n%s", ex)
			}
		})
	}
	ex, err := excerpt(citation{"one.txt", 1, 1})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ex, "--- one.txt:1 ---\n") || !strings.Contains(ex, "only") {
		t.Fatalf("single line excerpt = %q", ex)
	}
	if _, err := excerpt(citation{"lines.txt", 2, 101}); err == nil {
		t.Fatal("out-of-range citation did not fail")
	}
}

// An operator override exists for loopback mock runs only. It must not receive
// the key, and a keyless remote endpoint is refused because it could forge a
// final-gate verdict.
func TestGapScriptAskDoesNotKeyOverride(t *testing.T) {
	t.Setenv("EVREN_API_KEY", "gap-dummy-key")
	t.Setenv("WALSY_SO_ENDPOINT", "http://127.0.0.1:8790/v1/systemone")
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	var gotKey, gotURL string
	http.DefaultTransport = gapRoundTrip(func(r *http.Request) (*http.Response, error) {
		gotKey = r.Header.Get("x-api-key")
		gotURL = r.URL.String()
		return &http.Response{
			StatusCode: 200,
			Body:       io.NopCloser(strings.NewReader(`{"model":"clef","answers":{"claim":{"type":"choice","choice":"done","confidence":0.9}}}`)),
			Header:     make(http.Header),
		}, nil
	})
	if _, _, err := ask(claim{"KX", "claim text"}); err != nil {
		t.Fatal(err)
	}
	if gotURL != "http://127.0.0.1:8790/v1/systemone" {
		t.Fatalf("url = %q", gotURL)
	}
	if gotKey != "" {
		t.Fatalf("key leaked to override: %q", gotKey)
	}
}

func TestGapScriptAskRejectsRemoteKeylessEndpoint(t *testing.T) {
	t.Setenv("EVREN_API_KEY", "gap-dummy-key")
	t.Setenv("WALSY_SO_ENDPOINT", "https://mock.example/v1/systemone")
	called := false
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	http.DefaultTransport = gapRoundTrip(func(*http.Request) (*http.Response, error) {
		called = true
		return nil, io.EOF
	})
	_, _, err := ask(claim{"KX", "claim text"})
	if err == nil || !strings.Contains(err.Error(), "keyless override must be loopback") {
		t.Fatalf("err = %v, want loopback refusal", err)
	}
	if called {
		t.Fatal("request was sent to a keyless remote endpoint")
	}
}

func TestGapScriptAskRejectsUnsafeEndpoint(t *testing.T) {
	t.Setenv("EVREN_API_KEY", "")
	t.Setenv("WALSY_SO_ENDPOINT", "http://evil.example/v1/systemone")
	called := false
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	http.DefaultTransport = gapRoundTrip(func(*http.Request) (*http.Response, error) {
		called = true
		return nil, io.EOF
	})
	_, _, err := ask(claim{"KX", "claim text"})
	if err == nil || !strings.Contains(err.Error(), "refuse SO endpoint") {
		t.Fatalf("err = %v, want refusal", err)
	}
	if called {
		t.Fatal("request was sent to the unsafe endpoint")
	}
}

// A trusted endpoint echoing the header must not persist the live credential
// in an error that finalgate prints into its transcript.
func TestGapScriptAskRedactsKeyFromBodyErrors(t *testing.T) {
	const sentinel = "SENTINEL-KEY-DO-NOT-ECHO"
	t.Setenv("EVREN_API_KEY", sentinel)
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	cases := []struct {
		name   string
		status int
		reply  string
		want   string
	}{
		{"http error", 503, `x-api-key: ` + sentinel, "http 503"},
		{"no label", 200, `{"model":"clef","prompt_cache_key":"` + sentinel + `","answers":{}}`, "no label"},
		{"invalid confidence", 200, `{"model":"clef","prompt_cache_key":"` + sentinel + `","answers":{"claim":{"type":"choice","choice":"done","confidence":2}}}`, "invalid confidence"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			http.DefaultTransport = gapRoundTrip(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: tc.status,
					Body:       io.NopCloser(strings.NewReader(tc.reply)),
					Header:     make(http.Header),
				}, nil
			})
			_, _, err := ask(claim{"KX", "claim text"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ask error = %v, want %q", err, tc.want)
			}
			if strings.Contains(err.Error(), sentinel) {
				t.Fatalf("ask error echoed the key: %v", err)
			}
			if !strings.Contains(err.Error(), "[REDACTED]") {
				t.Fatalf("ask error did not redact the key: %v", err)
			}
		})
	}
}

// A trusted endpoint that echoes x-api-key must not turn the live credential
// into a gate error (and then into FINALGATE-CURRENT.txt).
func TestGapScriptAskRedactsEchoedKey(t *testing.T) {
	const sentinel = "gap-sentinel-key-do-not-echo"
	t.Setenv("EVREN_API_KEY", sentinel)
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	cases := []struct {
		name, reply, wantErr string
		status               int
	}{
		{"http error", "x-api-key: " + sentinel, "http 503", 503},
		{"no label", `{"model":"clef","prompt_cache_key":"` + sentinel + `","answers":{}}`, "no label", 200},
		{"bad confidence", `{"model":"clef","prompt_cache_key":"` + sentinel + `","answers":{"claim":{"type":"choice","choice":"done","confidence":2}}}`, "invalid confidence", 200},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			http.DefaultTransport = gapRoundTrip(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.reply)), Header: make(http.Header)}, nil
			})
			_, _, err := ask(claim{"KX", "claim text"})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			if strings.Contains(err.Error(), sentinel) {
				t.Fatalf("error echoed key: %v", err)
			}
			if !strings.Contains(err.Error(), "[REDACTED]") {
				t.Fatalf("error lacked redaction marker: %v", err)
			}
		})
	}
}

// A key supplied through the operator config file reaches redactKey without
// EVREN_API_KEY; the transcript sink must still redact it.
func TestGapFinalgateRedactsConfigKey(t *testing.T) {
	const sentinel = "finalgate-config-key-do-not-echo"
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

// Errors that re-enter after the response body was redacted must still be safe
// at the transcript sink: an unknown key or a model echo can carry the secret.
func TestGapFinalgateMainRedactsSOErrorsAtSink(t *testing.T) {
	t.Chdir("../..")
	const sentinel = "sink-sentinel-key-do-not-echo"
	t.Setenv("EVREN_API_KEY", sentinel)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"model":"clef","%s":1,"answers":{}}`, sentinel)
	}))
	defer srv.Close()
	t.Setenv("WALSY_SO_ENDPOINT", srv.URL)
	out := gapMainStdout(t, func() { finalgateMain(0.8) })
	if strings.Contains(out, sentinel) {
		t.Fatalf("finalgate transcript echoed the key:\n%s", out)
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("finalgate transcript lacked redaction marker:\n%s", out)
	}
}

// Base64/base64url key echoes must be redacted too: a mock SO can round-trip
// the credential in any of these wire forms.
func TestGapFinalgateRedactsBase64Forms(t *testing.T) {
	const sentinel = "finalgate-base64-key-do-not-echo"
	t.Setenv("EVREN_API_KEY", sentinel)
	forms := []string{
		base64.StdEncoding.EncodeToString([]byte(sentinel)),
		base64.RawStdEncoding.EncodeToString([]byte(sentinel)),
		base64.URLEncoding.EncodeToString([]byte(sentinel)),
		base64.RawURLEncoding.EncodeToString([]byte(sentinel)),
	}
	for _, in := range forms {
		got := redactKey("echo " + in + " done")
		if strings.Contains(got, in) || !strings.Contains(got, "[REDACTED]") {
			t.Fatalf("base64 key form survived redaction: %q", got)
		}
	}
}

func TestFix14K12DigestRejectsIndentedMalformedLine(t *testing.T) {
	dir := t.TempDir()
	evdir := filepath.Join(dir, "scripts", "finalgate", "evidence")
	if err := os.MkdirAll(evdir, 0o755); err != nil {
		t.Fatal(err)
	}
	live := strings.Repeat("b", 64)
	if err := os.WriteFile(filepath.Join(dir, "walsy-system1.digest.json"), []byte(`{"target":{"file_sha256":"`+live+`"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	body := "app test functions: 0\nartifact digest: " + live + "\n artifact digest: stale\nPASS 9/10, skipped: 9\nEXIT=0\n"
	if err := os.WriteFile(filepath.Join(evdir, "K12.txt"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	claimText := "artifact digest equal to walsy-system1.digest.json:1; cited scripts/finalgate/evidence/K12.txt"
	t.Chdir(dir)
	if err := resolve(claim{"K12", claimText}); err == nil || !strings.Contains(err.Error(), "malformed artifact digest") {
		t.Fatalf("indented malformed digest = %v, want malformed artifact digest", err)
	}
}
