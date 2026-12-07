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
	type childInfo struct {
		pid     int
		ppid    int
		startMS int64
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
		byParent[ppid] = append(byParent[ppid], childInfo{pid: pid, ppid: ppid, startMS: ms})
	}

	visited := make(map[int]bool, len(roots))
	queue := make([]VerifiedProcess, 0, len(roots))
	for _, r := range roots {
		visited[r.PID] = true
		queue = append(queue, r)
	}
	var out []VerifiedProcess
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, ch := range byParent[cur.PID] {
			if visited[ch.pid] {
				continue
			}
			// Guard against recycled parent PIDs: a true child cannot predate its parent beyond tolerance.
			if ch.startMS < cur.StartedAtMS-startTimeToleranceMS {
				continue
			}
			visited[ch.pid] = true
			vp := VerifiedProcess{PID: ch.pid, StartedAtMS: ch.startMS, Role: "helper"}
			out = append(out, vp)
			queue = append(queue, vp)
		}
	}
	return out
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
