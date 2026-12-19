//go:build windows

package ptyhost

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"

	"github.com/dacsang97/gorca/internal/orcad"
	"golang.org/x/sys/windows"
)

// After a reboot Windows can reuse a worker PID for a protected process.
// A system snapshot can disprove ownership without opening that process.
// Never use it to authenticate a peer or authorize termination.
func probeWorkerPID(pid int, startedMS int64) (alive, unknown bool) {
	alive, unknown = orcad.ProbeProcessAlive(pid)
	if unknown && startedMS > 0 {
		if actual := snapshotStartTimeMS(pid); actual > 0 && !orcad.StartTimesWithinTolerance(actual, startedMS) {
			return false, false
		}
	}
	return alive, unknown
}

func snapshotStartTimeMS(pid int) int64 {
	var size uint32
	err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, nil, 0, &size)
	if !errors.Is(err, windows.STATUS_INFO_LENGTH_MISMATCH) || size == 0 {
		return 0
	}
	// Keep records aligned and allow for processes started since the size query.
	buf := make([]uint64, int(size)/8+8192)
	base := unsafe.Pointer(&buf[0])
	if windows.NtQuerySystemInformation(windows.SystemProcessInformation, base, uint32(len(buf)*8), &size) != nil {
		return 0
	}
	for off := uintptr(0); ; {
		p := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Add(base, off))
		if p.UniqueProcessID == uintptr(pid) {
			// NT timestamps count 100 ns intervals since 1601. A missing
			// creation time must not wrap into a positive Unix timestamp.
			const unixEpoch = 116444736000000000
			if p.CreateTime <= unixEpoch {
				return 0
			}
			return (p.CreateTime - unixEpoch) / 10_000
		}
		if p.NextEntryOffset == 0 {
			return 0
		}
		off += uintptr(p.NextEntryOffset)
	}
}

func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
		HideWindow:    true,
	}
}

func hostEndpoint(stateDir string) (string, error) {
	digest := sha256.Sum256([]byte(strings.ToLower(stateDir)))
	return `\\.\pipe\gorca-terminal-host-v68-` + hex.EncodeToString(digest[:10]), nil
}
