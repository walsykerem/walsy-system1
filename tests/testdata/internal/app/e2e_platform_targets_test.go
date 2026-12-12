package app

// Platform coverage: every target offered by the dashboard must survive the
// UI -> POST /ui/build-target -> effective target -> build artifact path chain.
// No toolchain is invoked and no Windows binary is claimed to run here.

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var e2ePlatformTargetIDs = []string{
	"darwin/arm64",
	"darwin/amd64",
	"linux/amd64",
	"linux/arm64",
	"windows/amd64",
	"windows/arm64",
	"native",
}

func TestE2EPlatformTargetsUIAndRoute(t *testing.T) {
	h, home := uirHandler(t)
	page := uirPage(t, uirGet(t, h, "/"), "BUILD TARGET")
	for _, id := range e2ePlatformTargetIDs {
		wantInput := `<input type="hidden" name="target" value="` + id + `">`
		wantButton := ">" + strings.ToUpper(id) + "</button>"
		if !strings.Contains(page, wantInput) || !strings.Contains(page, wantButton) {
			t.Errorf("home page missing target %q (input %q, button %q)", id, wantInput, wantButton)
		}
	}
	if n := strings.Count(page, `name="target" value="`); n != len(e2ePlatformTargetIDs) {
		t.Fatalf("BUILD TARGET buttons = %d, want %d", n, len(e2ePlatformTargetIDs))
	}

	state := filepath.Join(uirStateDir(t, home), buildTargetFile)
	for _, id := range e2ePlatformTargetIDs {
		body := uirPage(t, uirForm(t, h, "/ui/build-target", url.Values{"target": {id}}), "TARGET SET: "+id)
		// The TARGET line is the resolved pair; "native" renders this host's OS/arch.
		shown := id
		if id == "native" {
			shown = runtime.GOOS + "/" + runtime.GOARCH
		}
		if !strings.Contains(body, "TARGET: "+shown) {
			t.Errorf("%s: status page missing TARGET: %s", id, shown)
		}
		if got := uirRead(t, state); got != id+"\n" {
			t.Errorf("%s: state = %q", id, got)
		}
	}
}

func TestE2EPlatformBuildPipeline(t *testing.T) {
	bld_resetAttempts(t)
	wantTarget := map[string]struct{ goos, goarch string }{
		"darwin/arm64":  {"darwin", "arm64"},
		"darwin/amd64":  {"darwin", "amd64"},
		"linux/amd64":   {"linux", "amd64"},
		"linux/arm64":   {"linux", "arm64"},
		"windows/amd64": {"windows", "amd64"},
		"windows/arm64": {"windows", "arm64"},
		"native":        {runtime.GOOS, runtime.GOARCH},
	}
	for _, id := range e2ePlatformTargetIDs {
		t.Run(strings.ReplaceAll(id, "/", "-"), func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			if err := saveBuildTarget(id); err != nil {
				t.Fatalf("save %s: %v", id, err)
			}
			want, ok := wantTarget[id]
			if !ok {
				t.Fatalf("no expected goos/goarch for target %q", id)
			}
			name := "walsy-system1-" + want.goos + "-" + want.goarch
			if want.goos == "windows" {
				name += ".exe"
			}
			rel := "dist/" + name

			dir := t.TempDir()
			var gotRel, gotOS, gotArch string
			bld_swap(t, bld_okVet, func(_ context.Context, d, out, g, a string) ([]byte, error) {
				gotRel, gotOS, gotArch = out, g, a
				return bld_okBuild("bin")(context.Background(), d, out, g, a)
			}, bld_okTest)
			code, body := bld_run(dir)
			if code != http.StatusOK {
				t.Fatalf("status = %d, want 200", code)
			}
			wantBanner := "BUILD OK: " + rel + " (" + want.goos + "/" + want.goarch + ")"
			if !strings.Contains(body, wantBanner) {
				t.Fatalf("banner missing %q:\n%s", wantBanner, body)
			}
			if gotRel != rel+".tmp" || gotOS != want.goos || gotArch != want.goarch {
				t.Fatalf("build args = %q/%q/%q, want %q/%q/%q", gotRel, gotOS, gotArch, rel+".tmp", want.goos, want.goarch)
			}
			if data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel))); err != nil || string(data) != "bin" {
				t.Fatalf("artifact %s = %q, %v", rel, data, err)
			}
		})
	}
}
