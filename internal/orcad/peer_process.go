package orcad

import (
	"errors"
	"net"
	"os"
	"time"
)

// LocalPeerExecutable is the executable file of the process on the other end of an accepted
// local socket or named pipe, read once, at accept: the kernel's view of the peer (an audit token
// or credentials, never anything the peer sends), then that process's image path. The peer must
// have started before the accept and stayed the same process while its path was read, so a pid
// reused in between is not taken for it.
func LocalPeerExecutable(conn net.Conn) (string, os.FileInfo, error) {
	accepted := time.Now().UnixMilli()
	pid, err := localPeerPID(conn)
	if err != nil {
		return "", nil, err
	}
	before, ok := ProcessStartTimeMS(pid)
	if !ok || before > accepted+1000 {
		return "", nil, errors.New("the peer process is gone or newer than its connection")
	}
	path, err := processImagePath(pid)
	if err != nil {
		return "", nil, err
	}
	after, ok := ProcessStartTimeMS(pid)
	if !ok || after != before {
		return "", nil, errors.New("the peer process changed while it was read")
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", nil, err
	}
	return path, info, nil
}
