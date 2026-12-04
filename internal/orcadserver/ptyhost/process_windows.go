//go:build windows

package ptyhost

import (
	"crypto/sha256"
	"encoding/hex"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
		HideWindow:    true,
	}
}

func hostEndpoint(stateDir string) (string, error) {
	digest := sha256.Sum256([]byte(strings.ToLower(stateDir)))
	return `\\.\pipe\gorca-terminal-host-v68-` + hex.EncodeToString(digest[:10]), nil
}
