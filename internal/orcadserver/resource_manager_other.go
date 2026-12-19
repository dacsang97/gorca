//go:build !darwin && !linux && !windows

package orcadserver

func resourceTotalMemoryKiB() uint64 { return 0 }
