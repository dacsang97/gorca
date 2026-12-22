//go:build windows

package orcad

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"
)

func TestLocalPeerIsTheProgramOnThePipe(t *testing.T) {
	name := fmt.Sprintf(`\\.\pipe\orcad-peer-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	ln, err := winio.ListenPipe(name, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dialed := make(chan error, 1)
	release := make(chan struct{})
	defer close(release)
	go func() {
		timeout := 5 * time.Second
		c, err := winio.DialPipe(name, &timeout)
		dialed <- err
		if err == nil {
			<-release
			_ = c.Close()
		}
	}()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := <-dialed; err != nil {
		t.Fatal(err)
	}
	// This test program is its own peer: a running one, started before the connection.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f, _, want, err := OpenRegular(self)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, id, err := LocalPeerExecutable(conn); err != nil || id != want {
		t.Fatalf("peer = %+v, %v; want this program %+v", id, err, want)
	}
}
