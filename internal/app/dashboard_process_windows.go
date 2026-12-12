//go:build windows

package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	event, err := syscall.WaitForSingleObject(h, 0)
	return err == nil && event == syscall.WAIT_TIMEOUT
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
	out, err := exec.Command("tasklist", "/FI", "PID eq "+strconv.Itoa(pid), "/NH", "/FO", "CSV").Output()
	if err != nil {
		return false
	}
	line := strings.TrimSpace(string(out))
	if line == "" {
		return false
	}
	name := strings.Trim(strings.Split(line, `","`)[0], `"`)
	return strings.EqualFold(name, filepath.Base(self))
}
