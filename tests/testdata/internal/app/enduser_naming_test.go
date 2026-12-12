package app

import (
	"os"
	"strings"
	"testing"
)

// fix7-a02: README must name the provider-sheet config block exactly as the
// dashboard renders it, and the client-config key stays the release name.
func TestFix7A02EndUserNaming(t *testing.T) {
	read := func(path string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	html := read("internal/app/web/index.html")
	readme := read("README.md")
	if !strings.Contains(html, "WALSY-SYSTEM1 CONFIG") {
		t.Fatal("provider sheet config block lost walsy-system1 branding")
	}
	if !strings.Contains(readme, "WALSY-SYSTEM1 CONFIG") || strings.Contains(readme, "SYSTEM ONE CONFIG") {
		t.Error("README config-block name disagrees with the dashboard")
	}
	if !strings.Contains(read("internal/app/bootstrap.go"), `"walsy-system1"`) {
		t.Error("client config key lost walsy-system1 branding")
	}
}
