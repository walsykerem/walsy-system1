//go:build windows

package app

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const processQueryLimitedInformation = 0x1000

var queryFullProcessImageNameW = syscall.NewLazyDLL("kernel32.dll").NewProc("QueryFullProcessImageNameW")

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

func processImagePath(pid int) (string, bool) {
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return "", false
	}
	defer syscall.CloseHandle(h)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	r, _, _ := queryFullProcessImageNameW.Call(uintptr(h), 0,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r == 0 || size == 0 {
		return "", false
	}
	return syscall.UTF16ToString(buf[:size]), true
}

func sameExecutable(self, target string) bool {
	target = strings.TrimPrefix(target, `\\?\`)
	self = strings.TrimPrefix(self, `\\?\`)
	if target == "" || !filepath.IsAbs(target) {
		return false
	}
	if strings.EqualFold(filepath.Clean(self), filepath.Clean(target)) {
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
	target, ok := processImagePath(pid)
	if !ok {
		return false
	}
	return sameExecutable(self, target)
}
