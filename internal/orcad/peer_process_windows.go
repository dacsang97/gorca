//go:build windows

package orcad

import (
	"errors"
	"net"
	"time"

	"golang.org/x/sys/windows"
)

func localPeerExecutable(conn net.Conn) (string, FileID, error) {
	accepted := time.Now()
	f, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return "", FileID{}, errors.New("not a named pipe")
	}
	var pid uint32
	if err := windows.GetNamedPipeClientProcessId(windows.Handle(f.Fd()), &pid); err != nil {
		return "", FileID{}, err
	}
	// Held open while it is read: the pid can't be reused meanwhile.
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return "", FileID{}, err
	}
	defer windows.CloseHandle(h)
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil || creation.Nanoseconds() >= accepted.UnixNano() {
		return "", FileID{}, errors.New("the peer process is newer than its connection")
	}
	// Whether it still runs is asked of the process: its exit time is undefined until it exits.
	if ev, err := windows.WaitForSingleObject(h, 0); err != nil || ev != uint32(windows.WAIT_TIMEOUT) {
		return "", FileID{}, errors.New("the peer process is gone")
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return "", FileID{}, err
	}
	path := windows.UTF16ToString(buf[:n])
	id, err := fileIDOf(path)
	return path, id, err
}

func fileIDOf(path string) (FileID, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return FileID{}, err
	}
	h, err := windows.CreateFile(p, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return FileID{}, err
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return FileID{}, err
	}
	return FileID{Dev: uint64(info.VolumeSerialNumber), Ino: uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)}, nil
}
