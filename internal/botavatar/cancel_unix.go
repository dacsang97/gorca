//go:build !windows

package botavatar

import (
	"os/exec"
	"syscall"
)

// A package manager can keep the actual agent in a child process.
func configureCancel(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
