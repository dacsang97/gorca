//go:build linux

package orcad

import (
	"fmt"

	"golang.org/x/sys/unix"
)

func sameUserPeerPID(fd int) (int, error) {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return 0, fmt.Errorf("SO_PEERCRED failed: %w", err)
	}
	if err := verifyPeerUID(cred.Uid); err != nil {
		return 0, err
	}
	return int(cred.Pid), nil
}
