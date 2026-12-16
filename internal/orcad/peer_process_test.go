//go:build darwin || linux

package orcad

import (
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// A helper run of this test binary: connect to the socket named and wait to be closed.
func TestMain(m *testing.M) {
	if sock := os.Getenv("ORCAD_PEER_TEST_SOCK"); sock != "" {
		c, err := net.Dial("unix", sock)
		if err != nil {
			os.Exit(2)
		}
		_, _ = io.Copy(io.Discard, c)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, data, 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestLocalPeerIsTheRunningImageNotWhatItsPathNowHolds(t *testing.T) {
	dir, err := os.MkdirTemp("", "peer")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	self, _ := os.Executable()
	peerBin := filepath.Join(dir, "peer")
	desktop := filepath.Join(dir, "desktop")
	copyFile(t, self, peerBin)
	copyFile(t, self, desktop)
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	child := exec.Command(peerBin)
	child.Env = append(os.Environ(), "ORCAD_PEER_TEST_SOCK="+sock)
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	running, _ := FileIDOf(peerBin)
	// Before the swap the peer is its own image.
	if _, id, err := LocalPeerExecutable(conn); err != nil || id != running {
		t.Fatalf("before the swap: %+v %v", id, err)
	}
	// The peer's path now leads to the desktop's file (a hard link put in its place).
	if err := os.Remove(peerBin); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(desktop, peerBin); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	_, id, err := LocalPeerExecutable(conn)
	want, _ := FileIDOf(desktop)
	if err == nil && id == want {
		t.Fatal("a peer whose path was swapped for the desktop's file passed as the desktop")
	}
	if err == nil && id != running {
		t.Fatalf("peer %+v is not the image it runs (%+v)", id, running)
	}
	// macOS refuses outright (the image and the file at its path differ); Linux reads the image.
	t.Logf("swapped peer: id %+v err %v", id, err)
}
