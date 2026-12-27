package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

type authRoundTripper struct{ base http.RoundTripper }

func (a authRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Header.Get("Authorization") == "" {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+os.Getenv("MCP_PROXY_HTTP_TOKEN"))
	}
	return a.base.RoundTrip(r)
}

func authTestRequest(method, target string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, target, body)
	r.Header.Set("Authorization", "Bearer "+os.Getenv("MCP_PROXY_HTTP_TOKEN"))
	return r
}

func authHTTPNewRequest(method, url string, body io.Reader) (*http.Request, error) {
	r, err := http.NewRequest(method, url, body)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+os.Getenv("MCP_PROXY_HTTP_TOKEN"))
	return r, nil
}

func authHTTPGet(url string) (*http.Response, error) {
	r, err := authHTTPNewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return http.DefaultClient.Do(r)
}

func authHTTPPost(url, contentType string, body io.Reader) (*http.Response, error) {
	r, err := authHTTPNewRequest(http.MethodPost, url, body)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", contentType)
	return http.DefaultClient.Do(r)
}

// Tests must be hermetic: never inherit the machine's ~/.walsy-system1 config
// (e.g. an enforcing flip), which would change gate behavior under test. Tests
// that need a specific state still override HOME with t.Setenv.
func TestMain(m *testing.M) {
	// The suite cites repo-root paths (walsy-system1, scripts/, docs/, testdata/)
	// because it used to live at the root; keep those paths valid from here.
	if err := os.Chdir("../.."); err != nil {
		panic(err)
	}
	dir, err := os.MkdirTemp("", "walsy-test-home-")
	if err != nil {
		panic(err)
	}
	old, had := os.LookupEnv("HOME")
	_ = os.Setenv("HOME", dir)
	_ = os.Setenv("MCP_PROXY_HTTP_TOKEN", "test-token")
	// E1 promotion preconditions are granted for the suite's default HOME so
	// gate tests reach their own guard. Tests that pin the refusal use their
	// own HOME or clear the grant explicitly.
	stateDir := filepath.Join(dir, routerDir)
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		panic(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "config.txt"),
		[]byte("m1_approval_owner=sim-suite\nso_go_confidence=0.9\n"), 0600); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	if had {
		_ = os.Setenv("HOME", old)
	} else {
		_ = os.Unsetenv("HOME")
	}
	os.Exit(code)
}
