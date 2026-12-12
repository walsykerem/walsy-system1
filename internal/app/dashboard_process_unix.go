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

// A reused PID is not an MCP owner. Compare the executable before believing a claim.
func processIsMCP(pid int) bool {
	if !processAlive(pid) {
		return false
	}
	self, err := os.Executable()
	if err != nil {
		return true
	}
	selfName := filepath.Base(self)
	var name string
	if runtime.GOOS == "linux" {
		target, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
		if err != nil {
			return false
		}
		name = filepath.Base(target)
	} else {
		out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "comm=").Output()
		if err != nil {
			return false
		}
		name = filepath.Base(strings.TrimSpace(string(out)))
	}
	return name == selfName
}
