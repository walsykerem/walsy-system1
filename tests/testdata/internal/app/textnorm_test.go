package app

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTextNormKeyShape(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"", true},
		{"sk-live-123", true},
		{"  ", false},
		{"a\nb", false},
		{"a\rb", false},
		{"a\x00b", false},
		{strings.Repeat("x", 4097), false},
	} {
		if got := validKey(tc.in); got != tc.want {
			t.Errorf("validKey(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestTextNormFoldKeyState(t *testing.T) {
	obj := map[string]any{
		"state":  "Please just show this same report",
		"params": map[string]any{"request": "Kindly approve the release"},
	}
	foldKeyState(obj)
	if got := obj["state"]; got != "show report" {
		t.Errorf("folded state = %q, want %q", got, "show report")
	}
	params, ok := obj["params"].(map[string]any)
	if !ok || params["request"] != "approve release" {
		t.Errorf("folded nested request = %v, want %q", params, "approve release")
	}
}

func TestTextNormInvisiblesAndKeyFold(t *testing.T) {
	if got := stripInvisibles("a\u200bb\ufeffc"); got != "abc" {
		t.Errorf("stripInvisibles = %q, want %q", got, "abc")
	}
	if got := foldKey("\u0430p\u0131key"); got != "apikey" {
		t.Errorf("foldKey = %q, want %q", got, "apikey")
	}
	if !dropKey("\uff21p\u0131key") {
		t.Error("dropKey did not fold homoglyph credential key")
	}
}

func TestTextNormScrub(t *testing.T) {
	if got := scrubText("classify bearer sk_live_ABCDEFGHIJKLMNOP please"); strings.Contains(got, "ABCDEFGHIJKLMNOP") {
		t.Errorf("scrubText leaked secret: %q", got)
	}
	raw := `classify {"api_key":"sk_live_ABCDEFGHIJKLMNOP"}`
	got := scrubUntrustedField(raw)
	if strings.Contains(got, "ABCDEFGHIJKLMNOP") || !strings.Contains(got, credentialWithheld) {
		t.Errorf("scrubUntrustedField = %q", got)
	}
}

func TestTextNormBoundedReads(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bound")
	if err := os.WriteFile(path, []byte("abcdefghij"), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := readBoundedRegular(f, 4)
	_ = f.Close()
	if err != nil || string(got) != "abcde" {
		t.Errorf("readBoundedRegular = %q, %v, want abcde", got, err)
	}

	br := bufio.NewReader(strings.NewReader(strings.Repeat("x", maxReceiptLineBytes+2) + "\n"))
	if _, err := readBoundedReceiptLine(br); !errors.Is(err, errReceiptLineTooLarge) {
		t.Fatalf("oversize line error = %v, want %v", err, errReceiptLineTooLarge)
	}
}

func TestTextNormScrubSeparatedCredentials(t *testing.T) {
	for _, raw := range []string{
		"password= hunter2",
		"Authorization=Bearer abc123secrettoken",
		"secret= \"quoted secret value\"",
		`classify password="TopSecretValue" please`,
		`classify password = "TopSecretValue" please`,
		`classify password:'TopSecretValue' please`,
		`classify "password": "TopSecretValue" please`,
		`classify token= TopSecretValue please`,
		`classify token = TopSecretValue please`,
		`classify token=TopSecretValue please`,
		"classify password\u00a0=\u00a0TopSecretValue please",
	} {
		got := scrubText(raw)
		for _, leak := range []string{"hunter2", "abc123secrettoken", "quoted secret value", "TopSecretValue"} {
			if strings.Contains(got, leak) || strings.Contains(scrubUntrustedField(raw), leak) {
				t.Errorf("scrubText(%q) leaked %q: %q / %q", raw, leak, got, scrubUntrustedField(raw))
			}
		}
	}
}

func TestTextNormExtendedSecretShapes(t *testing.T) {
	secrets := []string{
		"sk-ant-api03-abcdefghijklmnopqrstuvwxyz",
		"sk-proj-abcdefghijklmnopqrstuvwxyz",
		"glpat-abcdefghijklmnopqrst",
		"AIzaSyA1234567890abcdefghijklmnopqrstuv",
		"npm_abcdefghijklmnopqrstuvwxyz0123456789",
		"xapp-1-A1234567890-abcdefghijklmnop",
		"SG.abcdefghijklmnop.qrstuvwxyz012345",
	}
	for _, s := range secrets {
		line := "credential is " + s + " now"
		if kind := diffSecretKind(line); kind == "" {
			t.Fatalf("%s not recognised as a secret", s)
		}
		if out := scrubUntrustedField(line); strings.Contains(out, s) {
			t.Fatalf("%s survived redaction: %q", s, out)
		}
	}
}
