//go:build darwin

package orcad

import (
	"errors"
	"net"
	"syscall"
	"unsafe"
)

const (
	solLocal        = 0
	localPeerToken  = 6   // LOCAL_PEERTOKEN: the peer's audit_token_t
	sysProcInfo     = 336 // __proc_info
	procInfoPIDInfo = 2   // PROC_INFO_CALL_PIDINFO
	procPIDPathInfo = 11  // PROC_PIDPATHINFO (what proc_pidpath reads)
)

func localPeerPID(conn net.Conn) (int, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return 0, errors.New("not a unix socket")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var token [8]uint32
	var callErr error
	if err := raw.Control(func(fd uintptr) {
		l := uint32(unsafe.Sizeof(token))
		if _, _, e := syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, solLocal, localPeerToken, uintptr(unsafe.Pointer(&token[0])), uintptr(unsafe.Pointer(&l)), 0); e != 0 {
			callErr = e
		}
	}); err != nil {
		return 0, err
	}
	if callErr != nil {
		return 0, callErr
	}
	pid := int(token[5]) // audit_token_to_pid
	if pid <= 0 {
		return 0, errors.New("no peer pid")
	}
	return pid, nil
}

func processImagePath(pid int) (string, error) {
	buf := make([]byte, 4096) // PROC_PIDPATHINFO_MAXSIZE
	if _, _, e := syscall.Syscall6(sysProcInfo, procInfoPIDInfo, uintptr(pid), procPIDPathInfo, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); e != 0 {
		return "", e
	}
	n := 0
	for n < len(buf) && buf[n] != 0 {
		n++
	}
	if n == 0 {
		return "", errors.New("no path for the peer process")
	}
	return string(buf[:n]), nil
}
