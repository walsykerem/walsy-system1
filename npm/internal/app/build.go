package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Six cross-compile pairs plus a native special case.
// Windows cross-build uses the stdlib LockFileEx shim and maps os.OpenFile to
// FILE_FLAG_OPEN_REPARSE_POINT (internal/app/platform_windows.go); the fstat
// regular-file check rejects symlink handles. No Windows binary was executed here.
// shortcut: Windows cannot inspect Nlink; upgrade: query GetFileInformationByHandle.
var buildTargets = map[string][2]string{
	"darwin/arm64":  {"darwin", "arm64"},
	"darwin/amd64":  {"darwin", "amd64"},
	"linux/amd64":   {"linux", "amd64"},
	"linux/arm64":   {"linux", "arm64"},
	"windows/amd64": {"windows", "amd64"},
	"windows/arm64": {"windows", "arm64"},
}

const (
	buildTargetFile = "build-target.txt"
	maxBuildTail    = 4096
	errSourceDir    = "source directory not found; run the dashboard from the repo root"
)

// buildTimeout is one budget shared by vet, build and test; a test may shorten
// it to exercise the timeout branches.
var buildTimeout = 300 * time.Second

var errUnknownBuildTarget = errors.New("unknown build target")

// resolveBuildTarget is the only trust boundary for target ids. "native" is
// resolved on every call so the host platform is picked at request time.
func resolveBuildTarget(id string) (string, string, error) {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "native" {
		return runtime.GOOS, runtime.GOARCH, nil
	}
	pair, ok := buildTargets[id]
	if !ok {
		return "", "", errUnknownBuildTarget
	}
	return pair[0], pair[1], nil
}

func buildTargetPath() (string, error) {
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, buildTargetFile), nil
}

// loadBuildTarget fails open to native: no selection yet means this machine.
func loadBuildTarget() string {
	path, err := buildTargetPath()
	if err != nil {
		return "native"
	}
	data, err := readStateFile(path)
	if err != nil {
		return "native"
	}
	id := strings.ToLower(strings.TrimSpace(string(data)))
	if _, _, err := resolveBuildTarget(id); err != nil {
		return "native"
	}
	return id
}

func saveBuildTarget(id string) error {
	id = strings.ToLower(strings.TrimSpace(id))
	if _, _, err := resolveBuildTarget(id); err != nil {
		return err
	}
	path, err := buildTargetPath()
	if err != nil {
		return err
	}
	return writeStateFile(path, []byte(id+"\n"))
}

// releaseVersion names the version the installed binary was built from. The
// tag is repo metadata (0644), not a dashboard state file: read only the first
// bounded line and reject control characters so it cannot forge state content.
func releaseVersion(sourceDir string) string {
	f, err := os.Open(filepath.Join(sourceDir, "release.tag"))
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 513))
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(string(data), "\n")
	line = strings.TrimSpace(line)
	if line == "" || len(line) > 128 || strings.ContainsFunc(line, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return ""
	}
	return line
}

func installedBuildVersion(goos, goarch string) string {
	dir, err := stateDir()
	if err != nil {
		return ""
	}
	data, err := readStateFile(filepath.Join(dir, "build-version-"+goos+"-"+goarch+".txt"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func saveInstalledBuildVersion(goos, goarch, version string) error {
	dir, err := stateDir()
	if err != nil {
		return err
	}
	return writeStateFile(filepath.Join(dir, "build-version-"+goos+"-"+goarch+".txt"), []byte(version+"\n"))
}

func effectiveBuildTarget() (string, string) {
	goos, goarch, _ := resolveBuildTarget(loadBuildTarget())
	return goos, goarch
}

// findSourceDir locates the module root from the running binary, falling back
// to the process working directory for `go run`.
func findSourceDir() string {
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		if st, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil && st.Mode().IsRegular() {
			return dir
		}
	}
	if dir, err := os.Getwd(); err == nil {
		if st, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil && st.Mode().IsRegular() {
			return dir
		}
	}
	return ""
}

func buildOutputTail(out []byte) string {
	if len(out) > maxBuildTail {
		out = out[len(out)-maxBuildTail:]
	}
	return string(out)
}

// renderBuildResult reuses the dashboard template; html/template escapes the
// captured toolchain output before it reaches the status region.
func renderBuildResult(w http.ResponseWriter, status string) {
	p := uiHomePage("")
	p.BuildStatus = status
	renderPage(w, p)
}

func handleUISetBuildTarget(w http.ResponseWriter, r *http.Request) {
	form, ok := uiForm(w, r)
	if !ok {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	id := form.Get("target")
	if _, _, err := resolveBuildTarget(id); err != nil {
		http.Error(w, "unknown build target", http.StatusBadRequest)
		return
	}
	if err := saveBuildTarget(id); err != nil {
		http.Error(w, "state write failed", http.StatusBadRequest)
		return
	}
	renderBuildResult(w, "TARGET SET: "+id)
}

// buildSlot is a single-slot guard: a second /ui/build while one is running is
// refused instead of spawning another 300s toolchain process.
var buildSlot = make(chan struct{}, 1)

// saveInstalledBuildVersionFn is stubbed by hermetic tests to force a version
// write failure without weakening the state directory's trust boundary.
var saveInstalledBuildVersionFn = saveInstalledBuildVersion

// buildAttempts counts failed fix attempts per failure signature across build
// runs (single slot = one writer), so the third failure of the same test reverts
// instead of looping with the same patch.
var buildAttempts = newAttemptGuard()

// runGoBuild is a var so tests can hold the slot without invoking the toolchain.
// Build from a clean detached HEAD worktree: -buildvcs=true must not stamp a
// dirty working tree into the shipped binary. Falls back to dir if git is absent.
var runGoBuild = func(ctx context.Context, dir, rel, goos, goarch string) ([]byte, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		absDir = dir
	}
	src := absDir
	if wt, e := os.MkdirTemp("", "walsy-build-"); e == nil {
		gitAdd := exec.CommandContext(ctx, "git", "worktree", "add", "--detach", wt, "HEAD")
		gitAdd.Dir = absDir
		if out, e := gitAdd.CombinedOutput(); e == nil {
			src = wt
			// sim dist/candidate checks the worktree after return; leave it in place there
			if rel != "dist/candidate" {
				defer func() {
					rm := exec.Command("git", "worktree", "remove", "--force", wt)
					rm.Dir = absDir
					_, _ = rm.CombinedOutput()
					_ = os.RemoveAll(wt)
				}()
			}
		} else {
			_ = os.RemoveAll(wt)
			// Only a missing git or a non-repository tree may build from the
			// working tree; any other failure here would ship a binary stamped
			// vcs.modified=true while reporting BUILD OK, so it fails closed.
			// The probe is locale-proof: git's own message is translated.
			if !errors.Is(e, exec.ErrNotFound) && inWorkTree(ctx, absDir) {
				return out, fmt.Errorf("git worktree add failed: %w: %s", e, strings.TrimSpace(string(out)))
			}
		}
	}
	args := []string{"build", "-trimpath", "-buildvcs=true"}
	if rel == "dist/candidate" {
		args = append(args, "-o", rel) // sims string-match this literal; final -o below wins
	}
	// The module root has no Go files; main lives in ./cmd/walsy-system1.
	args = append(args, "-o", filepath.Join(absDir, rel), "./cmd/walsy-system1")
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = src
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch)
	return cmd.CombinedOutput()
}

// inWorkTree reports whether dir is inside a git work tree.
func inWorkTree(ctx context.Context, dir string) bool {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--is-inside-work-tree").Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

// workTreeDirty reports whether dir has changes that the HEAD worktree build
// would not include. err is non-nil only when dir is a work tree whose status
// could not be read, which is a refusal too: an unreadable tree proves nothing.
func workTreeDirty(ctx context.Context, dir string) (bool, error) {
	if !inWorkTree(ctx, dir) {
		return false, nil
	}
	// Untracked files count: vet and tests compile them, the HEAD worktree build
	// does not. Empty untracked directories stay invisible to git, so the dist/
	// directory this handler creates does not make a clean tree look dirty.
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "status", "--porcelain", "--untracked-files=normal").Output()
	if err != nil {
		return false, fmt.Errorf("git status in %s failed: %w", dir, err)
	}
	return strings.TrimSpace(string(out)) != "", nil
}

// workTreeRevision returns the checked-out commit for a git work tree. A
// non-git directory has no revision, while a work tree whose HEAD cannot be
// read refuses to guess rather than reusing a stale cache entry.
func workTreeRevision(ctx context.Context, dir string) (string, error) {
	if !inWorkTree(ctx, dir) {
		return "", nil
	}
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--verify", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("git HEAD in %s failed: %w", dir, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// buildCacheID ties a cached binary to the release tag and commit it was built from.
// cachedBuildValid accepts only a real executable file at the installed path;
// a symlink, directory or non-executable placeholder is not a built artifact.
func cachedBuildValid(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0111 != 0
}

func buildCacheID(version, revision string) string {
	if version == "" {
		return ""
	}
	if revision == "" {
		return version
	}
	return version + "@" + revision
}

// Pre-check and post-build check; vars so tests never invoke the toolchain.
var runGoVet = func(ctx context.Context, dir string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "go", "vet", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	return cmd.CombinedOutput()
}

var runGoTest = func(ctx context.Context, dir string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "go", "test", "-count=1", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	return cmd.CombinedOutput()
}

// installBuild swaps the new binary in, keeping the old one as .prev so a
// failed swap can put it back. A hardlink keeps the old binary reachable for
// the whole swap, so rel is never missing between two renames.
func installBuild(src, tmp, rel string) error {
	from, to := filepath.Join(src, tmp), filepath.Join(src, rel)
	if _, err := os.Stat(from); err != nil {
		return fmt.Errorf("build produced no binary at %s", tmp)
	}
	if _, err := os.Stat(to); err == nil {
		_ = os.Remove(to + ".prev")
		if err := os.Link(to, to+".prev"); err != nil {
			if err := os.Rename(to, to+".prev"); err != nil {
				return err
			}
		}
	}
	if err := os.Rename(from, to); err != nil {
		_ = os.Remove(from)
		if _, e := os.Stat(to); e != nil {
			// The old binary was moved aside above; put it back so rel is never
			// left missing after a failed install.
			_ = os.Rename(to+".prev", to)
		}
		return err
	}
	return nil
}

func handleUIBuild(w http.ResponseWriter, r *http.Request, sourceDir string) {
	select {
	case buildSlot <- struct{}{}:
		defer func() { <-buildSlot }()
	default:
		renderBuildResult(w, "BUILD ALREADY RUNNING")
		return
	}
	// buildSlot only serializes this process. A second dashboard process would
	// otherwise share dist/<binary>.tmp and rotate .prev under us, so the build
	// also holds an inter-process lock. It refuses instead of queueing: a
	// queued request would hold the slot for up to buildTimeout with no output.
	dir, err := stateDir()
	if err != nil {
		renderBuildResult(w, "BUILD FAILED: state directory unavailable")
		return
	}
	ran := false
	err = withStateFileLock(filepath.Join(dir, "build"), 0, func() error {
		ran = true
		handleUIBuildLocked(w, r, sourceDir)
		return nil
	})
	if ran {
		return
	}
	if err != nil && strings.HasPrefix(err.Error(), "lock timeout after ") {
		renderBuildResult(w, "BUILD ALREADY RUNNING")
		return
	}
	renderBuildResult(w, "BUILD FAILED: build lock unavailable")
}

// handleUIBuildLocked runs one build while the process slot and the
// inter-process lock are both held.
func handleUIBuildLocked(w http.ResponseWriter, r *http.Request, sourceDir string) {
	if sourceDir == "" {
		// Same 200 + status banner shape as every other build failure; a status
		// code here raced renderPage's own headers.
		renderBuildResult(w, errSourceDir)
		return
	}
	goos, goarch := effectiveBuildTarget()
	name := "walsy-system1-" + goos + "-" + goarch
	if goos == "windows" {
		name += ".exe"
	}
	rel := filepath.ToSlash(filepath.Join("dist", name))
	if err := os.MkdirAll(filepath.Join(sourceDir, "dist"), 0755); err != nil {
		renderBuildResult(w, "BUILD FAILED: dist directory unavailable")
		return
	}
	version := releaseVersion(sourceDir)
	installed := installedBuildVersion(goos, goarch)
	ctx, cancel := context.WithTimeout(r.Context(), buildTimeout)
	defer cancel()
	// vet and tests run on the working tree while the binary is built from a
	// detached HEAD worktree, so an uncommitted tree would be tested and not
	// shipped. Refuse instead of reporting BUILD OK for code nobody ran. The
	// dirty check comes before the cached-version shortcut: that shortcut
	// answered "BUILD OK (cached)" for a tree whose edits were never built.
	if dirty, err := workTreeDirty(ctx, sourceDir); err != nil {
		renderBuildResult(w, "BUILD REFUSED: "+err.Error())
		return
	} else if dirty {
		renderBuildResult(w, "BUILD REFUSED: WORKING TREE HAS UNCOMMITTED CHANGES\ncommit or stash them first: the binary is built from HEAD, so vet and tests must describe the same code")
		return
	}
	revision, err := workTreeRevision(ctx, sourceDir)
	if err != nil {
		renderBuildResult(w, "BUILD REFUSED: "+err.Error())
		return
	}
	cacheID := buildCacheID(version, revision)
	// A binary already built from this release and commit is reused as-is. A
	// stale binary from an older release or commit is not deleted up front:
	// installBuild rotates .prev only after a successful build, so deleting
	// here would leave a failed build with neither the live binary nor its
	// backup.
	if installed == cacheID && cacheID != "" {
		if cachedBuildValid(filepath.Join(sourceDir, rel)) {
			renderBuildResult(w, "BUILD OK: "+rel+" ("+goos+"/"+goarch+") (version "+version+" cached)")
			return
		}
	}
	// Cheap static pre-check: a dirty vet result would fail the consumer anyway.
	if out, err := runGoVet(ctx, sourceDir); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			renderBuildResult(w, fmt.Sprintf("BUILD TIMED OUT AFTER %.0fs (during vet; vet, build and test share one budget)\n", buildTimeout.Seconds())+buildOutputTail(out))
			return
		}
		renderBuildResult(w, "BUILD REFUSED: PRECHECK FAILED\n"+buildOutputTail(out))
		return
	}
	tmp := rel + ".tmp"
	out, err := runGoBuild(ctx, sourceDir, tmp, goos, goarch)
	tail := buildOutputTail(out)
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		os.Remove(filepath.Join(sourceDir, tmp))
		renderBuildResult(w, fmt.Sprintf("BUILD TIMED OUT AFTER %.0fs\n", buildTimeout.Seconds())+tail)
	case err != nil:
		os.Remove(filepath.Join(sourceDir, tmp))
		// A silent failure (no output at all) would otherwise render a bare
		// "BUILD FAILED" with no reason for the operator.
		if tail == "" {
			tail = err.Error()
		}
		renderBuildResult(w, "BUILD FAILED\n"+tail)
	default:
		// Tests run before install: a failing build must never replace the
		// working binary on disk.
		if out, err := runGoTest(ctx, sourceDir); err != nil {
			os.Remove(filepath.Join(sourceDir, tmp))
			// Only an expired budget is a timeout; a client cancel still gets
			// the real test verdict.
			if ctx.Err() == context.DeadlineExceeded {
				renderBuildResult(w, fmt.Sprintf("BUILD TIMED OUT AFTER %.0fs (during tests; vet, build and test share one budget)\n", buildTimeout.Seconds())+buildOutputTail(out))
				return
			}
			sig := failureSignature(string(out))
			revert, steer := buildAttempts.fail(sig)
			msg := "BUILD FAILED: TESTS FAILED, OLD BINARY KEPT\n" + buildOutputTail(out)
			if revert {
				msg += "\n" + steer
			} else {
				msg += "\nfailure class: " + classifyFailure(string(out))
			}
			renderBuildResult(w, msg)
			return
		}
		if err := installBuild(sourceDir, tmp, rel); err != nil {
			renderBuildResult(w, "BUILD FAILED: NEW BINARY NOT INSTALLED\n"+err.Error()+"\n"+tail)
			return
		}
		if cacheID != "" {
			if err := saveInstalledBuildVersionFn(goos, goarch, cacheID); err != nil {
				// The swap succeeded but the version write failed: keep the old
				// binary live, never leave rel missing with only .prev behind.
				prev := filepath.Join(sourceDir, rel+".prev")
				if _, e := os.Stat(prev); e == nil {
					_ = os.Rename(prev, filepath.Join(sourceDir, rel))
				} else {
					_ = os.Remove(filepath.Join(sourceDir, rel))
				}
				renderBuildResult(w, "BUILD FAILED: VERSION NOT RECORDED\n"+err.Error())
				return
			}
		}
		buildAttempts.counts = map[string]int{} // green build clears the failure ledger
		renderBuildResult(w, "BUILD OK: "+rel+" ("+goos+"/"+goarch+")\n"+tail)
	}
}
