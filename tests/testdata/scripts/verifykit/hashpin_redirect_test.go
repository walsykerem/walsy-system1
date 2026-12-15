package verifykit

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGEHashAndManifestDigest(t *testing.T) {
	const want = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if got := SHA256Hex([]byte("abc")); got != want {
		t.Fatalf("SHA256Hex = %q, want %q", got, want)
	}
	if want, got := SHA256Hex([]byte("abd")), SHA256Hex([]byte("abc")); want == got {
		t.Fatal("different bytes must hash differently")
	}
	manifest := filepath.Join(t.TempDir(), "digest.json")
	if err := os.WriteFile(manifest, []byte(`{"target":{"file_sha256":"`+want+`"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ManifestDigest(manifest)
	if err != nil || got != want {
		t.Fatalf("ManifestDigest = %q %v, want %q", got, err, want)
	}
	empty := filepath.Join(t.TempDir(), "empty.json")
	if err := os.WriteFile(empty, []byte(`{"target":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ManifestDigest(empty); err == nil {
		t.Fatal("manifest without file_sha256 must fail")
	}
	if _, err := ManifestDigest(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatal("missing manifest must fail")
	}
}

func TestGERedactKeysAndEcho(t *testing.T) {
	key := "SECRET123"
	if got := RedactKeys("token=SECRET123 encoded=U0VDUkVUMTIz", key); got != "token=[REDACTED] encoded=[REDACTED]" {
		t.Fatalf("RedactKeys = %q", got)
	}
	if got := RedactKeyEcho(`{"k":"\u0053ECRET"}`, "SECRET"); got != `{"k":"[REDACTED]"}` {
		t.Fatalf("RedactKeyEcho unicode = %q", got)
	}
	if got := RedactKeyEcho(`{"k":"sEcReT"}`, "secret"); got != `{"k":"[REDACTED]"}` {
		t.Fatalf("RedactKeyEcho case = %q", got)
	}
	if got := RedactBrokenKey("S E C R E T", "SECRET"); got != "[REDACTED]" {
		t.Fatalf("RedactBrokenKey = %q", got)
	}
	if got := RedactKeys("nothing to hide", ""); got != "nothing to hide" {
		t.Fatalf("empty key must be a no-op: %q", got)
	}
}

func TestGERefuseRedirectEndToEnd(t *testing.T) {
	if err := RefuseRedirect(nil, nil); err != http.ErrUseLastResponse {
		t.Fatalf("RefuseRedirect = %v, want http.ErrUseLastResponse", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/target", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("CROSSED"))
	}))
	defer srv.Close()
	client := &http.Client{CheckRedirect: RefuseRedirect}
	resp, err := client.Get(srv.URL + "/start")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/target" {
		t.Fatalf("redirect response = %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestFix14ManifestDigestRejectsMalformedHashAndKeys(t *testing.T) {
	const good = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	cases := []struct{ name, body string }{
		{"short hex", `{"target":{"file_sha256":"abcd"}}`},
		{"uppercase hex", `{"target":{"file_sha256":"` + strings.ToUpper(good) + `"}}`},
		{"case-variant target", `{"Target":{"file_sha256":"` + good + `"}}`},
		{"case-variant field", `{"target":{"FILE_SHA256":"` + good + `"}}`},
		{"duplicate nested key", `{"target":{"file_sha256":"` + good + `","file_sha256":"` + good + `"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "digest.json")
			if err := os.WriteFile(path, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			if got, err := ManifestDigest(path); err == nil {
				t.Fatalf("ManifestDigest = %q, want error", got)
			}
		})
	}
}
