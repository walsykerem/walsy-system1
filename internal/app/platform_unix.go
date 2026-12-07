//go:build !windows

package app

import (
	"errors"
	"os"
	"syscall"
)

// noFollowFlag keeps the Unix open semantics byte-for-byte: the open itself
// refuses a symlink planted between the caller's Lstat and the open.
const noFollowFlag = syscall.O_NOFOLLOW

func lockFileExclusive(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
}

func tryLockFileExclusive(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func unlockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}

func lockWouldBlock(err error) bool {
	return errors.Is(err, syscall.EWOULDBLOCK)
}
