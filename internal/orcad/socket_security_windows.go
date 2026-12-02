//go:build windows

package orcad

import "os"

// ValidateUnixSocketPath is a no-op on Windows where Named Pipes are used.
func ValidateUnixSocketPath(string) error {
	return nil
}

func signalTerminate(p *os.Process) error {
	return p.Kill()
}
