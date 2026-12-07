//go:build windows

package orcad

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func isSameWindowsUserProcess(pid int, currentSID string) bool {
	if pid <= 4 || currentSID == "" {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var tok windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok); err != nil {
		return false
	}
	defer tok.Close()
	tu, err := tok.GetTokenUser()
	if err != nil || tu == nil || tu.User.Sid == nil {
		return false
	}
	return strings.EqualFold(tu.User.Sid.String(), currentSID)
}

func collectSameUserDescendants(roots []VerifiedProcess) []VerifiedProcess {
	if len(roots) == 0 {
		return nil
	}
	curSID, err := CurrentUserSIDString()
	if err != nil || curSID == "" {
		return nil
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return nil
	}

	selfPID := os.Getpid()
	childrenOf := make(map[int][]int)
	for {
		pid := int(pe.ProcessID)
		ppid := int(pe.ParentProcessID)
		if pid > 4 && pid != selfPID && ppid > 4 {
			childrenOf[ppid] = append(childrenOf[ppid], pid)
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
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
		for _, childPID := range childrenOf[cur.PID] {
			if visited[childPID] {
				continue
			}
			if !isSameWindowsUserProcess(childPID, curSID) {
				continue
			}
			ms, ok := ProcessStartTimeMS(childPID)
			if !ok || ms <= 0 || ms < cur.StartedAtMS-startTimeToleranceMS {
				continue
			}
			visited[childPID] = true
			vp := VerifiedProcess{PID: childPID, StartedAtMS: ms, Role: "helper"}
			out = append(out, vp)
			queue = append(queue, vp)
		}
	}
	return out
}

func requestGracefulProcessStop(ctx context.Context, pid int, expectedStartMS int64, isRoot bool) {
	if !isRoot || pid <= 4 || pid == os.Getpid() || !IsSameLiveProcess(pid, expectedStartMS) {
		return
	}
	// Send a non-forced close signal via taskkill (WM_CLOSE) to root windows first so Electron can
	// flush state before handle-bound TerminateProcess cleans up tray-minimized or helper processes.
	tctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(tctx, "taskkill.exe", "/PID", strconv.Itoa(pid))
	HideConsoleWindow(cmd)
	_ = cmd.Run()
}

func forceTerminateVerifiedProcess(pid int, expectedStartMS int64) bool {
	if pid <= 4 || pid == os.Getpid() || expectedStartMS <= 0 {
		return false
	}
	curSID, err := CurrentUserSIDString()
	if err != nil || curSID == "" {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)

	var tok windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok); err != nil {
		return false
	}
	tu, tokErr := tok.GetTokenUser()
	_ = tok.Close()
	if tokErr != nil || tu == nil || tu.User.Sid == nil || !strings.EqualFold(tu.User.Sid.String(), curSID) {
		return false
	}

	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return false
	}
	if exit.HighDateTime != 0 || exit.LowDateTime != 0 {
		return false
	}
	actualMS := creation.Nanoseconds() / 1_000_000
	if !StartTimesWithinTolerance(actualMS, expectedStartMS) {
		return false
	}
	return windows.TerminateProcess(h, 1) == nil
}
