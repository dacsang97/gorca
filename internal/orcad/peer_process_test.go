//go:build darwin || linux

package orcad

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalPeerExecutableIsTheConnectingProgram(t *testing.T) {
	dir, err := os.MkdirTemp("", "peer")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := net.Dial("unix", sock)
		if err == nil {
			defer c.Close()
			buf := make([]byte, 1)
			_, _ = c.Read(buf)
		}
	}()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, info, err := LocalPeerExecutable(conn)
	if err != nil {
		t.Fatal(err)
	}
	self, _ := os.Executable()
	selfInfo, _ := os.Stat(self)
	if !os.SameFile(info, selfInfo) {
		t.Fatalf("peer %v is not this test binary %s", info.Name(), self)
	}
	// A copy is another file.
	cp := filepath.Join(dir, "copy")
	data, _ := os.ReadFile(self)
	_ = os.WriteFile(cp, data, 0o700)
	cpInfo, _ := os.Stat(cp)
	if os.SameFile(info, cpInfo) {
		t.Fatal("a copy is the same file")
	}
}
