//go:build unix

package orcad

import "golang.org/x/sys/unix"

// RaiseNofileLimit raises the process RLIMIT_NOFILE soft limit to at least 8192
// (capped by the kernel hard limit) so GUI-launched processes do not hit macOS's
// default 256-FD soft ceiling under multi-pane PTYs, WAL SQLite, and watchers.
func RaiseNofileLimit() {
	var lim unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &lim); err != nil {
		return
	}
	const want uint64 = 8192
	target := want
	if lim.Max > 0 && target > lim.Max {
		target = lim.Max
	}
	if lim.Cur >= target {
		return
	}
	lim.Cur = target
	_ = unix.Setrlimit(unix.RLIMIT_NOFILE, &lim)
}
