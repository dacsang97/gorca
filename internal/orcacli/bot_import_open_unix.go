//go:build !windows

package orcacli

import (
	"os"
	"syscall"
)

// openNoFollow opens a file, refusing a link in its last part.
func openNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}
