package orcad

import (
	"context"
	"fmt"
	"net"
)

// PeerExpectation specifies the authorized server process identity for a local IPC endpoint.
// Even when PID is 0, DialVerifiedLocalEndpoint ALWAYS verifies that the server process runs
// under the exact same OS user account (UID on Unix, TokenUser SID on Windows) before returning.
type PeerExpectation struct {
	PID         int
	StartedAtMS int64
	RuntimeID   string
}

// ErrPeerIdentityMismatch indicates a local socket or named pipe is served by an unexpected process or account.
type PeerIdentityMismatchError struct {
	Reason string
}

func (e *PeerIdentityMismatchError) Error() string {
	return fmt.Sprintf("orcad: local IPC peer verification failed: %s", e.Reason)
}

// DialVerifiedLocalEndpoint connects to a Unix domain socket or Windows Named Pipe and verifies
// the server peer's OS account, PID, and process creation timestamp BEFORE any auth token can be written.
func DialVerifiedLocalEndpoint(ctx context.Context, endpoint string, expected PeerExpectation) (net.Conn, error) {
	return dialVerifiedLocalEndpoint(ctx, endpoint, expected)
}
