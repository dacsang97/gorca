package orcadserver

import (
	"os"
	"syscall"
)

// changeStamp: see desktop_ctime_darwin.go.
func changeStamp(fi os.FileInfo) (ino uint64, ctimeNs int64) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Ino, st.Ctim.Nano()
	}
	return 0, 0
}
