//go:build !unix

package orcadserver

import (
	"errors"
	"os"
)

// openNoFollow opens a file read-only after checking it is not a symlink or reparse point.
func openNoFollow(path string) (*os.File, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if st.Mode()&os.ModeSymlink != 0 || st.Mode()&os.ModeIrregular != 0 {
		return nil, errors.New("bot_home_symlink")
	}
	return os.Open(path)
}
