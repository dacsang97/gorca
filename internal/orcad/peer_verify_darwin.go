//go:build darwin

package orcad

import (
	"fmt"

	"golang.org/x/sys/unix"
)

func sameUserPeerPID(fd int) (int, error) {
	cred, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil {
		return 0, fmt.Errorf("LOCAL_PEERCRED failed: %w", err)
	}
	if err := verifyPeerUID(cred.Uid); err != nil {
		return 0, err
	}
	pid, err := unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	if err != nil {
		return 0, fmt.Errorf("LOCAL_PEERPID failed: %w", err)
	}
	return pid, nil
}
