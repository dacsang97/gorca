//go:build linux

package orcad

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

func collectSameUserDescendants(roots []VerifiedProcess) []VerifiedProcess {
	if len(roots) == 0 {
		return nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	type childInfo struct {
		pid     int
		ppid    int
		startMS int64
	}
	uid := uint32(os.Getuid())
	selfPID := os.Getpid()
	byParent := make(map[int][]childInfo)
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		pid, pErr := strconv.Atoi(ent.Name())
		if pErr != nil || pid <= 1 || pid == selfPID {
			continue
		}
		st, sErr := os.Stat(filepath.Join("/proc", ent.Name()))
		if sErr != nil {
			continue
		}
		if sysSt, ok := st.Sys().(*syscall.Stat_t); !ok || sysSt.Uid != uid {
			continue
		}
		ppid, ok := ProcessParentPID(pid)
		if !ok || ppid <= 1 {
			continue
		}
		ms, ok := ProcessStartTimeMS(pid)
		if !ok || ms <= 0 {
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
	_ = syscall.Kill(pid, syscall.SIGTERM)
}

func forceTerminateVerifiedProcess(pid int, expectedStartMS int64) bool {
	if pid <= 1 || pid == os.Getpid() || !IsSameLiveProcess(pid, expectedStartMS) {
		return false
	}
	return syscall.Kill(pid, syscall.SIGKILL) == nil
}
