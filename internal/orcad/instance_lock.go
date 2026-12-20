package orcad

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	OrcadLockFileName       = "orcad.lock"
	StopRequestFileName     = ".orcad-stop-request"
	startTimeToleranceMS    = 3500
	profileAccessFolderName = ".profile-state-access"
	maxOrcadLockBytes       = 64 * 1024
	malformedLockGrace      = 10 * time.Second
)

// ErrInstanceLockHeld indicates another live orcad or maintenance owner holds the profile root.
var ErrInstanceLockHeld = errors.New("orcad_instance_lock_held")

// ErrInstanceLockForeignIdentity indicates orcad.lock is owned by a different OS user identity.
var ErrInstanceLockForeignIdentity = errors.New("orcad_instance_lock_foreign_identity")

// StartTimesWithinTolerance reports whether two process start timestamps in ms match the same OS process incarnation.
func StartTimesWithinTolerance(a, b int64) bool {
	if a <= 0 || b <= 0 {
		return false
	}
	diff := a - b
	if diff < 0 {
		diff = -diff
	}
	return diff <= startTimeToleranceMS
}

// IsSameLiveProcess reports whether pid is alive AND its OS start timestamp matches startedAtMS.
func IsSameLiveProcess(pid int, startedAtMS int64) bool {
	if pid <= 0 || startedAtMS <= 0 {
		return false
	}
	actualMS, ok := ProcessStartTimeMS(pid)
	if !ok {
		return false
	}
	return StartTimesWithinTolerance(actualMS, startedAtMS)
}

// WritePrivateFileAtomic writes data to a temporary sibling restricted to the current OS owner and renames it into place.
func WritePrivateFileAtomic(path string, data []byte) error {
	return writePrivateFileAtomic(path, data, replacePrivateFile)
}

func writePrivateFileAtomic(path string, data []byte, replace func(string, string) error) error {
	dir := filepath.Dir(path)
	if err := EnsurePrivateDir(dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if runtime.GOOS != "windows" {
		if err := tmp.Chmod(0o600); err != nil {
			_ = tmp.Close()
			cleanup()
			return err
		}
	} else if err := restrictPathOwnerOnly(tmpName, false); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := replace(tmpName, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

// StopRequestPath returns the graceful stop request marker inside a profile root.
func StopRequestPath(root string) string {
	return filepath.Join(root, StopRequestFileName)
}

type stopRequest struct {
	PID       int    `json:"pid"`
	StartedAt int64  `json:"startedAt"`
	RuntimeID string `json:"runtimeId,omitempty"`
}

func removeStopRequestIfSame(path string, info os.FileInfo) {
	if info == nil {
		return
	}
	if current, err := os.Lstat(path); err == nil && os.SameFile(info, current) {
		_ = os.Remove(path)
	}
}

// ConsumeStopRequest consumes a legacy stop marker or one addressed to meta.
// A stale targeted request is discarded, but a request for another live
// incarnation is never consumed by this runtime.
func ConsumeStopRequest(root string, meta *RuntimeMetadata) bool {
	path := StopRequestPath(root)
	raw, info, err := readLimitedRegularFile(path, 4096)
	if err != nil {
		return false
	}
	if legacyStopRequest(raw) {
		removeStopRequestIfSame(path, info)
		return true
	}
	var request stopRequest
	if json.Unmarshal(raw, &request) != nil || request.PID <= 1 || request.StartedAt <= 0 {
		return false
	}
	if meta == nil || request.PID != meta.PID || request.StartedAt != meta.StartedAt ||
		(request.RuntimeID != "" && request.RuntimeID != meta.RuntimeID) {
		if !isExactLiveRuntime(request.PID, request.StartedAt) {
			removeStopRequestIfSame(path, info)
		}
		return false
	}
	removeStopRequestIfSame(path, info)
	return true
}

func legacyStopRequest(raw []byte) bool {
	text := strings.TrimSpace(string(raw))
	return text == "" || text == "stop"
}

func writeTargetedStopRequest(root string, meta *RuntimeMetadata) (os.FileInfo, error) {
	if meta == nil || meta.PID <= 1 || meta.StartedAt <= 0 {
		return nil, errors.New("orcad: cannot request stop without a verified process identity")
	}
	raw, err := json.Marshal(stopRequest{PID: meta.PID, StartedAt: meta.StartedAt, RuntimeID: meta.RuntimeID})
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(root, ".orcad-stop-stage-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	if err = restrictPathOwnerOnly(f.Name(), false); err == nil {
		_, err = f.Write(raw)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(f.Name())
	if err != nil {
		return nil, err
	}
	if err := os.Link(f.Name(), StopRequestPath(root)); err != nil {
		return nil, fmt.Errorf("orcad: create stop request: %w", err)
	}
	return info, nil
}

// OrcadLockRecord mirrors upstream orcad-instance-lock-record.ts (`acquiredAt` ISO-8601 UTC, UUIDv4 `nonce`).
type OrcadLockRecord struct {
	PID             int     `json:"pid"`
	StartedAtMS     *int64  `json:"startedAtMs"`
	LinuxStartTicks *string `json:"linuxStartTicks,omitempty"`
	BootID          *string `json:"bootId,omitempty"`
	Identity        string  `json:"identity"`
	Version         string  `json:"version"`
	AcquiredAt      string  `json:"acquiredAt"`
	Nonce           string  `json:"nonce"`
	Role            string  `json:"role"`
	MachineIdentity *string `json:"machineIdentity,omitempty"`
	Host            string  `json:"host,omitempty"`
}

// InstanceLock owns orcad.lock and a .profile-state-access participant lease for root.
type InstanceLock struct {
	root     string
	lockPath string
	lease    *AccessLease
	nonce    string
}

// AcquireOrcadInstanceLock verifies no live maintenance owner or active orcad holds root,
// reclaims any dead stale orcad.lock, and publishes our own lock + upstream-compatible participant lease.
func AcquireOrcadInstanceLock(root, version string) (*InstanceLock, error) {
	if err := EnsurePrivateDir(root); err != nil {
		return nil, err
	}
	lease, err := AcquireProfileStateRuntimeAdmission(root)
	if err != nil {
		return nil, err
	}
	return acquireOrcadLockFileWithLease(root, version, lease)
}

// AcquireOrcadLockUnderMaintenance claims `orcad.lock` while the current process already holds
// `.profile-state-access/maintenance` on `root` (e.g. during confirmed cutover or rollback).
func AcquireOrcadLockUnderMaintenance(root, version string) (*InstanceLock, error) {
	if err := EnsurePrivateDir(root); err != nil {
		return nil, err
	}
	return acquireOrcadLockFileWithLease(root, version, nil)
}

func acquireOrcadLockFileWithLease(root, version string, lease *AccessLease) (*InstanceLock, error) {
	// Only remove a legacy marker observed before this lock was claimed; a
	// request created during acquisition may be intended for this process.
	var staleLegacy os.FileInfo
	if raw, info, err := readLimitedRegularFile(StopRequestPath(root), 4096); err == nil && legacyStopRequest(raw) {
		staleLegacy = info
	}
	releaseLease := func() {
		if lease != nil {
			lease.Release()
		}
	}

	pid := os.Getpid()
	var startedAtPtr *int64
	if startedAtMS, ok := ProcessStartTimeMS(pid); ok && startedAtMS > 0 {
		startedAtPtr = &startedAtMS
	}
	var linuxTicksPtr *string
	if procID := readProcessStartIdentity(pid); procID != nil && strings.HasPrefix(*procID, "linux-start-ticks:") {
		ticks := strings.TrimPrefix(*procID, "linux-start-ticks:")
		linuxTicksPtr = &ticks
	}
	host, _ := os.Hostname()
	nonce, err := NewUUIDv4()
	if err != nil {
		releaseLease()
		return nil, err
	}
	rec := OrcadLockRecord{
		PID:             pid,
		StartedAtMS:     startedAtPtr,
		LinuxStartTicks: linuxTicksPtr,
		BootID:          readBootIdentity(),
		Identity:        currentOwnerIdentity(),
		Version:         version,
		AcquiredAt:      time.Now().UTC().Format("2006-01-02T15:04:05.000Z07:00"),
		Nonce:           nonce,
		Role:            "orcad",
		MachineIdentity: readMachineIdentity(),
		Host:            host,
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		releaseLease()
		return nil, err
	}

	lockPath := filepath.Join(root, OrcadLockFileName)
	stagePath := filepath.Join(root, fmt.Sprintf(".orcad.lock.stage.%d.%s", pid, nonce[:8]))
	if err := os.WriteFile(stagePath, raw, 0o600); err != nil {
		releaseLease()
		return nil, err
	}
	if err := restrictPathOwnerOnly(stagePath, false); err != nil {
		_ = os.Remove(stagePath)
		releaseLease()
		return nil, err
	}
	defer os.Remove(stagePath)

	claimed := false
	for attempt := 0; attempt < 3; attempt++ {
		if err := os.Link(stagePath, lockPath); err == nil {
			claimed = true
			break
		}
		existingRaw, st, readErr := readLimitedRegularFile(lockPath, maxOrcadLockBytes)
		if readErr != nil {
			if errors.Is(readErr, os.ErrNotExist) {
				continue
			}
			releaseLease()
			return nil, fmt.Errorf("%w: unreadable %s: %v", ErrInstanceLockHeld, OrcadLockFileName, readErr)
		}
		var existing OrcadLockRecord
		if json.Unmarshal(existingRaw, &existing) == nil && existing.PID > 0 && existing.Nonce != "" {
			if curID := currentOwnerIdentity(); existing.Identity != "" && curID != "" && !strings.EqualFold(existing.Identity, curID) {
				releaseLease()
				return nil, fmt.Errorf("%w: %w: lock owned by %q (current %q)", ErrInstanceLockHeld, ErrInstanceLockForeignIdentity, existing.Identity, curID)
			}
			if isOrcadLockRecordLive(&existing) {
				releaseLease()
				return nil, fmt.Errorf("%w: pid=%d role=%s holds %s", ErrInstanceLockHeld, existing.PID, existing.Role, OrcadLockFileName)
			}
			_ = removeLockIfOwned(lockPath, existing.Nonce)
			continue
		}
		if st != nil && time.Since(st.ModTime()) < malformedLockGrace {
			releaseLease()
			return nil, fmt.Errorf("%w: %s is recently modified or malformed; refusing to clobber within grace window", ErrInstanceLockHeld, OrcadLockFileName)
		}
		_ = os.Remove(lockPath)
	}
	if !claimed {
		releaseLease()
		return nil, fmt.Errorf("%w: could not claim %s", ErrInstanceLockHeld, OrcadLockFileName)
	}

	removeStopRequestIfSame(StopRequestPath(root), staleLegacy)
	return &InstanceLock{
		root:     root,
		lockPath: lockPath,
		lease:    lease,
		nonce:    nonce,
	}, nil
}

func readLimitedRegularFile(path string, maxBytes int64) ([]byte, os.FileInfo, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, st, fmt.Errorf("not a regular file: %s", path)
	}
	if st.Size() > maxBytes {
		return nil, st, fmt.Errorf("file exceeds %d bytes: %s", maxBytes, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, st, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, st, err
	}
	if int64(len(data)) > maxBytes {
		return nil, st, fmt.Errorf("file exceeds %d bytes: %s", maxBytes, path)
	}
	return data, st, nil
}

func isOrcadLockRecordLive(rec *OrcadLockRecord) bool {
	if rec == nil || rec.PID <= 0 {
		return false
	}
	curHost, _ := os.Hostname()
	if rec.Host != "" && curHost != "" && !strings.EqualFold(rec.Host, curHost) {
		return true
	}
	curBoot := readBootIdentity()
	curMachine := readMachineIdentity()
	sameMachine := rec.MachineIdentity == nil || curMachine == nil || *rec.MachineIdentity == *curMachine
	if rec.BootID != nil && curBoot != nil && *rec.BootID != *curBoot && sameMachine {
		return false
	}
	alive, unverifiable := ProbeProcessAlive(rec.PID)
	if !alive {
		return false
	}
	if unverifiable {
		return true
	}
	if rec.LinuxStartTicks != nil && *rec.LinuxStartTicks != "" && nodePlatformName() == "linux" {
		if actualID := readProcessStartIdentity(rec.PID); actualID != nil {
			return *actualID == "linux-start-ticks:"+*rec.LinuxStartTicks
		}
		return true
	}
	if rec.StartedAtMS == nil || *rec.StartedAtMS <= 0 {
		return true
	}
	actualMS, ok := ProcessStartTimeMS(rec.PID)
	if !ok {
		return true
	}
	return StartTimesWithinTolerance(actualMS, *rec.StartedAtMS)
}

func (l *InstanceLock) Close() error {
	if l == nil {
		return nil
	}
	if l.lease != nil {
		l.lease.Release()
	}
	return removeLockIfOwned(l.lockPath, l.nonce)
}

// StillOwned reports whether this InstanceLock's profile root and orcad.lock still exist on disk
// with this instance's nonce. When a profile directory is deleted or superseded, StillOwned returns
// false so the daemon exits cleanly instead of recreating files in a removed directory.
func (l *InstanceLock) StillOwned() bool {
	if l == nil || l.lockPath == "" || l.nonce == "" {
		return false
	}
	raw, err := os.ReadFile(l.lockPath)
	if err != nil {
		return false
	}
	var cur OrcadLockRecord
	if json.Unmarshal(raw, &cur) != nil {
		return false
	}
	return cur.Nonce == l.nonce
}

// CompleteManagedStop requests a graceful stop and waits for the incumbent.
// Cancellation and timeout never force-terminate the process.
func CompleteManagedStop(ctx context.Context, root string, timeout time.Duration) error {
	if strings.TrimSpace(root) == "" {
		return nil
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	holderPID, holderStartMS := findLiveOrcadHolder(root)
	if holderPID <= 0 || holderPID == os.Getpid() {
		return nil
	}
	target := &RuntimeMetadata{PID: holderPID, StartedAt: holderStartMS}
	if meta, err := ReadRuntimeMetadata(root); err == nil && meta.PID == holderPID &&
		meta.StartedAt == holderStartMS {
		target.RuntimeID = meta.RuntimeID
	}
	created, err := writeTargetedStopRequest(root, target)
	if err != nil {
		return err
	}
	defer removeStopRequestIfSame(StopRequestPath(root), created)
	isStillHolder := func() bool {
		if holderStartMS > 0 {
			return IsSameLiveProcess(holderPID, holderStartMS)
		}
		alive, _ := ProbeProcessAlive(holderPID)
		return alive
	}

	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	for {
		if !isStillHolder() {
			return nil
		}
		select {
		case <-waitCtx.Done():
			return fmt.Errorf("stopping orcad (pid %d) on %s: %w", holderPID, root, waitCtx.Err())
		case <-ticker.C:
		}
	}
}

func removeLockIfOwned(lockPath, nonce string) error {
	raw, err := os.ReadFile(lockPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var cur OrcadLockRecord
	if json.Unmarshal(raw, &cur) == nil && cur.Nonce == nonce {
		return os.Remove(lockPath)
	}
	return nil
}

// RetireDetachedOrcadIfPresent checks whether an orphaned or detached `orcad` process
// (PPID <= 1 on Unix, or dead parent on Windows) currently holds `root`. If so, it signals
// `.orcad-stop-request` and waits up to 5s for the detached holder to exit cleanly while
// keeping detached `orca-terminal-host` PTY sessions alive. It never stops an `orcad`
// actively supervised by another live `ns dev` parent process.
func RetireDetachedOrcadIfPresent(ctx context.Context, root string) (bool, error) {
	holderPID, holderStartMS := findLiveOrcadHolder(root)
	if holderPID <= 0 || holderPID == os.Getpid() {
		return false, nil
	}
	ppid, ok := ProcessParentPID(holderPID)
	if !ok {
		return false, nil
	}
	detached := false
	if runtime.GOOS == "windows" {
		if ppid <= 0 {
			detached = true
		} else if parentAlive, _ := ProbeProcessAlive(ppid); !parentAlive {
			detached = true
		}
	} else {
		detached = ppid <= 1
	}
	if !detached {
		return false, nil
	}

	target := &RuntimeMetadata{PID: holderPID, StartedAt: holderStartMS}
	if meta, err := ReadRuntimeMetadata(root); err == nil && meta.PID == holderPID &&
		meta.StartedAt == holderStartMS {
		target.RuntimeID = meta.RuntimeID
	}
	created, err := writeTargetedStopRequest(root, target)
	if err != nil {
		return false, err
	}
	defer removeStopRequestIfSame(StopRequestPath(root), created)
	waitCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	for {
		stillAlive := false
		if holderStartMS > 0 {
			stillAlive = IsSameLiveProcess(holderPID, holderStartMS)
		} else {
			stillAlive, _ = ProbeProcessAlive(holderPID)
		}
		if !stillAlive {
			return true, nil
		}
		select {
		case <-waitCtx.Done():
			return false, fmt.Errorf("timed out retiring detached orcad (pid %d) on %s", holderPID, root)
		case <-ticker.C:
		}
	}
}

func liveOrcadLockHolder(root string) (pid int, startedAtMS int64) {
	if raw, _, err := readLimitedRegularFile(filepath.Join(root, OrcadLockFileName), maxOrcadLockBytes); err == nil {
		var rec OrcadLockRecord
		if json.Unmarshal(raw, &rec) == nil && isOrcadLockRecordLive(&rec) {
			var ms int64
			if rec.StartedAtMS != nil {
				ms = *rec.StartedAtMS
			}
			if ms <= 0 {
				if meta, err := ReadRuntimeMetadata(root); err == nil && meta.PID == rec.PID &&
					isExactLiveRuntime(meta.PID, meta.StartedAt) {
					ms = meta.StartedAt
				}
			}
			return rec.PID, ms
		}
	}
	return 0, 0
}

func findLiveOrcadHolder(root string) (pid int, startedAtMS int64) {
	if pid, start := liveOrcadLockHolder(root); pid > 0 {
		return pid, start
	}
	if meta, err := ReadRuntimeMetadata(root); err == nil && meta != nil && meta.PID > 0 {
		if meta.StartedAt > 0 && IsSameLiveProcess(meta.PID, meta.StartedAt) {
			return meta.PID, meta.StartedAt
		}
		if meta.StartedAt <= 0 {
			if alive, _ := ProbeProcessAlive(meta.PID); alive {
				return meta.PID, 0
			}
		}
	}
	return 0, 0
}
