//go:build !windows

package localrpc

import (
	"crypto/rand"
	"fmt"
	"net"
	"os"
	"path/filepath"
)

// Listen creates a fresh owner-only Unix socket inside rootDir when short enough for
// sockaddr_un.sun_path (< 100 bytes, avoiding macOS /tmp periodic cleanup), falling back
// to a private /tmp directory only when rootDir exceeds sun_path limits.
func Listen(rootDir string) (net.Listener, string, error) {
	var dirToRemove string
	var path string
	if rootDir != "" {
		suffix := rand.Text()
		if len(suffix) > 8 {
			suffix = suffix[:8]
		}
		candidate := filepath.Join(rootDir, fmt.Sprintf("o-%d-%s.sock", os.Getpid(), suffix))
		if len(candidate) < 100 {
			path = candidate
		}
	}
	if path == "" {
		dir, err := os.MkdirTemp("/tmp", "orca-rpc-")
		if err != nil {
			return nil, "", err
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			_ = os.Remove(dir)
			return nil, "", err
		}
		dirToRemove = dir
		path = filepath.Join(dir, "rpc.sock")
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		if dirToRemove != "" {
			_ = os.Remove(dirToRemove)
		}
		return nil, "", err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = listener.Close()
		_ = os.Remove(path)
		if dirToRemove != "" {
			_ = os.Remove(dirToRemove)
		}
		return nil, "", err
	}
	return &privateListener{Listener: listener, sockPath: path, tempDir: dirToRemove}, "unix", nil
}

type privateListener struct {
	net.Listener
	sockPath string
	tempDir  string
}

func (l *privateListener) Close() error {
	err := l.Listener.Close()
	_ = os.Remove(l.sockPath)
	if l.tempDir != "" {
		_ = os.Remove(l.tempDir)
	}
	return err
}
