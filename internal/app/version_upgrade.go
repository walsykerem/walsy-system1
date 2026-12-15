package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Unwired today: nothing outside this file calls upgradePackage, and release.tag
// (0.1.0-fix-9) is the single version source, so the floor below makes the step
// a no-op. Keep as the seam for a future release-driven upgrade.
//
// Repo tags are major.minor.patch[-fix-N] (0.0.1, 0.1.0-fix-9). The requested
// 1.1e has no such format: its trailing letter maps to patch 0 (1.1e = 1.1.0).
// shortcut: letter suffixes are not real prereleases; adopt semver prerelease
// parsing if release.tag ever changes shape.
const versionCleanupFloor = "1.1e"

type parsedVersion struct{ major, minor, patch, fix int }

func parseVersion(s string) (parsedVersion, bool) {
	v := parsedVersion{}
	base, suffix, hasSuffix := strings.Cut(strings.TrimSpace(s), "-")
	fields := strings.Split(base, ".")
	if len(fields) < 2 || len(fields) > 3 {
		return v, false
	}
	nums := [3]int{}
	for i, f := range fields {
		if len(f) > 0 && f[len(f)-1] >= 'a' && f[len(f)-1] <= 'z' {
			f = f[:len(f)-1]
		}
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 {
			return v, false
		}
		nums[i] = n
	}
	v.major, v.minor, v.patch = nums[0], nums[1], nums[2]
	if hasSuffix {
		n, ok := strings.CutPrefix(suffix, "fix-")
		if !ok {
			return v, false
		}
		fix, err := strconv.Atoi(n)
		if err != nil || fix < 0 {
			return v, false
		}
		v.fix = fix
	}
	return v, true
}

func versionLess(a, b parsedVersion) bool {
	if a.major != b.major {
		return a.major < b.major
	}
	if a.minor != b.minor {
		return a.minor < b.minor
	}
	if a.patch != b.patch {
		return a.patch < b.patch
	}
	return a.fix < b.fix
}

// upgradePackage installs target into dir and removes older pkg-* directories
// once target reaches versionCleanupFloor. dir/VERSION records the installed
// version; install writes new package files into its staging directory. A
// failed install leaves the old state untouched.
func upgradePackage(dir, installed, target string, install func(staging string) error) error {
	iv, ok := parseVersion(installed)
	if !ok {
		return fmt.Errorf("invalid installed version %q", installed)
	}
	tv, ok := parseVersion(target)
	if !ok {
		return fmt.Errorf("invalid target version %q", target)
	}
	floor, _ := parseVersion(versionCleanupFloor)
	if versionLess(tv, floor) || !versionLess(iv, tv) {
		return nil
	}
	staged, err := os.MkdirTemp(dir, ".stage-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staged)
	if err := install(staged); err != nil {
		return err
	}
	pkg := filepath.Join(dir, "pkg-"+target)
	// A retry after an interrupted upgrade must not hit ENOTEMPTY on a
	// half-installed target directory.
	if err := os.RemoveAll(pkg); err != nil {
		return err
	}
	if err := os.Rename(staged, pkg); err != nil {
		return err
	}
	// VERSION records which package is live, so it moves before the old
	// packages are deleted: a failed write leaves both packages in place and
	// the retry above makes the upgrade replayable instead of permanently stuck.
	if err := writeVersionAtomic(filepath.Join(dir, "VERSION"), target); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "pkg-") || e.Name() == "pkg-"+target {
			continue
		}
		v, ok := parseVersion(strings.TrimPrefix(e.Name(), "pkg-"))
		if !ok || !versionLess(v, tv) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func writeVersionAtomic(path, target string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".VERSION-")
	if err != nil {
		return err
	}
	if _, err := tmp.WriteString(target + "\n"); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Chmod(tmp.Name(), 0600); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}
