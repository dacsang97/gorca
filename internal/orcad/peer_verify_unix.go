//go:build darwin || linux

package orcad

import (
	"context"
	"fmt"
	"net"
	"os"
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
	if err := verifyUnixPeer(conn, expected); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func verifyUnixPeer(conn net.Conn, expected PeerExpectation) error {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return &PeerIdentityMismatchError{Reason: "not a UnixConn"}
	}
	rawConn, err := unixConn.SyscallConn()
	if err != nil {
		return err
	}
	var verifyErr error
	ctrlErr := rawConn.Control(func(fd uintptr) {
		peerPID, err := sameUserPeerPID(int(fd))
		if err != nil {
			verifyErr = err
			return
		}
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
			}
		}
	})
	if ctrlErr != nil {
		return ctrlErr
	}
	return verifyErr
}

func verifyPeerUID(uid uint32) error {
	if want := uint32(os.Getuid()); uid != want {
		return &PeerIdentityMismatchError{Reason: fmt.Sprintf("peer uid=%d does not match current uid=%d", uid, want)}
	}
	return nil
}
