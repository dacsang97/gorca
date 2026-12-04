//go:build windows

package orcadserver

import (
	"net"

	"github.com/Microsoft/go-winio"
)

func listenMockPipe(pipePath string) (net.Listener, error) {
	return winio.ListenPipe(pipePath, nil)
}
