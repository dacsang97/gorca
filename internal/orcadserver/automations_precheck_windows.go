//go:build windows

package orcadserver

import (
	"os/exec"
	"strconv"

	"github.com/dacsang97/gorca/internal/orcad"
)

func configurePrecheckProcessGroup(cmd *exec.Cmd) {
	orcad.HideConsoleWindow(cmd)
}

func terminatePrecheckProcessTree(cmd *exec.Cmd) func() {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return func() {}
	}
	tk := exec.Command("taskkill.exe", "/pid", strconv.Itoa(cmd.Process.Pid), "/t", "/f")
	orcad.HideConsoleWindow(tk)
	_ = tk.Run()
	_ = cmd.Process.Kill()
	return func() {}
}
