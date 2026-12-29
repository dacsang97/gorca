//go:build !windows

package sshhost

import (
	"os/exec"
	"syscall"
)

// hideWindow takes cmd off any terminal of ours, where ssh would ask its questions.
func hideWindow(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
