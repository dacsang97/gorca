package orcad

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// VerifiedProcess identifies a live OS process whose PID and start timestamp have been verified
// against profile lock/lease/runtime metadata owned by the current user.
type VerifiedProcess struct {
	PID         int
	StartedAtMS int64
	Role        string
}

// InspectVerifiedProfileProcesses returns all verified live processes holding locks, access leases,
// or runtime metadata on userDataPath (and its browser-sidecar-profile child directory, if present).
// It never returns PID <= 1 or the current process.
func InspectVerifiedProfileProcesses(userDataPath string) []VerifiedProcess {
	selfPID := os.Getpid()
	seen := make(map[int]VerifiedProcess)
	addCandidate := func(pid int, role string) {
		if pid <= 1 || pid == selfPID {
			return
		}
		if _, ok := seen[pid]; ok {
			return
		}
		startMS, ok := ProcessStartTimeMS(pid)
		if !ok || startMS <= 0 {
			return
		}
		seen[pid] = VerifiedProcess{
			PID:         pid,
			StartedAtMS: startMS,
			Role:        role,
		}
	}

	roots := []string{userDataPath}
	if sidecarRoot := filepath.Join(userDataPath, "browser-sidecar-profile"); sidecarRoot != userDataPath {
		if st, err := os.Stat(sidecarRoot); err == nil && st.IsDir() {
			roots = append(roots, sidecarRoot)
		}
	}

	for _, root := range roots {
		for _, b := range InspectLiveProfileBlockers(root) {
			addCandidate(b.PID, b.Role)
		}
		if meta, err := ReadRuntimeMetadata(root); err == nil && meta != nil && meta.PID > 1 {
			if meta.StartedAt > 0 && IsSameLiveProcess(meta.PID, meta.StartedAt) {
				addCandidate(meta.PID, "runtime")
			}
		}
	}

	out := make([]VerifiedProcess, 0, len(seen))
	for _, vp := range seen {
		out = append(out, vp)
	}
	return out
}

// TerminateVerifiedProcessTree gracefully requests shutdown of the verified root processes and their
// same-user descendant helper processes, then force-terminates any verified incarnations that remain
// alive after grace (such as tray-minimized Electron windows or hung helper sub-processes).
func TerminateVerifiedProcessTree(ctx context.Context, roots []VerifiedProcess, grace time.Duration) (int, error) {
	if grace <= 0 {
		grace = 1500 * time.Millisecond
	}
	selfPID := os.Getpid()
	targets := make(map[int]VerifiedProcess)
	liveRoots := make([]VerifiedProcess, 0, len(roots))
	for _, r := range roots {
		if r.PID <= 1 || r.PID == selfPID || r.StartedAtMS <= 0 {
			continue
		}
		if !IsSameLiveProcess(r.PID, r.StartedAtMS) {
			continue
		}
		targets[r.PID] = r
		liveRoots = append(liveRoots, r)
	}
	if len(liveRoots) == 0 {
		return 0, nil
	}

	mergeDescendants := func() {
		for _, d := range collectSameUserDescendants(liveRoots) {
			if d.PID <= 1 || d.PID == selfPID || d.StartedAtMS <= 0 {
				continue
			}
			if _, exists := targets[d.PID]; !exists && IsSameLiveProcess(d.PID, d.StartedAtMS) {
				targets[d.PID] = d
			}
		}
	}
	mergeDescendants()

	for _, r := range liveRoots {
		if IsSameLiveProcess(r.PID, r.StartedAtMS) {
			requestGracefulProcessStop(ctx, r.PID, r.StartedAtMS, true)
		}
	}
	for pid, t := range targets {
		isRoot := false
		for _, r := range liveRoots {
			if r.PID == pid {
				isRoot = true
				break
			}
		}
		if !isRoot && IsSameLiveProcess(t.PID, t.StartedAtMS) {
			requestGracefulProcessStop(ctx, t.PID, t.StartedAtMS, false)
		}
	}

	mergeDescendants()

	allExited := func() bool {
		for _, t := range targets {
			if IsSameLiveProcess(t.PID, t.StartedAtMS) {
				return false
			}
		}
		return true
	}

	graceDeadline := time.Now().Add(grace)
	for time.Now().Before(graceDeadline) {
		if allExited() {
			return len(targets), nil
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(40 * time.Millisecond):
		}
	}

	mergeDescendants()
	for _, t := range targets {
		if IsSameLiveProcess(t.PID, t.StartedAtMS) {
			_ = forceTerminateVerifiedProcess(t.PID, t.StartedAtMS)
		}
	}

	forceDeadline := time.Now().Add(2500 * time.Millisecond)
	for time.Now().Before(forceDeadline) {
		if allExited() {
			return len(targets), nil
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(40 * time.Millisecond):
		}
	}

	for _, t := range targets {
		if IsSameLiveProcess(t.PID, t.StartedAtMS) {
			return len(targets), fmt.Errorf("orcad: process %s (pid=%d) did not exit after termination", t.Role, t.PID)
		}
	}
	return len(targets), nil
}
