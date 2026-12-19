package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppInputDigestBindsWebAndModuleInputs(t *testing.T) {
	root := t.TempDir()
	writeEvidence(t, root)
	base, err := appInputDigest(root)
	if err != nil {
		t.Fatal(err)
	}
	web := filepath.Join(root, "internal", "app", "web")
	if err := os.MkdirAll(web, 0o700); err != nil {
		t.Fatal(err)
	}
	style := filepath.Join(web, "style.css")
	if err := os.WriteFile(style, []byte("body{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	withCSS, err := appInputDigest(root)
	if err != nil {
		t.Fatal(err)
	}
	if withCSS == base {
		t.Fatal("adding web/style.css did not change app input digest")
	}
	if err := os.WriteFile(style, []byte("body{color:red}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	changedCSS, err := appInputDigest(root)
	if err != nil {
		t.Fatal(err)
	}
	if changedCSS == withCSS {
		t.Fatal("mutating web/style.css did not change app input digest")
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module fixture\n\nrequire example.com/x v1.0.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	changedMod, err := appInputDigest(root)
	if err != nil {
		t.Fatal(err)
	}
	if changedMod == changedCSS {
		t.Fatal("mutating go.mod did not change app input digest")
	}
}

func TestAppInputDigestBindsCommandScriptAndTestLayout(t *testing.T) {
	root := t.TempDir()
	writeEvidence(t, root)
	prev, err := appInputDigest(root)
	if err != nil {
		t.Fatal(err)
	}
	for i, rel := range []string{
		"cmd/walsy-system1/main.go",
		"scripts/verify.sh",
		"tests/testdata/scripts/verify_fixture_test.go",
		"scripts/relay56/TRANSCRIPT.txt",
	} {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("package fixture\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		next, err := appInputDigest(root)
		if err != nil {
			t.Fatal(err)
		}
		if next == prev {
			t.Fatalf("adding %s did not change app input digest", rel)
		}
		prev = next
		if i == 0 {
			if err := os.WriteFile(path, []byte("package fixture // edited\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			edited, err := appInputDigest(root)
			if err != nil {
				t.Fatal(err)
			}
			if edited == prev {
				t.Fatal("editing cmd/walsy-system1/main.go did not change app input digest")
			}
			prev = edited
		}
	}
}

func TestAppInputDigestRejectsMissingCoreInCheckout(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	appDir := filepath.Join(root, "internal", "app")
	web := filepath.Join(appDir, "web")
	if err := os.MkdirAll(web, 0o700); err != nil {
		t.Fatal(err)
	}
	for rel, body := range map[string]string{
		"internal/app/app.go":              "package app\n",
		"internal/app/decision_items.json": "{}\n",
		"internal/app/web/index.html":      "<html></html>\n",
		"version.go":                       "package main\n",
		"go.mod":                           "module fixture\n",
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := appInputDigest(root); err == nil || !strings.Contains(err.Error(), "style.css") {
		t.Fatalf("appInputDigest missing style.css error = %v, want style.css refusal", err)
	}
}
