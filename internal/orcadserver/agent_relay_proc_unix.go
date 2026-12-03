//go:build !windows

package orcadserver

import (
	"os/exec"
	"syscall"
)

func configureDetachedRelayProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}
}
