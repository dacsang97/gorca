//go:build !darwin && !linux

package orcadserver

import "os"

// changeStamp: no inode-change time here (the macOS bundle check does not apply).
func changeStamp(fi os.FileInfo) (ino uint64, ctimeNs int64) { return 0, fi.ModTime().UnixNano() }
