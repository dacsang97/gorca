//go:build unix

package orcadserver

import (
	"os"
	"syscall"
)

// openNoFollow opens a file read-only and fails if its last component is a symlink.
func openNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}
