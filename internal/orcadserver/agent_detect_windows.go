//go:build windows

package orcadserver

import (
	"cmp"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const procCacheTTL = 2500 * time.Millisecond

type windowsProcess struct {
	pid        uint32
	ppid       uint32
	createTime int64
	name       string
}

// sysProcessInfo reuses the NtQuerySystemInformation buffer (hundreds of KiB) across
// snapshots. uint64 elements keep the SYSTEM_PROCESS_INFORMATION records aligned.
var sysProcessInfo struct {
	sync.Mutex
	buf []uint64
}

// readProcessSnapshot reads the processes of orcad's Windows session in one
// NtQuerySystemInformation call; Windows has no `ps` to run.
func readProcessSnapshot() (procSnapshot, error) {
	procs, err := readWindowsProcesses()
	if err != nil {
		return procSnapshot{}, err
	}
	return buildWindowsProcSnapshot(procs, processConsoleHost), nil
}

func readWindowsProcesses() ([]windowsProcess, error) {
	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil {
		return nil, err
	}
	sysProcessInfo.Lock()
	defer sysProcessInfo.Unlock()
	if sysProcessInfo.buf == nil {
		sysProcessInfo.buf = make([]uint64, 64<<10) // 512 KiB
	}
	for {
		buf := sysProcessInfo.buf
		var need uint32
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(&buf[0]), uint32(len(buf)*8), &need)
		if err == nil {
			break
		}
		if !errors.Is(err, windows.STATUS_INFO_LENGTH_MISMATCH) {
			return nil, err
		}
		// Leave headroom: processes started since the size query grow the table again.
		sysProcessInfo.buf = make([]uint64, max(len(buf)*2, int(need)/8+8192))
	}
	procs := make([]windowsProcess, 0, 256)
	base := unsafe.Pointer(&sysProcessInfo.buf[0])
	for off := uintptr(0); ; {
		p := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Add(base, off))
		// PIDs 0 and 4 are the idle and System processes.
		if pid := uint32(p.UniqueProcessID); pid > 4 && p.SessionID == session {
			procs = append(procs, windowsProcess{
				pid:        pid,
				ppid:       uint32(p.InheritedFromUniqueProcessID),
				createTime: p.CreateTime,
				name:       p.ImageName.String(),
			})
		}
		if p.NextEntryOffset == 0 {
			return procs, nil
		}
		off += uintptr(p.NextEntryOffset)
	}
}

// buildWindowsProcSnapshot links each process to its parent, oldest first. Windows keeps a
// process's parent PID after the parent exits and may hand that PID to a newer process, so a
// parent counts only while a process older than the child holds its PID. Other processes are
// grouped under the console host (conhost or ConPTY's OpenConsole) they are attached to.
func buildWindowsProcSnapshot(procs []windowsProcess, consoleHostOf func(pid uint32) uint32) procSnapshot {
	slices.SortFunc(procs, func(a, b windowsProcess) int { return cmp.Compare(a.createTime, b.createTime) })
	byPID := make(map[uint32]*windowsProcess, len(procs))
	for i := range procs {
		byPID[procs[i].pid] = &procs[i]
	}
	snap := procSnapshot{byPP: make(map[uint32][]procSnapshotEntry, len(procs))}
	for i := range procs {
		p := &procs[i]
		entry := procSnapshotEntry{pid: p.pid, ppid: p.ppid, comm: p.name}
		if parent := byPID[p.ppid]; parent != nil && parent.createTime <= p.createTime {
			snap.byPP[p.ppid] = append(snap.byPP[p.ppid], entry)
			continue
		}
		// A process without a console reports another PID here, typically its creator's; only
		// a console host that predates the process is the console it is attached to.
		host := byPID[consoleHostOf(p.pid)]
		if host == nil || host.createTime > p.createTime || !isConsoleHostImage(host.name) {
			continue
		}
		if snap.consoleOrphans == nil {
			snap.consoleOrphans = make(map[uint32][]procSnapshotEntry)
		}
		snap.consoleOrphans[host.pid] = append(snap.consoleOrphans[host.pid], entry)
	}
	return snap
}

func isConsoleHostImage(name string) bool {
	return strings.EqualFold(name, "conhost.exe") || strings.EqualFold(name, "OpenConsole.exe")
}

// processConsoleHost returns the PID the kernel records as pid's console host, or 0. For a
// process without a console the value is not a console host, so callers must verify it.
func processConsoleHost(pid uint32) uint32 {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var host uintptr
	if windows.NtQueryInformationProcess(h, windows.ProcessConsoleHostProcess, unsafe.Pointer(&host), uint32(unsafe.Sizeof(host)), nil) != nil {
		return 0
	}
	// The low two bits carry flags, not PID bits.
	return uint32(host &^ 3)
}

// readSingleProcess inspects one live process by its image and command line.
func readSingleProcess(pid int) (procSnapshotEntry, bool) {
	if pid <= 0 {
		return procSnapshotEntry{}, false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return procSnapshotEntry{}, false
	}
	defer windows.CloseHandle(h)
	var creation, exit, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &creation, &exit, &kernel, &user) != nil || exit.HighDateTime != 0 || exit.LowDateTime != 0 {
		return procSnapshotEntry{}, false
	}
	var image [windows.MAX_PATH * 2]uint16
	size := uint32(len(image))
	if windows.QueryFullProcessImageName(h, 0, &image[0], &size) != nil {
		return procSnapshotEntry{}, false
	}
	return procSnapshotEntry{
		pid:  uint32(pid),
		comm: filepath.Base(windows.UTF16ToString(image[:size])),
		args: processArgs(h),
	}, true
}

func readProcessArgs(pid int) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	return processArgs(h)
}

// processArgs returns the process's argv joined by spaces like `ps` args, with `\` as `/` so
// the shared classifiers match package paths such as `@anthropic-ai/claude-code`.
func processArgs(h windows.Handle) string {
	argv, err := windows.DecomposeCommandLine(processCommandLine(h))
	if err != nil {
		return ""
	}
	return strings.ReplaceAll(strings.Join(argv, " "), `\`, "/")
}

// processCommandLine reads ProcessCommandLineInformation (Windows 8.1+): a UNICODE_STRING
// followed by the text it points to.
func processCommandLine(h windows.Handle) string {
	buf := make([]uint64, 128)
	for range 3 {
		var need uint32
		err := windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), uint32(len(buf)*8), &need)
		if err == nil {
			return (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0])).String()
		}
		if int(need) <= len(buf)*8 {
			return ""
		}
		buf = make([]uint64, int(need)/8+1)
	}
	return ""
}
