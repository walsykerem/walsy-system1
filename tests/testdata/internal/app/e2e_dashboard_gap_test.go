package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGapRetryAfterSeconds(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	if got := retryAfterSeconds("120", now); got != 120 {
		t.Fatalf("delta-seconds = %d, want 120", got)
	}
	date := now.Add(30 * time.Second).UTC().Format(http.TimeFormat)
	if got := retryAfterSeconds(date, now); got != 30 {
		t.Fatalf("http-date = %d, want 30", got)
	}
	for _, v := range []string{"", "  ", "soon"} {
		if got := retryAfterSeconds(v, now); got != 0 {
			t.Fatalf("retryAfterSeconds(%q) = %d, want 0", v, got)
		}
	}
	if got := retryAfterSeconds("12x", now); got != 12 {
		t.Fatalf("leading-digits parse = %d, want 12", got)
	}
}

func TestGapReleaseMCPInstance(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dashboard.json")
	claim := dashboardClaim{PID: 4242, Addr: "127.0.0.1:8787", ClaimedAt: 1}
	write := func(c dashboardClaim) {
		b, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(claim)
	releaseMCPInstance(path, dashboardClaim{PID: 9999})
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("foreign-pid claim was removed: %v", err)
	}

	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	releaseMCPInstance(path, claim)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("unparsable claim was removed: %v", err)
	}

	write(claim)
	releaseMCPInstance(path, claim)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("own claim not removed, stat err = %v", err)
	}

	releaseMCPInstance(filepath.Join(dir, "absent.json"), claim)
}

func TestGapCommandExists(t *testing.T) {
	if !commandExists("sh") {
		t.Fatal("sh not found on PATH")
	}
	if commandExists("gap-nonexistent-command-xyz") {
		t.Fatal("bogus command reported as present")
	}
}

// gapSOStub returns a loopback SO server plus the last x-api-key/body it saw.
func gapSOStub(t *testing.T, status int, body, redirect string) (*httptest.Server, *string, *string) {
	t.Helper()
	var key, sent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key = r.Header.Get("x-api-key")
		buf := make([]byte, 0)
		tmp := make([]byte, 4096)
		for {
			n, err := r.Body.Read(tmp)
			buf = append(buf, tmp[:n]...)
			if err != nil {
				break
			}
		}
		sent = string(buf)
		if redirect != "" {
			http.Redirect(w, r, redirect, http.StatusFound)
			return
		}
		w.WriteHeader(status)
		if body != "" {
			_, _ = w.Write([]byte(body))
		}
	}))
	return srv, &key, &sent
}

func TestGapSoReleaseComplete(t *testing.T) {
	oldEndpoint, oldClient := soEndpoint, soClient
	t.Cleanup(func() { soEndpoint, soClient = oldEndpoint, oldClient })
	t.Setenv("WALSY_SO_MODE", "")
	t.Setenv("EVREN_API_KEY", "gap-test-key")

	// Empty / non-loopback plain-http / missing key all fail closed.
	soEndpoint, soClient = "", nil
	if soReleaseComplete() {
		t.Fatal("empty endpoint accepted")
	}
	soEndpoint, soClient = "http://example.com/v1/systemone", nil
	if soReleaseComplete() {
		t.Fatal("plain-http remote endpoint accepted")
	}

	const complete = `{"model":"clef","answers":{"release":{"type":"choice","choice":"complete","confidence":0.9}}}`
	srv, key, sent := gapSOStub(t, http.StatusOK, complete, "")
	defer srv.Close()
	soEndpoint, soClient = srv.URL, srv.Client()
	if !soReleaseComplete() {
		t.Fatal("typed complete verdict not honored")
	}
	if *key != "gap-test-key" {
		t.Fatalf("x-api-key not sent: %q", *key)
	}
	var req struct {
		Model     string `json:"model"`
		Questions map[string]struct {
			Criteria map[string]string `json:"criteria"`
		} `json:"questions"`
	}
	if err := json.Unmarshal([]byte(*sent), &req); err != nil {
		t.Fatalf("probe body not JSON: %v (%q)", err, *sent)
	}
	if req.Model != "clef" || req.Questions["release"].Criteria["complete"] == "" {
		t.Fatalf("probe body wrong: %q", *sent)
	}

	// A nil client must fall back to the default client, not skip the probe.
	soClient = nil
	if !soReleaseComplete() {
		t.Fatal("nil client path did not probe")
	}

	// Unverified confidence and a non-clef model both fail closed.
	for _, bad := range []string{
		`{"model":"clef","answers":{"release":{"type":"choice","choice":"complete","confidence":0.5}}}`,
		`{"model":"other/model","answers":{"release":{"type":"choice","choice":"complete","confidence":0.9}}}`,
		`{"model":"clef","answers":{}}`,
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(bad))
		}))
		soEndpoint, soClient = s.URL, s.Client()
		if soReleaseComplete() {
			t.Fatalf("bad verdict honored: %s", bad)
		}
		s.Close()
	}

	// A 30x must be refused, never replayed with the key.
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(complete))
	}))
	defer redir.Close()
	hop, _, _ := gapSOStub(t, 0, "", redir.URL)
	defer hop.Close()
	soEndpoint, soClient = hop.URL, hop.Client()
	if soReleaseComplete() {
		t.Fatal("redirected SO probe accepted")
	}
}
