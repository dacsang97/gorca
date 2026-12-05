//go:build !windows

package agenthooks

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func validatePrivateDiscoveryFile(path string) error {
	uid := uint32(os.Getuid())
	parent := filepath.Dir(path)
	dirInfo, err := os.Lstat(parent)
	if err != nil {
		return fmt.Errorf("agenthooks: lstat discovery dir: %w", err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return fmt.Errorf("agenthooks: discovery parent %q must be a non-symlink directory", parent)
	}
	if st, ok := dirInfo.Sys().(*syscall.Stat_t); ok && st.Uid != uid {
		return fmt.Errorf("agenthooks: discovery parent %q owned by uid %d, want %d", parent, st.Uid, uid)
	}
	if dirInfo.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("agenthooks: discovery parent %q has insecure mode %04o", parent, dirInfo.Mode().Perm())
	}

	fi, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("agenthooks: lstat discovery file: %w", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return fmt.Errorf("agenthooks: discovery file %q must be a regular non-symlink file", path)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Uid != uid {
		return fmt.Errorf("agenthooks: discovery file %q owned by uid %d, want %d", path, st.Uid, uid)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("agenthooks: discovery file %q has insecure mode %04o", path, fi.Mode().Perm())
	}
	return nil
}
