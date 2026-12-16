//go:build linux

package orcad

import (
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// soPeerPidfd is SO_PEERPIDFD (Linux 6.5+): the peer's pidfd, when the kernel has one.
const soPeerPidfd = 77

func localPeerExecutable(conn net.Conn) (string, FileID, error) {
	accepted := time.Now().UnixMilli()
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return "", FileID{}, errors.New("not a unix socket")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return "", FileID{}, err
	}
	var cred *unix.Ucred
	pidfd := -1
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if p, err := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, soPeerPidfd); err == nil {
			pidfd = p
		}
	}); err != nil {
		return "", FileID{}, err
	}
	if credErr != nil {
		return "", FileID{}, credErr
	}
	if pidfd >= 0 {
		defer unix.Close(pidfd)
	}
	pid := int(cred.Pid)
	if pidfd < 0 {
		if start, ok := ProcessStartTimeMS(pid); !ok || start >= accepted {
			return "", FileID{}, errors.New("the peer process is gone or newer than its connection")
		}
	}
	exe := fmt.Sprintf("/proc/%d/exe", pid)
	path, _ := os.Readlink(exe)
	var st syscall.Stat_t
	if err := syscall.Stat(exe, &st); err != nil { // the running image's inode, whatever its path holds now
		return "", FileID{}, err
	}
	if pidfd >= 0 {
		if err := unix.PidfdSendSignal(pidfd, 0, nil, 0); err != nil {
			return "", FileID{}, errors.New("the peer process changed while it was read")
		}
	}
	return path, FileID{Dev: uint64(st.Dev), Ino: st.Ino}, nil
}

func fileIDOf(path string) (FileID, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return FileID{}, err
	}
	return FileID{Dev: uint64(st.Dev), Ino: st.Ino}, nil
}
