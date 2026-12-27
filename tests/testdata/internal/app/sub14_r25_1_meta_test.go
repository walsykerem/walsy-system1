package app

import (
	"os"
	"path/filepath"
	"testing"
)

// R25-1: editing a provider endpoint must keep its Meta column, which feeds
// every V2 candidate's data policy and context facts.
func TestSaveCustomProviderKeepsMeta(t *testing.T) {
	resetRouterForTest(t)
	path, err := registryPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	line := "Meta Provider,https://api.example.com/v1,META_KEY,0,region=eu;zdr=1;context=200000;signals=pii\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := saveCustomProvider("Meta Provider", "https://api.example.com/v2", "META_KEY"); err != nil {
		t.Fatal(err)
	}
	reg, err := loadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range reg {
		if p.Name != "Meta Provider" {
			continue
		}
		if p.Meta.Region != "eu" || !p.Meta.ZDR || p.Meta.ContextTokens != 200000 ||
			len(p.Meta.Signals) != 1 || p.Meta.Signals[0] != "pii" {
			t.Fatalf("meta = %+v", p.Meta)
		}
		return
	}
	t.Fatal("provider not found after edit")
}
