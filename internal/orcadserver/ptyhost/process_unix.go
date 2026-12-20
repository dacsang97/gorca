//go:build !windows

package ptyhost

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/dacsang97/gorca/internal/orcad"
)

func probeWorkerPID(pid int, _ int64) (bool, bool) {
	return orcad.ProbeProcessAlive(pid)
}

func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func hostEndpoint(stateDir string) (string, error) {
	endpoint := filepath.Join(stateDir, "host.sock")
	// Darwin sockaddr_un.sun_path has 104 bytes, including the terminator.
	if len(endpoint) < 104 {
		return endpoint, nil
	}
	digest := sha256.Sum256([]byte(stateDir))
	dir := filepath.Join("/tmp", fmt.Sprintf("gorca-pty-%d-%s", os.Getuid(), hex.EncodeToString(digest[:10])))
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !st.IsDir() || st.Mode().Perm() != 0o700 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return "", errors.New("short PTY endpoint directory is not private to this user")
	}
	return filepath.Join(dir, "host.sock"), nil
}
