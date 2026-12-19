package orcadserver

import "golang.org/x/sys/unix"

func resourceTotalMemoryKiB() uint64 {
	bytes, _ := unix.SysctlUint64("hw.memsize")
	return bytes / 1024
}
