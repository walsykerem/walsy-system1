//go:build !windows

package main

import (
	"os"
	"syscall"
)

const noFollowOpenFlag = syscall.O_NOFOLLOW

func mkfifo(path string, mode os.FileMode) error {
	return syscall.Mkfifo(path, uint32(mode))
}

func hardlinkCount(f *os.File) (uint64, bool) {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return 0, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(st.Nlink), true
}
