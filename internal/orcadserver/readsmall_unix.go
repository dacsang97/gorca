//go:build !windows

package orcadserver

import (
	"os"
	"syscall"
)

// openRegularNoFollow opens path for reading only if it is a regular file: a link is not followed
// and a FIFO or device never blocks the open.
func openRegularNoFollow(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, os.ErrInvalid
	}
	return f, nil
}
