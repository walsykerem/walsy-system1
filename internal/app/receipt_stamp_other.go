//go:build !darwin && !linux

package app

import "os"

func receiptFileChangeNS(fi os.FileInfo) (int64, bool) {
	return 0, false
}
