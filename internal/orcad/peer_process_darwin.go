//go:build darwin

package orcad

import (
	"encoding/binary"
	"errors"
	"net"
	"syscall"
	"unsafe"
)

const (
	solLocal              = 0
	localPeerToken        = 6   // LOCAL_PEERTOKEN: the peer's audit_token_t
	sysProcInfo           = 336 // __proc_info
	procInfoPIDInfo       = 2   // PROC_INFO_CALL_PIDINFO
	procPIDRegionPathInfo = 8   // PROC_PIDREGIONPATHINFO
	procPIDPathInfo       = 11  // PROC_PIDPATHINFO
	procPIDUniqIDInfo     = 17  // PROC_PIDUNIQIDENTIFIERINFO
	regionPathInfoSize    = 1272
	uniqIDInfoSize        = 56
	regionAddrOff         = 80
	regionSizeOff         = 88
	regionVnodeOff        = 96
	vnodePathOff          = 152
	maxRegionsToMainImage = 64
)

func procInfo(pid int, flavor int, arg uint64, buf []byte) (int, error) {
	n, _, e := syscall.Syscall6(sysProcInfo, procInfoPIDInfo, uintptr(pid), uintptr(flavor), uintptr(arg), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if e != 0 {
		return 0, e
	}
	return int(n), nil
}

// idVersion is the kernel's p_idversion: a pid reused by another process has another.
func idVersion(pid int) (uint32, error) {
	buf := make([]byte, uniqIDInfoSize)
	if n, err := procInfo(pid, procPIDUniqIDInfo, 0, buf); err != nil || n < 36 {
		return 0, errors.New("no id version for the peer")
	}
	return binary.LittleEndian.Uint32(buf[32:]), nil
}

// mainImage is the file the kernel has mapped first in the process: its main executable.
func mainImage(pid int) (FileID, error) {
	buf := make([]byte, regionPathInfoSize)
	addr := uint64(0)
	for i := 0; i < maxRegionsToMainImage; i++ {
		if _, err := procInfo(pid, procPIDRegionPathInfo, addr, buf); err != nil {
			return FileID{}, err
		}
		vn := buf[regionVnodeOff:]
		if vn[vnodePathOff] != 0 {
			return FileID{Dev: uint64(binary.LittleEndian.Uint32(vn[0:])), Ino: binary.LittleEndian.Uint64(vn[8:])}, nil
		}
		next := binary.LittleEndian.Uint64(buf[regionAddrOff:]) + binary.LittleEndian.Uint64(buf[regionSizeOff:])
		if next <= addr {
			break
		}
		addr = next
	}
	return FileID{}, errors.New("no main image for the peer")
}

func imagePath(pid int) string {
	buf := make([]byte, 4096)
	if _, err := procInfo(pid, procPIDPathInfo, 0, buf); err != nil {
		return ""
	}
	n := 0
	for n < len(buf) && buf[n] != 0 {
		n++
	}
	return string(buf[:n])
}

func localPeerExecutable(conn net.Conn) (string, FileID, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return "", FileID{}, errors.New("not a unix socket")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return "", FileID{}, err
	}
	var token [8]uint32
	var callErr error
	if err := raw.Control(func(fd uintptr) {
		l := uint32(unsafe.Sizeof(token))
		if _, _, e := syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, solLocal, localPeerToken, uintptr(unsafe.Pointer(&token[0])), uintptr(unsafe.Pointer(&l)), 0); e != 0 {
			callErr = e
		}
	}); err != nil {
		return "", FileID{}, err
	}
	if callErr != nil {
		return "", FileID{}, callErr
	}
	pid, want := int(token[5]), token[7] // audit_token_to_pid, audit_token_to_pidversion
	if pid <= 0 {
		return "", FileID{}, errors.New("no peer pid")
	}
	if v, err := idVersion(pid); err != nil || v != want {
		return "", FileID{}, errors.New("the peer process is gone")
	}
	id, err := mainImage(pid)
	if err != nil {
		return "", FileID{}, err
	}
	path := imagePath(pid)
	// The image mapped and the file its path names are one (the main executable, read as one).
	if pathID, err := fileIDOf(path); err != nil || pathID != id {
		return "", FileID{}, errors.New("the peer's image is not the file at its path")
	}
	if v, err := idVersion(pid); err != nil || v != want {
		return "", FileID{}, errors.New("the peer process changed while it was read")
	}
	return path, id, nil
}

func fileIDOf(path string) (FileID, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return FileID{}, err
	}
	return FileID{Dev: uint64(st.Dev), Ino: st.Ino}, nil
}
