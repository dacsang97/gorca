//go:build windows

package orcadserver

import (
	"crypto/rand"
	"net"
	"testing"

	"github.com/Microsoft/go-winio"
)

func listenTerminalProtocolFixture(t *testing.T) (net.Listener, string) {
	t.Helper()
	path := `\\.\pipe\gorca-test-pty-` + rand.Text()
	listener, err := winio.ListenPipe(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return listener, path
}
