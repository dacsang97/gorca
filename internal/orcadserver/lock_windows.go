package orcadserver

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func acquireRuntimeLock(root string) (*os.File, error) {
	lock, err := os.OpenFile(filepath.Join(root, ".runtime.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := windows.LockFileEx(windows.Handle(lock.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, new(windows.Overlapped)); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}
