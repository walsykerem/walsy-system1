//go:build windows

package app

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

// os.OpenFile maps the high 12 flag bits to CreateFile FILE_FLAG_* values.
// FILE_FLAG_OPEN_REPARSE_POINT opens a symlink/mount point itself instead of
// following it; the fstat regular-file check at every call site then refuses
// the handle. Keep this in sync with noFollowFlag on Unix.
const noFollowFlag = syscall.FILE_FLAG_OPEN_REPARSE_POINT

const (
	lockfileExclusiveLock   = 0x2
	lockfileFailImmediately = 0x1
	errorLockViolation      = syscall.Errno(33)
)

var (
	kernel32DLL    = syscall.NewLazyDLL("kernel32.dll")
	lockFileExProc = kernel32DLL.NewProc("LockFileEx")
	unlockFileProc = kernel32DLL.NewProc("UnlockFileEx")
)

// lockWindowsFile locks one byte at offset 0. Both callers use the file as a
// token, never as the protected data, so a byte-range lock is enough.
func lockWindowsFile(f *os.File, flags uint32) error {
	var ol syscall.Overlapped
	r, _, err := lockFileExProc.Call(
		uintptr(f.Fd()), uintptr(flags), 0, 1, 0, uintptr(unsafe.Pointer(&ol)),
	)
	if r == 0 {
		return err
	}
	return nil
}

func lockFileExclusive(f *os.File) error {
	return lockWindowsFile(f, lockfileExclusiveLock)
}

func tryLockFileExclusive(f *os.File) error {
	return lockWindowsFile(f, lockfileExclusiveLock|lockfileFailImmediately)
}

func unlockFile(f *os.File) error {
	var ol syscall.Overlapped
	r, _, err := unlockFileProc.Call(
		uintptr(f.Fd()), 0, 1, 0, uintptr(unsafe.Pointer(&ol)),
	)
	if r == 0 {
		return err
	}
	return nil
}

func lockWouldBlock(err error) bool {
	return errors.Is(err, errorLockViolation)
}
