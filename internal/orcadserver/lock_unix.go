//go:build !windows

package orcadserver

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func acquireRuntimeLock(root string) (*os.File, error) {
	fd, err := unix.Open(filepath.Join(root, ".runtime.lock"), unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_CREAT|unix.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	lock := os.NewFile(uintptr(fd), ".runtime.lock")
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}
