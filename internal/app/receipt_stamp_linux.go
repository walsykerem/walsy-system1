//go:build linux

package app

import (
	"os"
	"syscall"
)

func receiptFileChangeNS(fi os.FileInfo) (int64, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Ctim.Sec*1_000_000_000 + st.Ctim.Nsec, true
}
