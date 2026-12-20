//go:build !windows

package orcad

import (
	"fmt"
	"os"
	"syscall"
)

func fileIDOfStat(fi os.FileInfo) (FileID, error) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return FileID{}, fmt.Errorf("orcad: no file identity for %s", fi.Name())
	}
	return FileID{Dev: uint64(st.Dev), Ino: uint64(st.Ino)}, nil //nolint:unconvert // Dev is int32 on darwin
}

func fileIDOfOpen(f *os.File) (FileID, error) {
	fi, err := f.Stat()
	if err != nil {
		return FileID{}, err
	}
	return fileIDOfStat(fi)
}
