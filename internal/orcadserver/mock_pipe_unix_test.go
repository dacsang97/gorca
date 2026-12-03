//go:build !windows

package orcadserver

import (
	"errors"
	"net"
)

func listenMockPipe(_ string) (net.Listener, error) {
	return nil, errors.New("windows pipe unsupported")
}
