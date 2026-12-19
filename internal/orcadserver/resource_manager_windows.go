package orcadserver

import (
	"context"
	"errors"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func readResourceProcesses(ctx context.Context) resourceProcessTable {
	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil {
		return nil
	}
	start := time.Now()
	return sampleResourceCounters(ctx, func() resourceCounterSample {
		processes := readWindowsResourceProcesses(session)
		// The kernel's per-process user/kernel times use 100 ns units.
		return resourceCounterSample{processes: processes, clock: uint64(time.Since(start).Nanoseconds() / 100), cores: 1}
	})
}

func readWindowsResourceProcesses(session uint32) resourceProcessTable {
	// Reuse the aligned system snapshot buffer already used for agent detection.
	sysProcessInfo.Lock()
	defer sysProcessInfo.Unlock()
	if sysProcessInfo.buf == nil {
		sysProcessInfo.buf = make([]uint64, 64<<10)
	}
	for {
		buf := sysProcessInfo.buf
		var need uint32
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(&buf[0]), uint32(len(buf)*8), &need)
		if err == nil {
			break
		}
		if !errors.Is(err, windows.STATUS_INFO_LENGTH_MISMATCH) {
			return nil
		}
		sysProcessInfo.buf = make([]uint64, max(len(buf)*2, int(need)/8+8192))
	}
	processes := make(resourceProcessTable, 256)
	base := unsafe.Pointer(&sysProcessInfo.buf[0])
	for off := uintptr(0); ; {
		p := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Add(base, off))
		// PIDs 0 and 4 are the Idle and System processes.
		if pid := uint32(p.UniqueProcessID); pid > 4 && p.SessionID == session {
			processes[pid] = resourceProcessEntry{
				parent:   uint32(p.InheritedFromUniqueProcessID),
				rssKiB:   uint64(p.WorkingSetSize) / 1024,
				start:    uint64(p.CreateTime),
				cpuTicks: uint64(p.UserTime + p.KernelTime),
			}
		}
		if p.NextEntryOffset == 0 {
			return processes
		}
		off += uintptr(p.NextEntryOffset)
	}
}

var globalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

func resourceTotalMemoryKiB() uint64 {
	// MEMORYSTATUSEX reports physical RAM visible to Windows, not commit or
	// page-file capacity. GlobalMemoryStatusEx requires its length upfront.
	var status struct {
		length, memoryLoad                        uint32
		totalPhys, availPhys                       uint64
		totalPageFile, availPageFile               uint64
		totalVirtual, availVirtual, availExtended uint64
	}
	status.length = uint32(unsafe.Sizeof(status))
	if ok, _, _ := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&status))); ok == 0 {
		return 0
	}
	return status.totalPhys / 1024
}
