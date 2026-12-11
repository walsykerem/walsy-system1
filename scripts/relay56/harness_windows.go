//go:build windows

package main

import (
	"errors"
	"os"
	"syscall"
)

// os.OpenFile maps the high 12 bits of flag to CreateFile FILE_FLAG_* values;
// this opens a reparse point itself instead of following it, and the caller's
// fstat regular-file check rejects it.
const noFollowOpenFlag = syscall.FILE_FLAG_OPEN_REPARSE_POINT

func mkfifo(path string, mode os.FileMode) error {
	return errors.New("mkfifo unsupported on Windows")
}

func hardlinkCount(f *os.File) (uint64, bool) {
	return 0, false
}
