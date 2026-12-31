//go:build !windows

package orcad

import (
	"errors"
	"syscall"
)

// IsDiskFull reports whether err means the volume, or the user's quota on it, has no room left.
func IsDiskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}
