package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestResolveBuildTarget(t *testing.T) {
	cases := []struct {
		id, goos, goarch string
	}{
		{"darwin/arm64", "darwin", "arm64"},
		{"darwin/amd64", "darwin", "amd64"},
		{"linux/amd64", "linux", "amd64"},
		{"linux/arm64", "linux", "arm64"},
		{"windows/amd64", "windows", "amd64"},
		{"windows/arm64", "windows", "arm64"},
		{"native", runtime.GOOS, runtime.GOARCH},
		{"  NATIVE  ", runtime.GOOS, runtime.GOARCH},
		{"DARWIN/ARM64", "darwin", "arm64"},
		{" WINDOWS/AMD64 ", "windows", "amd64"},
	}
	for _, tc := range cases {
		goos, goarch, err := resolveBuildTarget(tc.id)
		if err != nil || goos != tc.goos || goarch != tc.goarch {
			t.Errorf("resolveBuildTarget(%q) = %q/%q, %v; want %q/%q", tc.id, goos, goarch, err, tc.goos, tc.goarch)
		}
	}
	for _, bad := range []string{"", "plan9/amd64", "darwin/386", "linux/386", "native/x", "../evil"} {
		if _, _, err := resolveBuildTarget(bad); err == nil {
			t.Errorf("resolveBuildTarget(%q): want error", bad)
		}
	}
}

func TestBuildTargetPersistence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".walsy-system1", buildTargetFile)
	if got := loadBuildTarget(); got != "native" {
		t.Fatalf("default target = %q, want native", got)
	}
	if err := saveBuildTarget("LINUX/ARM64"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "linux/arm64\n" {
		t.Fatalf("state = %q, want canonical lowercase id", data)
	}
	st, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0600 {
		t.Fatalf("state mode = %o, want 600", st.Mode().Perm())
	}
	if got := loadBuildTarget(); got != "linux/arm64" {
		t.Fatalf("reloaded target = %q", got)
	}
	goos, goarch := effectiveBuildTarget()
	if goos != "linux" || goarch != "arm64" {
		t.Fatalf("effective = %s/%s", goos, goarch)
	}
	if err := saveBuildTarget("plan9/amd64"); err == nil {
		t.Fatal("unknown target accepted")
	}
	if got := loadBuildTarget(); got != "linux/arm64" {
		t.Fatalf("rejected target changed state: %q", got)
	}
}

func TestBuildTargetRouteValidation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	post := func(target string) *httptest.ResponseRecorder {
		form := url.Values{"target": {target}}.Encode()
		req := dashRequest(http.MethodPost, "/ui/build-target", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		NewDashboardHandler().ServeHTTP(rec, req)
		return rec
	}
	bad := post("plan9/amd64")
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "unknown build target") {
		t.Fatalf("invalid target: status = %d body = %q", bad.Code, bad.Body.String())
	}
	good := post("DARWIN/AMD64")
	if good.Code != http.StatusOK {
		t.Fatalf("valid target: status = %d body = %q", good.Code, good.Body.String())
	}
	if got := loadBuildTarget(); got != "darwin/amd64" {
		t.Fatalf("saved target = %q", got)
	}
}

// A version change must invalidate the installed binary before it is served;
// the same version must reuse the artifact without invoking the toolchain.
func TestBuildVersionInvalidatesInstalledBinary(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	rel := filepath.Join("dist", "walsy-system1-"+runtime.GOOS+"-"+runtime.GOARCH)
	if err := os.MkdirAll(filepath.Join(dir, "dist"), 0755); err != nil {
		t.Fatal(err)
	}
	setVersion := func(v string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "release.tag"), []byte(v+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	builds := 0
	origBuild, origVet, origTest := runGoBuild, runGoVet, runGoTest
	t.Cleanup(func() { runGoBuild, runGoVet, runGoTest = origBuild, origVet, origTest })
	runGoVet = func(context.Context, string) ([]byte, error) { return nil, nil }
	runGoTest = func(context.Context, string) ([]byte, error) { return nil, nil }
	runGoBuild = func(_ context.Context, d, out, _, _ string) ([]byte, error) {
		builds++
		return nil, os.WriteFile(filepath.Join(d, out), []byte("built-"+strconv.Itoa(builds)), 0755)
	}
	build := func() {
		t.Helper()
		rec := httptest.NewRecorder()
		handleUIBuild(rec, dashRequest(http.MethodPost, "/ui/build", nil), dir)
		if !strings.Contains(rec.Body.String(), "BUILD OK") {
			t.Fatalf("banner = %q", rec.Body.String())
		}
	}
	readBinary := func() string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}

	setVersion("1.0.0")
	build()
	if builds != 1 || readBinary() != "built-1" {
		t.Fatalf("first build: builds=%d binary=%q", builds, readBinary())
	}
	build()
	if builds != 1 || readBinary() != "built-1" {
		t.Fatalf("unchanged version rebuilt: builds=%d binary=%q", builds, readBinary())
	}

	setVersion("1.1.1")
	other := "linux/amd64"
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		other = "darwin/arm64"
	}
	if err := saveBuildTarget(other); err != nil {
		t.Fatal(err)
	}
	build()
	if err := saveBuildTarget("native"); err != nil {
		t.Fatal(err)
	}
	build()
	if builds != 3 || readBinary() != "built-3" {
		t.Fatalf("native target reused stale binary: builds=%d binary=%q", builds, readBinary())
	}
	build()
	if builds != 3 || readBinary() != "built-3" {
		t.Fatalf("new version not cached: builds=%d binary=%q", builds, readBinary())
	}
	t.Run("new commit same version", testBuildCacheInvalidatesOnNewCommitWithSameVersion)
}

// The same release.tag with a different commit must not reuse the previous
// commit's binary.
func testBuildCacheInvalidatesOnNewCommitWithSameVersion(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@e"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("dist/\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "release.tag"), []byte("2.0.0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-qm", "first")

	builds := 0
	origBuild, origVet, origTest := runGoBuild, runGoVet, runGoTest
	t.Cleanup(func() { runGoBuild, runGoVet, runGoTest = origBuild, origVet, origTest })
	runGoVet = func(context.Context, string) ([]byte, error) { return nil, nil }
	runGoTest = func(context.Context, string) ([]byte, error) { return nil, nil }
	runGoBuild = func(_ context.Context, d, out, _, _ string) ([]byte, error) {
		builds++
		return nil, os.WriteFile(filepath.Join(d, out), []byte("built-"+strconv.Itoa(builds)), 0755)
	}
	build := func() string {
		t.Helper()
		rec := httptest.NewRecorder()
		handleUIBuild(rec, dashRequest(http.MethodPost, "/ui/build", nil), dir)
		body := rec.Body.String()
		if !strings.Contains(body, "BUILD OK") {
			t.Fatalf("banner = %q", body)
		}
		return body
	}

	if got := build(); strings.Contains(got, "cached") {
		t.Fatalf("fresh build reported cached: %q", got)
	}
	if got := build(); !strings.Contains(got, "cached") || builds != 1 {
		t.Fatalf("same commit did not reuse binary: builds=%d body=%q", builds, got)
	}
	if err := os.WriteFile(filepath.Join(dir, "code.txt"), []byte("changed\n"), 0644); err != nil {
		t.Fatal(err)
	}
	git("add", "code.txt")
	git("commit", "-qm", "second")
	if got := build(); strings.Contains(got, "cached") || builds != 2 {
		t.Fatalf("new commit reused stale binary: builds=%d body=%q", builds, got)
	}
	rel := filepath.Join("dist", "walsy-system1-"+runtime.GOOS+"-"+runtime.GOARCH)
	if got, err := os.ReadFile(filepath.Join(dir, rel)); err != nil || string(got) != "built-2" {
		t.Fatalf("binary after new commit = %q (err %v), want built-2", got, err)
	}
}

func TestBuildSlotRejectsConcurrentBuild(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	started := make(chan struct{})
	release := make(chan struct{})
	orig, origVet, origTest := runGoBuild, runGoVet, runGoTest
	runGoVet = func(context.Context, string) ([]byte, error) { return nil, nil }
	runGoTest = func(context.Context, string) ([]byte, error) { return nil, nil }
	runGoBuild = func(_ context.Context, dir, rel, _, _ string) ([]byte, error) {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte("bin"), 0755); err != nil {
			return nil, err
		}
		close(started)
		<-release
		return nil, nil
	}
	dir := t.TempDir()
	done := make(chan struct{})
	// The stub blocks holding the global buildSlot, so every exit path must
	// release it: a t.Fatalf below would otherwise leave the slot taken and
	// hang the next build test instead of reporting this failure.
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	go func() {
		defer close(done)
		handleUIBuild(httptest.NewRecorder(), dashRequest(http.MethodPost, "/ui/build", nil), dir)
	}()
	t.Cleanup(func() { runGoBuild, runGoVet, runGoTest = orig, origVet, origTest })
	<-started
	rec := httptest.NewRecorder()
	handleUIBuild(rec, dashRequest(http.MethodPost, "/ui/build", nil), dir)
	if !strings.Contains(rec.Body.String(), "BUILD ALREADY RUNNING") {
		t.Fatalf("second build body = %q", rec.Body.String())
	}
	unblock()
	<-done
}

// A failing test run must never replace the working binary: tests run before
// the swap, so the old binary stays live and the banner says so.
func TestFailedTestRunKeepsOldBinary(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	rel := filepath.Join("dist", "walsy-system1-"+runtime.GOOS+"-"+runtime.GOARCH)
	if err := os.MkdirAll(filepath.Join(dir, "dist"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, rel), []byte("old"), 0755); err != nil {
		t.Fatal(err)
	}
	origBuild, origVet, origTest := runGoBuild, runGoVet, runGoTest
	t.Cleanup(func() { runGoBuild, runGoVet, runGoTest = origBuild, origVet, origTest })
	runGoVet = func(context.Context, string) ([]byte, error) { return nil, nil }
	runGoBuild = func(_ context.Context, d, out, _, _ string) ([]byte, error) {
		if err := os.WriteFile(filepath.Join(d, out), []byte("new"), 0755); err != nil {
			return nil, err
		}
		return nil, nil
	}
	runGoTest = func(context.Context, string) ([]byte, error) {
		return []byte("--- FAIL: TestX"), errors.New("exit status 1")
	}
	rec := httptest.NewRecorder()
	handleUIBuild(rec, dashRequest(http.MethodPost, "/ui/build", nil), dir)
	if body := rec.Body.String(); !strings.Contains(body, "TESTS FAILED") {
		t.Fatalf("banner = %q", body)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, rel)); string(got) != "old" {
		t.Fatalf("failing build replaced the live binary: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, rel+".tmp")); !os.IsNotExist(err) {
		t.Fatal("failing build left its .tmp behind")
	}
}

// TestInstallBuildSwap pins the swap contract: the replaced binary is kept at
// <binary>.prev, an install with no produced binary fails, and a failed
// version write restores the old binary instead of leaving rel missing.
func TestInstallBuildSwap(t *testing.T) {
	dir := t.TempDir()
	rel := "walsy-system1-test"
	full := filepath.Join(dir, rel)
	if err := os.WriteFile(full, []byte("old"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, rel+".tmp"), []byte("new"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := installBuild(dir, rel+".tmp", rel); err != nil {
		t.Fatalf("first install: %v", err)
	}
	if got, _ := os.ReadFile(full); string(got) != "new" {
		t.Fatalf("installed binary = %q", got)
	}
	if got, _ := os.ReadFile(full + ".prev"); string(got) != "old" {
		t.Fatalf("prev binary = %q", got)
	}
	if err := installBuild(dir, rel+".tmp", rel); err == nil {
		t.Fatal("install with no produced binary succeeded")
	}
	if got, _ := os.ReadFile(full); string(got) != "new" {
		t.Fatalf("failed install replaced live binary: %q", got)
	}
}

func TestVersionWriteFailureRestoresPrevBinary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := t.TempDir()
	// Saved version matches release.tag; rel itself is absent, so the build
	// runs and reaches the version-write branch.
	rel := filepath.Join("dist", "walsy-system1-"+runtime.GOOS+"-"+runtime.GOARCH)
	if err := os.MkdirAll(filepath.Join(dir, "dist"), 0755); err != nil {
		t.Fatal(err)
	}
	// rel is missing but its .prev holds the last good binary: this is the
	// state after an earlier save failure, and the exact case the failure
	// branch must recover by promoting .prev instead of deleting everything.
	if err := os.WriteFile(filepath.Join(dir, rel+".prev"), []byte("old"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "release.tag"), []byte("0.1.0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := saveInstalledBuildVersion(runtime.GOOS, runtime.GOARCH, "0.1.0"); err != nil {
		t.Fatal(err)
	}
	origBuild, origVet, origTest, origSave := runGoBuild, runGoVet, runGoTest, saveInstalledBuildVersionFn
	t.Cleanup(func() {
		runGoBuild, runGoVet, runGoTest, saveInstalledBuildVersionFn = origBuild, origVet, origTest, origSave
	})
	runGoVet = func(context.Context, string) ([]byte, error) { return nil, nil }
	runGoBuild = func(_ context.Context, d, out, _, _ string) ([]byte, error) {
		if err := os.WriteFile(filepath.Join(d, out), []byte("new"), 0755); err != nil {
			return nil, err
		}
		return nil, nil
	}
	runGoTest = func(context.Context, string) ([]byte, error) { return nil, nil }
	saveInstalledBuildVersionFn = func(string, string, string) error { return errors.New("disk full") }
	rec := httptest.NewRecorder()
	handleUIBuild(rec, dashRequest(http.MethodPost, "/ui/build", nil), dir)
	body := rec.Body.String()
	if !strings.Contains(body, "VERSION NOT RECORDED") {
		t.Fatalf("banner = %q", body)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, rel)); string(got) != "old" {
		t.Fatalf("version-write failure left binary %q, want old", got)
	}
	if _, err := os.Stat(filepath.Join(dir, rel+".prev")); !os.IsNotExist(err) {
		t.Fatal("version-write failure left a stale .prev")
	}
}

// The build must name a package that actually holds main. The module root has
// no Go files, so "." failed every real dashboard build while the unit tests
// stubbed runGoBuild and never resolved a package.
func TestRunGoBuildBuildsTheMainPackage(t *testing.T) {
	if testing.Short() {
		t.Skip("invokes the real toolchain")
	}
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("no caller info")
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(file)))
	out := filepath.ToSlash(filepath.Join("dist", "build-probe-"+strconv.Itoa(os.Getpid())))
	abs := filepath.Join(root, out)
	t.Cleanup(func() { _ = os.Remove(abs) })
	if err := os.MkdirAll(filepath.Join(root, "dist"), 0755); err != nil {
		t.Fatal(err)
	}

	b, err := runGoBuild(context.Background(), root, out, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Fatalf("runGoBuild: %v\n%s", err, b)
	}
	st, err := os.Stat(abs)
	if err != nil {
		t.Fatalf("build reported success but wrote nothing: %v", err)
	}
	if st.Size() == 0 {
		t.Fatal("built binary is empty")
	}
}

// An unknown installed version is not proof of a stale binary. Deleting the
// live binary and its backup before a build that then fails leaves nothing to
// serve, which is what an unreadable or absent state file used to do.
func TestBuildKeepsBinaryWhenInstalledVersionUnknown(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	rel := filepath.Join("dist", "walsy-system1-"+runtime.GOOS+"-"+runtime.GOARCH)
	if err := os.MkdirAll(filepath.Join(dir, "dist"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "release.tag"), []byte("2.0.0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{rel: "live", rel + ".prev": "prev"} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}

	origBuild, origVet, origTest := runGoBuild, runGoVet, runGoTest
	t.Cleanup(func() { runGoBuild, runGoVet, runGoTest = origBuild, origVet, origTest })
	runGoVet = func(context.Context, string) ([]byte, error) { return nil, nil }
	runGoTest = func(context.Context, string) ([]byte, error) { return nil, nil }
	runGoBuild = func(context.Context, string, string, string, string) ([]byte, error) {
		return []byte("no Go files"), errors.New("build failed")
	}

	rec := httptest.NewRecorder()
	handleUIBuild(rec, dashRequest(http.MethodPost, "/ui/build", nil), dir)
	if !strings.Contains(rec.Body.String(), "BUILD FAILED") {
		t.Fatalf("banner = %q", rec.Body.String())
	}
	for path, want := range map[string]string{rel: "live", rel + ".prev": "prev"} {
		got, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil {
			t.Fatalf("%s was deleted before the build succeeded: %v", path, err)
		}
		if string(got) != want {
			t.Fatalf("%s = %q, want %q", path, got, want)
		}
	}
}

// The test step shares one budget with vet and build, so a budget exhausted
// during tests must read as a timeout, not as "TESTS FAILED".
func TestBuildTestStepTimeoutIsReported(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "dist"), 0755); err != nil {
		t.Fatal(err)
	}
	origBuild, origVet, origTest, origTimeout := runGoBuild, runGoVet, runGoTest, buildTimeout
	t.Cleanup(func() { runGoBuild, runGoVet, runGoTest, buildTimeout = origBuild, origVet, origTest, origTimeout })
	buildTimeout = 200 * time.Millisecond
	runGoVet = func(context.Context, string) ([]byte, error) { return nil, nil }
	runGoBuild = func(_ context.Context, d, out, _, _ string) ([]byte, error) {
		return nil, os.WriteFile(filepath.Join(d, out), []byte("new"), 0755)
	}
	runGoTest = func(ctx context.Context, _ string) ([]byte, error) {
		<-ctx.Done()
		return []byte("test log"), ctx.Err()
	}
	rec := httptest.NewRecorder()
	handleUIBuild(rec, dashRequest(http.MethodPost, "/ui/build", nil), dir)
	body := rec.Body.String()
	if !strings.Contains(body, "BUILD TIMED OUT") || strings.Contains(body, "TESTS FAILED") {
		t.Fatalf("banner = %q", body)
	}
	rel := filepath.Join("dist", "walsy-system1-"+runtime.GOOS+"-"+runtime.GOARCH)
	if _, err := os.Stat(filepath.Join(dir, rel+".tmp")); !os.IsNotExist(err) {
		t.Fatal("timed-out build left its .tmp behind")
	}
}

// A worktree failure that is not "no git" or "not a repository" must fail the
// build: falling back to the dirty tree would ship vcs.modified=true as BUILD OK.
func TestRunGoBuildWorktreeErrorFailsClosed(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{filepath.Join(dir, "dist"), filepath.Join(dir, "cmd", "walsy-system1")} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(rel, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module t\n\ngo 1.26\n")
	write(filepath.Join("cmd", "walsy-system1", "main.go"), "package main\n\nfunc main() {}\n")
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skipf("no go toolchain: %v", err)
	}
	bin := t.TempDir()
	git := filepath.Join(bin, "git")
	// inWorkTree asks git whether dir is a work tree; the fake answers that
	// probe and fails every other subcommand with the given message.
	fakeGit := func(inTree bool, msg string) {
		t.Helper()
		answer := "false"
		if inTree {
			answer = "true"
		}
		body := "#!/bin/sh\nfor a in \"$@\"; do if [ \"$a\" = rev-parse ]; then echo " + answer + "; exit 0; fi; done\n" +
			"echo '" + msg + "' >&2\nexit 128\n"
		if err := os.WriteFile(git, []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+filepath.Dir(goBin))

	fakeGit(true, "fatal: could not create work tree dir: Permission denied")
	out, err := runGoBuild(context.Background(), dir, filepath.Join("dist", "candidate.tmp"), "linux", "amd64")
	if err == nil || !strings.Contains(err.Error(), "git worktree add failed") {
		t.Fatalf("worktree failure did not fail the build: err = %v, out = %s", err, out)
	}

	// A tree that is not a repository may still build from the working tree.
	fakeGit(false, "fatal: not a git repository (or any of the parent directories): .git")
	out, err = runGoBuild(context.Background(), dir, filepath.Join("dist", "candidate.tmp"), "linux", "amd64")
	if err != nil {
		t.Fatalf("non-repository fallback failed: %v: %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "dist", "candidate.tmp")); err != nil {
		t.Fatalf("fallback build produced no binary: %v", err)
	}
}

// The binary is built from a detached HEAD worktree while vet and tests run on
// the working tree, so an uncommitted tree would be tested and not shipped.
// That is a refusal, and it happens before the toolchain is invoked.
func TestBuildRefusesUncommittedWorkingTree(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@e"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module t\n\ngo 1.26\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "go.mod")
	git("commit", "-qm", "init")

	origVet, origBuild, origTest := runGoVet, runGoBuild, runGoTest
	t.Cleanup(func() { runGoVet, runGoBuild, runGoTest = origVet, origBuild, origTest })
	vetCalled := false
	runGoVet = func(context.Context, string) ([]byte, error) { vetCalled = true; return nil, nil }
	runGoTest = func(context.Context, string) ([]byte, error) { return nil, nil }
	runGoBuild = func(context.Context, string, string, string, string) ([]byte, error) { return nil, nil }

	// handleUIBuild renders one HTML page and puts the verdict in it, so look
	// for the verdict string and only clip when printing a failure: dumping the
	// page hides the assertion message.
	refused := func() bool {
		rec := httptest.NewRecorder()
		handleUIBuild(rec, dashRequest(http.MethodPost, "/ui/build", nil), dir)
		return strings.Contains(rec.Body.String(), "BUILD REFUSED: WORKING TREE HAS UNCOMMITTED CHANGES")
	}
	if refused() {
		t.Fatal("clean tree was refused")
	}
	if !vetCalled {
		t.Fatal("vet did not run on a clean tree")
	}
	vetCalled = false
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module t\n\ngo 1.26\n// edit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if !refused() {
		t.Fatal("uncommitted tree was not refused")
	}
	if vetCalled {
		t.Fatal("vet ran on an uncommitted tree")
	}

	// The cached-version shortcut must not answer "BUILD OK (cached)" for a
	// tree whose edits were never built: the dirty check comes first.
	body := func() string {
		rec := httptest.NewRecorder()
		handleUIBuild(rec, dashRequest(http.MethodPost, "/ui/build", nil), dir)
		return rec.Body.String()
	}
	if err := os.WriteFile(filepath.Join(dir, "release.tag"), []byte("9.9.9\n"), 0644); err != nil {
		t.Fatal(err)
	}
	rel := filepath.Join("dist", "walsy-system1-"+runtime.GOOS+"-"+runtime.GOARCH)
	if err := os.MkdirAll(filepath.Join(dir, "dist"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, rel), []byte("cached"), 0755); err != nil {
		t.Fatal(err)
	}
	// dist/ and release.tag must be committed, or they alone make the tree dirty.
	git("add", "-A")
	git("commit", "-qm", "version")
	head, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	if err := saveInstalledBuildVersion(runtime.GOOS, runtime.GOARCH, buildCacheID("9.9.9", strings.TrimSpace(string(head)))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module t\n\ngo 1.26\n// second edit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := body(); !strings.Contains(got, "WORKING TREE HAS UNCOMMITTED CHANGES") || strings.Contains(got, "cached") {
		t.Fatalf("dirty tree with a matching version was served as cached: %q", got)
	}
	git("checkout", "--", "go.mod")
	if got := body(); !strings.Contains(got, "(version 9.9.9 cached)") {
		t.Fatalf("clean tree with a matching version did not reuse the binary: %q", got)
	}
}
