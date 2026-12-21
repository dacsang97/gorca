//go:build darwin

package orcad

import (
	"context"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func collectSameUserDescendants(roots []VerifiedProcess) []VerifiedProcess {
	if len(roots) == 0 {
		return nil
	}
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	if err != nil || len(procs) == 0 {
		return nil
	}
	byParent := make(map[int][]childInfo)
	selfPID := os.Getpid()
	for i := range procs {
		kp := &procs[i]
		if kp.Proc.P_stat == 5 { // SZOMB
			continue
		}
		pid := int(kp.Proc.P_pid)
		ppid := int(kp.Eproc.Ppid)
		if pid <= 1 || pid == selfPID || ppid <= 1 {
			continue
		}
		ms := kp.Proc.P_starttime.Sec*1000 + int64(kp.Proc.P_starttime.Usec)/1000
		if ms <= 0 {
			continue
		}
		byParent[ppid] = append(byParent[ppid], childInfo{pid: pid, startMS: ms})
	}
	return collectDescendants(roots, byParent)
}

func requestGracefulProcessStop(_ context.Context, pid int, expectedStartMS int64, _ bool) {
	if pid <= 1 || pid == os.Getpid() || !IsSameLiveProcess(pid, expectedStartMS) {
		return
	}
	_ = unix.Kill(pid, syscall.SIGTERM)
}

func forceTerminateVerifiedProcess(pid int, expectedStartMS int64) bool {
	if pid <= 1 || pid == os.Getpid() || !IsSameLiveProcess(pid, expectedStartMS) {
		return false
	}
	return unix.Kill(pid, syscall.SIGKILL) == nil
}
