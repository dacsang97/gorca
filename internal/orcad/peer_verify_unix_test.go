//go:build darwin || linux

package orcad

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// listenPrivate serves a socket in a short, owner-only folder (a socket path must fit sun_path).
func listenPrivate(t *testing.T) (string, net.Listener) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "gorca-peer-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = c.Close() })
		}
	}()
	return path, ln
}

// A socket is trusted only when the process serving it is the one expected: the same user, and the
// given pid and start time when those are known. Anything else (or anything the kernel cannot
// say) is a refusal, so no token is ever written to the wrong process.
func TestDialVerifiedLocalEndpointRefusesTheWrongPeer(t *testing.T) {
	path, _ := listenPrivate(t)
	self := os.Getpid()
	started, ok := ProcessStartTimeMS(self)
	if !ok {
		t.Fatal("this process's start time is unreadable")
	}

	conn, err := DialVerifiedLocalEndpoint(t.Context(), path, PeerExpectation{PID: self, StartedAtMS: started})
	if err != nil {
		t.Fatalf("the expected peer was refused: %v", err)
	}
	_ = conn.Close()

	for name, expected := range map[string]PeerExpectation{
		"another pid":        {PID: self + 1},
		"another start time": {PID: self, StartedAtMS: started + 3_600_000},
	} {
		conn, err := DialVerifiedLocalEndpoint(t.Context(), path, expected)
		if err == nil {
			_ = conn.Close()
			t.Errorf("%s: the peer was accepted", name)
			continue
		}
		var mismatch *PeerIdentityMismatchError
		if !errors.As(err, &mismatch) {
			t.Errorf("%s: refusal was %v, want a peer identity mismatch", name, err)
		}
	}
}

func TestPeerVerificationFailsClosed(t *testing.T) {
	if err := verifyPeerUID(uint32(os.Getuid()) + 1); err == nil {
		t.Fatal("a peer of another user was accepted")
	}
	if err := verifyPeerUID(uint32(os.Getuid())); err != nil {
		t.Fatalf("a peer of this user was refused: %v", err)
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if err := verifyUnixPeer(a, PeerExpectation{}); err == nil {
		t.Fatal("a connection that is not a unix socket was accepted")
	}
	if _, err := DialVerifiedLocalEndpoint(context.Background(), filepath.Join(t.TempDir(), "none.sock"), PeerExpectation{}); err == nil {
		t.Fatal("a missing socket was accepted")
	}
}
