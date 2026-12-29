package sshhost

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// hideWindow gives cmd a console nobody sees, which the helper it starts shares.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}
