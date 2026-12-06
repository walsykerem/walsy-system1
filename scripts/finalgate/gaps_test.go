package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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
		{"done", `{"model":"clef","answers":{"claim":{"choice":"done","confidence":0.93}}}`, "", "done", 200, 0.93, false},
		{"missing label is returned", `{"model":"clef","answers":{"claim":{"choice":"missing","confidence":0.4}}}`, "", "missing", 200, 0.4, false},
		{"http error", `boom`, "http 503", "", 503, 0, false},
		{"malformed json", `{not json`, "invalid character", "", 200, 0, false},
		{"no answer", `{"model":"clef","answers":{}}`, "no label", "", 200, 0, false},
		{"empty choice", `{"model":"clef","answers":{"claim":{"choice":"","confidence":0.9}}}`, "no label", "", 200, 0, false},
		// A body that ends in a read error must not pass as a shorter reply.
		{"read error after body", `{"model":"clef","answers":{"claim":{"choice":"done","confidence":0.93}}}`, "unexpected EOF", "", 200, 0, true},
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
			Body:       io.NopCloser(strings.NewReader(`{"model":"clef","answers":{"claim":{"choice":"done","confidence":0.9}}}`)),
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
