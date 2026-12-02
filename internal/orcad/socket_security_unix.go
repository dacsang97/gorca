//go:build !windows

package orcad

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// ValidateUnixSocketPath checks that socketPath and its parent directory are owned by
// the current user, not symlinks, and have restrictive permissions (0700 dir, 0600 socket).
func ValidateUnixSocketPath(socketPath string) error {
	if socketPath == "" {
		return errors.New("orcad: empty unix socket path")
	}
	uid := uint32(os.Getuid())
	parentDir := filepath.Dir(socketPath)
	dirInfo, err := os.Lstat(parentDir)
	if err != nil {
		return fmt.Errorf("orcad: lstat socket parent dir: %w", err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("orcad: socket parent dir %q must not be a symlink", parentDir)
	}
	if !dirInfo.IsDir() {
		return fmt.Errorf("orcad: socket parent %q is not a directory", parentDir)
	}
	if st, ok := dirInfo.Sys().(*syscall.Stat_t); ok && st.Uid != uid {
		return fmt.Errorf("orcad: socket parent dir %q owned by uid %d, want %d", parentDir, st.Uid, uid)
	}
	if dirInfo.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("orcad: socket parent dir %q has insecure permissions %04o (want 0700)", parentDir, dirInfo.Mode().Perm())
	}

	sockInfo, err := os.Lstat(socketPath)
	if err != nil {
		return fmt.Errorf("orcad: lstat socket %q: %w", socketPath, err)
	}
	if sockInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("orcad: socket %q must not be a symlink", socketPath)
	}
	if sockInfo.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("orcad: %q is not a unix socket", socketPath)
	}
	if st, ok := sockInfo.Sys().(*syscall.Stat_t); ok && st.Uid != uid {
		return fmt.Errorf("orcad: socket %q owned by uid %d, want %d", socketPath, st.Uid, uid)
	}
	if sockInfo.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("orcad: socket %q has insecure permissions %04o (want 0600)", socketPath, sockInfo.Mode().Perm())
	}
	return nil
}

func signalTerminate(p *os.Process) error {
	return p.Signal(syscall.SIGTERM)
}
