//go:build !windows

package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

func processAlive(pid int) bool {
	return pid > 0 && syscall.Kill(pid, 0) == nil
}

func sameExecutable(self, target string) bool {
	target = strings.TrimSpace(target)
	target = strings.TrimSuffix(target, " (deleted)")
	if target == "" || !filepath.IsAbs(target) {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		target = resolved
	}
	if filepath.Clean(self) == filepath.Clean(target) {
		return true
	}
	si, err := os.Stat(self)
	if err != nil {
		return false
	}
	ti, err := os.Stat(target)
	return err == nil && os.SameFile(si, ti)
}

// A reused PID is not an MCP owner. Compare the executable before believing a claim.
func processIsMCP(pid int) bool {
	if !processAlive(pid) {
		return false
	}
	self, err := os.Executable()
	if err != nil {
		return true
	}
	var target string
	if runtime.GOOS == "linux" {
		target, err = os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
		if err != nil {
			return false
		}
	} else {
		out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "comm=").Output()
		if err != nil {
			return false
		}
		target = strings.TrimSpace(string(out))
	}
	return sameExecutable(self, target)
}
