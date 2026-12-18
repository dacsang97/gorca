//go:build windows

package orcacli

import (
	"errors"
	"os"
)

// openNoFollow opens a file, refusing a link in its last part (checked just before; the caller
// then confirms the opened file is the one it checked).
func openNoFollow(path string) (*os.File, error) {
	if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("a link")
	}
	return os.Open(path)
}
