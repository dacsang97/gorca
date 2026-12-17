package orcadserver

import (
	"os"
	"syscall"
)

// changeStamp is the file's inode and inode-change time: unlike the modification time, no
// program can set it back (touch -r), so it moves with every change to the file or folder.
func changeStamp(fi os.FileInfo) (ino uint64, ctimeNs int64) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Ino, st.Ctimespec.Nano()
	}
	return 0, 0
}
