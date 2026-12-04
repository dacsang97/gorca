//go:build linux

package orcad

import (
	"context"
	"fmt"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

func dialVerifiedLocalEndpoint(ctx context.Context, socketPath string, expected PeerExpectation) (net.Conn, error) {
	if err := ValidateUnixSocketPath(socketPath); err != nil {
		return nil, err
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return nil, err
	}
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		_ = conn.Close()
		return nil, &PeerIdentityMismatchError{Reason: "not a UnixConn"}
	}
	rawConn, err := unixConn.SyscallConn()
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	var verifyErr error
	ctrlErr := rawConn.Control(func(fd uintptr) {
		ucred, err := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if err != nil {
			verifyErr = fmt.Errorf("SO_PEERCRED failed: %w", err)
			return
		}
		wantUID := uint32(os.Getuid())
		if ucred.Uid != wantUID {
			verifyErr = &PeerIdentityMismatchError{
				Reason: fmt.Sprintf("peer uid=%d does not match current uid=%d", ucred.Uid, wantUID),
			}
			return
		}
		peerPID := int(ucred.Pid)
		if expected.PID > 0 && peerPID != expected.PID {
			verifyErr = &PeerIdentityMismatchError{
				Reason: fmt.Sprintf("peer pid=%d does not match expected pid=%d", peerPID, expected.PID),
			}
			return
		}
		if expected.StartedAtMS > 0 && peerPID > 0 {
			if actualMS, ok := ProcessStartTimeMS(peerPID); !ok || !StartTimesWithinTolerance(actualMS, expected.StartedAtMS) {
				verifyErr = &PeerIdentityMismatchError{
					Reason: fmt.Sprintf("peer pid=%d creation time %d does not match expected %d", peerPID, actualMS, expected.StartedAtMS),
				}
				return
			}
		}
	})
	if ctrlErr != nil {
		_ = conn.Close()
		return nil, ctrlErr
	}
	if verifyErr != nil {
		_ = conn.Close()
		return nil, verifyErr
	}
	return conn, nil
}
