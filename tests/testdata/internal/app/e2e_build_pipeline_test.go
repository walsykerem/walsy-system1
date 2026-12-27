package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// bld_swap replaces the three toolchain hooks for one test and restores them.
func bld_swap(
	t *testing.T,
	vet func(context.Context, string) ([]byte, error),
	build func(context.Context, string, string, string, string) ([]byte, error),
	test func(context.Context, string) ([]byte, error),
) {
	t.Helper()
	ob, ov, ot := runGoBuild, runGoVet, runGoTest
	runGoBuild, runGoVet, runGoTest = build, vet, test
	t.Cleanup(func() { runGoBuild, runGoVet, runGoTest = ob, ov, ot })
}

// bld_resetAttempts gives each test its own failure ledger.
func bld_resetAttempts(t *testing.T) {
	t.Helper()
	orig := buildAttempts
	buildAttempts = newAttemptGuard()
	t.Cleanup(func() { buildAttempts = orig })
}

func bld_okVet(context.Context, string) ([]byte, error) { return nil, nil }

func bld_okTest(context.Context, string) ([]byte, error) { return []byte("ok"), nil }

// bld_okBuild writes the artifact the pipeline expects at dir/rel.
func bld_okBuild(label string) func(context.Context, string, string, string, string) ([]byte, error) {
	return func(_ context.Context, dir, rel, _, _ string) ([]byte, error) {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return nil, err
		}
		return nil, os.WriteFile(full, []byte(label), 0o755)
	}
}

// bld_rel is the native artifact path handleUIBuild picks with HOME isolated.
func bld_rel() string {
	name := "walsy-system1-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return "dist/" + name
}

func bld_successBanner() string {
	return "BUILD OK: " + bld_rel() + " (" + runtime.GOOS + "/" + runtime.GOARCH + ")"
}

// bld_run drives the real handler once against sourceDir.
func bld_run(dir string) (int, string) {
	rec := httptest.NewRecorder()
	handleUIBuild(rec, httptest.NewRequest(http.MethodPost, "/ui/build", nil), dir)
	return rec.Code, rec.Body.String()
}

func bld_source(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	return t.TempDir()
}

func bld_git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@e"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func TestBldSuccessBanner(t *testing.T) {
	dir := bld_source(t)
	vets, builds, tests := 0, 0, 0
	bld_swap(t,
		func(context.Context, string) ([]byte, error) { vets++; return nil, nil },
		func(ctx context.Context, d, rel, goos, goarch string) ([]byte, error) {
			builds++
			return bld_okBuild("new")(ctx, d, rel, goos, goarch)
		},
		func(context.Context, string) ([]byte, error) { tests++; return []byte("ok"), nil },
	)
	code, body := bld_run(dir)
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if want := bld_successBanner(); !strings.Contains(body, want) {
		t.Fatalf("banner missing %q:\n%s", want, body)
	}
	if vets != 1 || builds != 1 || tests != 1 {
		t.Fatalf("toolchain calls vet=%d build=%d test=%d, want 1/1/1", vets, builds, tests)
	}
	got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(bld_rel())))
	if err != nil || string(got) != "new" {
		t.Fatalf("installed binary = %q, %v; want new", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(bld_rel()+".tmp"))); !os.IsNotExist(err) {
		t.Fatal("successful build left its .tmp behind")
	}
}

// A vet failure must refuse before any artifact is produced.
func TestBldVetFailureRefusesBeforeBuild(t *testing.T) {
	dir := bld_source(t)
	built := false
	bld_swap(t,
		func(context.Context, string) ([]byte, error) {
			return []byte("vet: undefined: foo"), errors.New("exit status 1")
		},
		func(context.Context, string, string, string, string) ([]byte, error) {
			built = true
			return nil, nil
		},
		func(context.Context, string) ([]byte, error) {
			t.Error("tests ran after vet failed")
			return nil, nil
		},
	)
	_, body := bld_run(dir)
	for _, want := range []string{"BUILD REFUSED: PRECHECK FAILED", "vet: undefined: foo"} {
		if !strings.Contains(body, want) {
			t.Fatalf("banner missing %q:\n%s", want, body)
		}
	}
	if built {
		t.Fatal("build ran after vet failed")
	}
}

// A failing test run keeps the live binary and reports the failure class.
func TestBldTestFailureBanner(t *testing.T) {
	dir := bld_source(t)
	bld_resetAttempts(t)
	rel := filepath.Join(dir, filepath.FromSlash(bld_rel()))
	if err := os.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rel, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	bld_swap(t, bld_okVet, bld_okBuild("new"), func(context.Context, string) ([]byte, error) {
		return []byte("--- FAIL: TestX\nboom"), errors.New("exit status 1")
	})
	_, body := bld_run(dir)
	for _, want := range []string{
		"BUILD FAILED: TESTS FAILED, OLD BINARY KEPT",
		"--- FAIL: TestX",
		"failure class: ",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("banner missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "revert:") {
		t.Fatalf("first failure already reverted:\n%s", body)
	}
	if got, _ := os.ReadFile(rel); string(got) != "old" {
		t.Fatalf("failing build replaced the live binary: %q", got)
	}
	if _, err := os.Stat(rel + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("failing build left its .tmp behind")
	}
}

// The timeout banner must name the phase and the shared budget, not read as a
// test failure.
func TestBldTestTimeoutBanner(t *testing.T) {
	dir := bld_source(t)
	orig := buildTimeout
	t.Cleanup(func() { buildTimeout = orig })
	// Leave enough budget for the stubbed vet/build under -race, so the
	// deadline lands in the test phase this case is checking.
	buildTimeout = 2 * time.Second
	bld_swap(t, bld_okVet, bld_okBuild("new"), func(ctx context.Context, _ string) ([]byte, error) {
		<-ctx.Done()
		return []byte("test log"), ctx.Err()
	})
	_, body := bld_run(dir)
	want := fmt.Sprintf("BUILD TIMED OUT AFTER %.0fs (during tests; vet, build and test share one budget)", buildTimeout.Seconds())
	if !strings.Contains(body, want) {
		t.Fatalf("banner missing %q:\n%s", want, body)
	}
	if strings.Contains(body, "TESTS FAILED") {
		t.Fatalf("timeout reported as a test failure:\n%s", body)
	}
}

// A cancelled request is not a timeout: the budget never expired.
func TestBldCancelledTestIsNotATimeout(t *testing.T) {
	dir := bld_source(t)
	bld_swap(t, bld_okVet, bld_okBuild("new"), func(context.Context, string) ([]byte, error) {
		return []byte("--- FAIL: TestCancel\nboom"), errors.New("exit status 1")
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/ui/build", nil).WithContext(ctx)
	handleUIBuild(rec, req, dir)
	body := rec.Body.String()
	if strings.Contains(body, "BUILD TIMED OUT") {
		t.Fatalf("cancelled request mislabeled as a timeout:\n%s", body)
	}
	if !strings.Contains(body, "TESTS FAILED") {
		t.Fatalf("cancelled test run did not report the failure:\n%s", body)
	}
}

// An expired budget during vet is still a timeout, not a precheck failure.
func TestBldVetTimeoutBanner(t *testing.T) {
	dir := bld_source(t)
	orig := buildTimeout
	t.Cleanup(func() { buildTimeout = orig })
	buildTimeout = 150 * time.Millisecond
	bld_swap(t,
		func(ctx context.Context, _ string) ([]byte, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
		bld_okBuild("new"),
		bld_okTest,
	)
	_, body := bld_run(dir)
	want := fmt.Sprintf("BUILD TIMED OUT AFTER %.0fs (during vet; vet, build and test share one budget)", buildTimeout.Seconds())
	if !strings.Contains(body, want) {
		t.Fatalf("banner missing %q:\n%s", want, body)
	}
	if strings.Contains(body, "PRECHECK FAILED") {
		t.Fatalf("vet timeout mislabeled as a precheck failure:\n%s", body)
	}
}

// The single slot refuses a second concurrent build with its own banner.
func TestBldConcurrentSecondRefused(t *testing.T) {
	dir := bld_source(t)
	started := make(chan struct{})
	release := make(chan struct{})
	bld_swap(t, bld_okVet, func(ctx context.Context, d, rel, goos, goarch string) ([]byte, error) {
		_, err := bld_okBuild("bin")(ctx, d, rel, goos, goarch)
		close(started)
		<-release
		return nil, err
	}, bld_okTest)

	done := make(chan struct{})
	go func() {
		defer close(done)
		bld_run(dir)
	}()
	<-started
	code, body := bld_run(dir)
	if !strings.Contains(body, "BUILD ALREADY RUNNING") {
		t.Fatalf("second build banner = %q", body)
	}
	if code != http.StatusOK {
		t.Fatalf("second build status = %d, want 200", code)
	}
	if strings.Contains(body, "BUILD OK") {
		t.Fatalf("second build claimed success:\n%s", body)
	}
	close(release)
	<-done
}

// The target route is the only place an unknown id is rejected.
func TestBldUnknownTargetRouteRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	form := url.Values{"target": {"plan9/amd64"}}.Encode()
	req := httptest.NewRequest(http.MethodPost, "/ui/build-target", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	handleUISetBuildTarget(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "unknown build target") {
		t.Fatalf("body = %q, want unknown build target", rec.Body.String())
	}
}

// An unknown stored target falls back to native instead of failing the build.
func TestBldUnknownPersistedTargetBuildsNative(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	state := filepath.Join(home, ".walsy-system1")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, buildTargetFile), []byte("plan9/amd64\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bld_swap(t, bld_okVet, bld_okBuild("bin"), bld_okTest)
	_, body := bld_run(dir)
	if want := bld_successBanner(); !strings.Contains(body, want) {
		t.Fatalf("banner missing %q:\n%s", want, body)
	}
}

// A worktree failure driven through the handler must fail the build closed,
// never fall back to the dirty working tree and report BUILD OK.
func TestBldWorktreeAddFailureFailsBuild(t *testing.T) {
	dir := bld_source(t)
	for _, d := range []string{"dist", filepath.Join("cmd", "walsy-system1")} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"go.mod": "module t\n\ngo 1.26\n",
		filepath.Join("cmd", "walsy-system1", "main.go"): "package main\n\nfunc main() {}\n",
	}
	for rel, body := range files {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bin := t.TempDir()
	script := "#!/bin/sh\nfor a in \"$@\"; do case \"$a\" in\n" +
		"  rev-parse) echo true; exit 0;;\n" +
		"  status) exit 0;;\n" +
		"  worktree) echo 'fatal: could not create work tree dir: Permission denied' >&2; exit 128;;\n" +
		"esac; done\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Real runGoBuild, stub the other two so only the worktree step can fail.
	origBuild, origVet, origTest := runGoBuild, runGoVet, runGoTest
	t.Cleanup(func() { runGoBuild, runGoVet, runGoTest = origBuild, origVet, origTest })
	runGoVet, runGoTest = bld_okVet, bld_okTest

	_, body := bld_run(dir)
	if !strings.Contains(body, "BUILD FAILED") {
		t.Fatalf("banner = %q, want BUILD FAILED", body)
	}
	// The operator gets git's own reason, not just a bare BUILD FAILED.
	if !strings.Contains(body, "could not create work tree dir") {
		t.Fatalf("banner lost the worktree reason:\n%s", body)
	}
	if strings.Contains(body, "BUILD OK") {
		t.Fatalf("worktree failure reported success:\n%s", body)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(bld_rel()))); !os.IsNotExist(err) {
		t.Fatal("worktree failure still installed a binary")
	}

	// A toolchain that fails without printing anything must still explain
	// itself; otherwise the banner is a bare BUILD FAILED.
	bld_swap(t, bld_okVet, func(context.Context, string, string, string, string) ([]byte, error) {
		return nil, errors.New("exec: go: executable file not found in $PATH")
	}, bld_okTest)
	if _, body := bld_run(dir); !strings.Contains(body, "executable file not found") {
		t.Fatalf("silent build failure lost its reason:\n%s", body)
	}
}

// The refusal covers untracked source too, and must not fire on the ignored
// dist/ directory the build itself creates.
func TestBldDirtyTreeRefusalBanner(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	dir := bld_source(t)
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module t\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("/dist/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bld_git(t, dir, "init", "-q")
	bld_git(t, dir, "add", "go.mod", ".gitignore")
	bld_git(t, dir, "commit", "-qm", "init")

	vetCalled := false
	bld_swap(t,
		func(context.Context, string) ([]byte, error) { vetCalled = true; return nil, nil },
		bld_okBuild("bin"),
		bld_okTest,
	)

	// Clean tree: allowed, and the ignored dist/ artifact of that first build
	// must not make the next build look dirty.
	for i := 1; i <= 2; i++ {
		vetCalled = false
		_, body := bld_run(dir)
		if strings.Contains(body, "BUILD REFUSED") {
			t.Fatalf("build %d refused a clean tree:\n%s", i, body)
		}
		if !vetCalled {
			t.Fatalf("build %d skipped vet on a clean tree", i)
		}
	}

	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module t\n\ngo 1.26\n// edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	vetCalled = false
	_, body := bld_run(dir)
	for _, want := range []string{
		"BUILD REFUSED: WORKING TREE HAS UNCOMMITTED CHANGES",
		"commit or stash them first",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("banner missing %q:\n%s", want, body)
		}
	}
	if vetCalled {
		t.Fatal("vet ran on an uncommitted tree")
	}

	// A tracked-clean tree with an untracked source file is the same hazard:
	// tests would compile it and the HEAD worktree build would not.
	bld_git(t, dir, "checkout", "--", "go.mod")
	if err := os.WriteFile(filepath.Join(dir, "extra.go"), []byte("package t\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	vetCalled = false
	_, body = bld_run(dir)
	if !strings.Contains(body, "BUILD REFUSED: WORKING TREE HAS UNCOMMITTED CHANGES") {
		t.Fatalf("untracked source file was not refused:\n%s", body)
	}
	if vetCalled {
		t.Fatal("vet ran on a tree with untracked source")
	}
}

// Three identical test failures steer to revert; a green build clears it.
func TestBldAttemptGuardRevertsOnThirdIdenticalFailure(t *testing.T) {
	dir := bld_source(t)
	bld_resetAttempts(t)
	failOut := []byte("--- FAIL: TestStable\nboom: same")
	bld_swap(t, bld_okVet, bld_okBuild("new"), func(context.Context, string) ([]byte, error) {
		return failOut, errors.New("exit status 1")
	})
	for i := 1; i <= 2; i++ {
		_, body := bld_run(dir)
		if !strings.Contains(body, "TESTS FAILED") {
			t.Fatalf("attempt %d banner = %q", i, body)
		}
		if strings.Contains(body, "revert:") {
			t.Fatalf("attempt %d reverted before the threshold:\n%s", i, body)
		}
	}
	_, body := bld_run(dir)
	if !strings.Contains(body, "revert: 3 fix attempts failed on the same failure") {
		t.Fatalf("third identical failure did not revert:\n%s", body)
	}

	bld_swap(t, bld_okVet, bld_okBuild("clean"), bld_okTest)
	if _, body := bld_run(dir); !strings.Contains(body, "BUILD OK") {
		t.Fatalf("green build banner = %q", body)
	}
	bld_swap(t, bld_okVet, bld_okBuild("new2"), func(context.Context, string) ([]byte, error) {
		return failOut, errors.New("exit status 1")
	})
	if _, body := bld_run(dir); strings.Contains(body, "revert:") {
		t.Fatalf("green build did not clear the failure ledger:\n%s", body)
	}
}

// item8Home isolates the whole ~/.walsy-system1 tree for one test.
func item8Home(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

func TestPromptFileMode(t *testing.T) {
	home := item8Home(t)
	srv, _ := dashboardTestServer(t)
	if code := postJSONTest(t, srv.URL+"/api/prompts/add", map[string]string{"name": "alpha", "text": "text"}, nil); code != http.StatusOK {
		t.Fatalf("prompt add status = %d", code)
	}
	path := filepath.Join(home, ".walsy-system1", promptsFile)
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("prompts.json mode: %v, %v", st, err)
	}
}

// TestPromptSOBlockMultiMulti7A3F checks named prompts stay in the local UI
// block and never reach SO in the state string, through a real askSOQ POST
// against an httptest server.
func TestPromptSOBlockMultiMulti7A3F(t *testing.T) {
	item8Home(t)
	const token = "CHECKMULTI7A3F"
	if err := addPrompt("one", token+" keep this line"); err != nil {
		t.Fatal(err)
	}
	if err := addPrompt("two", "second named prompt"); err != nil {
		t.Fatal(err)
	}

	block := promptSOBlock()
	for _, want := range []string{"## USER PROMPTS", "[one]", "[two]", token} {
		if !strings.Contains(block, want) {
			t.Fatalf("prompt block missing %q: %s", want, block)
		}
	}

	state := buildSOState(`{"state":"classify this request","method":"tools/call","need_label":true,"no_scratch":true,"safe":true,"reversible":true,"opt_in":true,"phase":"before-model","authority":true,"calibrated":true}`)
	var e stateEnvelope
	if err := json.Unmarshal([]byte(state), &e); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(e.UserSystemPrompts, "[one]") || strings.Contains(e.UserSystemPrompts, "[two]") || strings.Contains(e.UserSystemPrompts, token) {
		t.Fatalf("SO envelope leaked named prompts: %+v", e)
	}

	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			State string `json:"state"`
		}
		if err := json.Unmarshal(body, &req); err == nil {
			got = req.State
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"answers":{"gate":{"type":"choice","choice":"no","confidence":0.9}}}`))
	}))
	defer srv.Close()
	origEndpoint, origClient := soEndpoint, soClient
	soEndpoint, soClient = srv.URL, srv.Client()
	defer func() { soEndpoint, soClient = origEndpoint, origClient }()
	t.Setenv("EVREN_API_KEY", "test-key")
	_ = route(state, nil)
	if got == "" {
		t.Fatal("route did not post SO state")
	}
	for _, leak := range []string{"## USER PROMPTS", "[one]", "[two]", token} {
		if strings.Contains(got, leak) {
			t.Fatalf("SO state leaked %q: %s", leak, got)
		}
	}
}

func TestPromptLegacyMigration(t *testing.T) {
	home := item8Home(t)
	dir := filepath.Join(home, ".walsy-system1")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(dir, systemPromptFile)
	if err := os.WriteFile(legacy, []byte("legacy token CHECKMULTI7A3F"), 0600); err != nil {
		t.Fatal(err)
	}

	srv, _ := dashboardTestServer(t)
	fetch := func() []Prompt {
		t.Helper()
		resp, err := authHTTPGet(srv.URL + "/api/prompts")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var ps []Prompt
		if err := json.NewDecoder(resp.Body).Decode(&ps); err != nil {
			t.Fatal(err)
		}
		return ps
	}

	ps := fetch()
	if len(ps) != 1 || ps[0].Name != "default" || !strings.Contains(ps[0].Text, "CHECKMULTI7A3F") {
		t.Fatalf("migration = %+v", ps)
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("legacy file removed: %v", err)
	}
	if again := fetch(); len(again) != 1 {
		t.Fatalf("second load duplicated: %+v", again)
	}
}
