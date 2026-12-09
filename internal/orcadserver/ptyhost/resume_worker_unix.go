//go:build darwin || linux

package ptyhost

import (
	"os"
	"syscall"
)

const resumeReadFlags = syscall.O_NOFOLLOW | syscall.O_NONBLOCK

func resumeOwnedFile(info os.FileInfo, uid int) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == uid && (!info.Mode().IsRegular() || stat.Nlink == 1)
}
