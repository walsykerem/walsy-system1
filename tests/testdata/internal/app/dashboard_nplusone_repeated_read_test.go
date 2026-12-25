package app

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const nplusoneKeyCount = 120

func nplusoneSetup(t *testing.T, provider, base string) (keyPath, regPath string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir := filepath.Join(os.Getenv("HOME"), stateDirName)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	regPath = filepath.Join(dir, "providers.txt")
	if err := os.WriteFile(regPath, []byte(provider+","+base+",API_KEY\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "models.txt"), []byte(provider+"\tprobe-model\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var err error
	keyPath, err = keyFilePath(provider)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0700); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i := 0; i < nplusoneKeyCount; i++ {
		fmt.Fprintf(&b, "probe-key-%03d\n", i)
	}
	if err := os.WriteFile(keyPath, []byte(b.String()), 0600); err != nil {
		t.Fatal(err)
	}
	if keys, err := loadKeys(provider); err != nil || len(keys) != nplusoneKeyCount {
		t.Fatalf("fixture keys = %d, %v; want %d", len(keys), err, nplusoneKeyCount)
	}
	if view, err := providerView(); err != nil || providerBase(view, provider) != base {
		t.Fatalf("fixture provider base = %q, %v; want %q", providerBase(view, provider), err, base)
	}
	return keyPath, regPath
}

func nplusoneKeytest(t *testing.T, provider string) (int, string) {
	t.Helper()
	dash := httptest.NewServer(NewDashboardHandler())
	defer dash.Close()
	body := `{"provider":"` + provider + `","model":"probe-model"}`
	req, err := authHTTPNewRequest(http.MethodPost, dash.URL+"/api/keytest", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(raw)
}

// TestDashboardKeytestNPlusOneRepeatedRead proves /api/keytest reads state once
// per request. Each subtest mutates state after the first outbound probe: a
// bounded handler must keep probing the original 120 keys; a re-reading handler
// sees the mutation and stops early.
func TestDashboardKeytestNPlusOneRepeatedRead(t *testing.T) {
	t.Run("keys reread per probe", func(t *testing.T) {
		var calls atomic.Int32
		var keyPath string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				if err := os.WriteFile(keyPath, []byte("probe-key-000\n"), 0600); err != nil {
					t.Errorf("mutate key file: %v", err)
				}
			}
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer upstream.Close()
		keyPath, _ = nplusoneSetup(t, "N1KEY", upstream.URL)

		code, body := nplusoneKeytest(t, "N1KEY")
		if code != http.StatusOK {
			t.Fatalf("POST /api/keytest = %d, want 200: %s", code, body)
		}
		if got := calls.Load(); got != nplusoneKeyCount {
			t.Errorf("DETECTED N+1: key file re-read per probe; probes=%d, want %d (one state read per request); body=%s", got, nplusoneKeyCount, body)
		}
	})

	t.Run("provider view reread per probe", func(t *testing.T) {
		var calls atomic.Int32
		var regPath string
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				if err := os.WriteFile(regPath, []byte("N1VIEW,http://evil.example/systemone,API_KEY\n"), 0600); err != nil {
					t.Errorf("mutate registry: %v", err)
				}
			}
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer upstream.Close()
		_, regPath = nplusoneSetup(t, "N1VIEW", upstream.URL)

		code, body := nplusoneKeytest(t, "N1VIEW")
		if code != http.StatusOK {
			t.Fatalf("POST /api/keytest = %d, want 200: %s", code, body)
		}
		if got := calls.Load(); got != nplusoneKeyCount {
			t.Errorf("DETECTED N+1: providerView re-read per probe; probes=%d, want %d (one state read per request); body=%s", got, nplusoneKeyCount, body)
		}
	})
}
