//go:build unix

package orcad

import "syscall"

// RaiseNofileLimit raises the process RLIMIT_NOFILE soft limit to at least 8192
// (capped by the kernel hard limit) so GUI-launched processes do not hit macOS's
// default 256-FD soft ceiling under multi-pane PTYs, WAL SQLite, and watchers.
//
// It always calls syscall.Setrlimit, even when the soft limit is already high
// enough. The Go runtime raises the soft limit by itself at startup but then
// restores the original (256 under launchd) in every child it starts, unless
// the program calls syscall.Setrlimit for RLIMIT_NOFILE. Without that call the
// orcad, PTY worker and orca-terminal-host children inherit 256 and openpty
// fails with EMFILE after about 50 terminals.
func RaiseNofileLimit() {
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		return
	}
	const want uint64 = 8192
	target := want
	if lim.Max > 0 && target > lim.Max {
		target = lim.Max
	}
	if lim.Cur < target {
		lim.Cur = target
	}
	_ = syscall.Setrlimit(syscall.RLIMIT_NOFILE, &lim)
}
