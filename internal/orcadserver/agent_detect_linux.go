//go:build linux

package orcadserver

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const procCacheTTL = 1200 * time.Millisecond

// procArgsMax bounds how much of /proc/<pid>/cmdline is read: agents are identified by their first
// few arguments, and a huge command line must not make every detection slow.
const procArgsMax = 64 << 10

// readProcessSnapshot reads the live processes owned by the current UID from /proc, with no
// `ps` spawn. A process another user owns is skipped, as on macOS: its command line is not ours
// to read.
func readProcessSnapshot() (procSnapshot, error) {
	dir, err := os.Open("/proc")
	if err != nil {
		return procSnapshot{}, err
	}
	names, err := dir.Readdirnames(-1)
	_ = dir.Close()
	if err != nil && len(names) == 0 {
		return procSnapshot{}, err
	}
	uid := uint32(os.Getuid())
	byPP := make(map[uint32][]procSnapshotEntry, 128)
	for _, name := range names {
		pid64, err := strconv.ParseUint(name, 10, 32)
		if err != nil || pid64 == 0 {
			continue
		}
		if !procOwnedBy("/proc/"+name, uid) {
			continue
		}
		entry, ok := readProcStat(uint32(pid64))
		if !ok {
			continue
		}
		byPP[entry.ppid] = append(byPP[entry.ppid], entry)
	}
	return procSnapshot{byPP: byPP}, nil
}

// procOwnedBy: the process at path (/proc/<pid>) runs as uid. That folder belongs to the process's
// user even when the process is non-dumpable, which gives only the files in it to root.
func procOwnedBy(path string, uid uint32) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Uid == uid
}

// processConsoleHost is Windows-only; Unix PTYs reach every job through the process tree.
func processConsoleHost(uint32) uint32 { return 0 }

// readSingleProcess inspects one process of the current user, with its command line.
func readSingleProcess(pid int) (procSnapshotEntry, bool) {
	if pid <= 0 || !procOwnedBy("/proc/"+strconv.Itoa(pid), uint32(os.Getuid())) {
		return procSnapshotEntry{}, false
	}
	entry, ok := readProcStat(uint32(pid))
	if !ok {
		return procSnapshotEntry{}, false
	}
	entry.args = readProcessArgs(pid)
	return entry, true
}

// readProcessArgs is the process's command line, its arguments joined by spaces ("" when it
// cannot be read: another user's process, one that exited, or a kernel thread).
func readProcessArgs(pid int) string {
	if pid <= 0 {
		return ""
	}
	f, err := os.Open("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, procArgsMax)
	n, _ := f.Read(buf)
	return parseProcCmdline(buf[:n])
}

func parseProcCmdline(raw []byte) string {
	raw = bytes.TrimRight(raw, "\x00")
	if len(raw) == 0 {
		return ""
	}
	return strings.TrimSpace(string(bytes.ReplaceAll(raw, []byte{0}, []byte{' '})))
}

func readProcStat(pid uint32) (procSnapshotEntry, bool) {
	data, err := os.ReadFile("/proc/" + strconv.FormatUint(uint64(pid), 10) + "/stat")
	if err != nil {
		return procSnapshotEntry{}, false
	}
	comm, ppid, ok := parseProcStat(string(data))
	if !ok {
		return procSnapshotEntry{}, false
	}
	return procSnapshotEntry{pid: pid, ppid: ppid, comm: comm}, true
}

// parseProcStat reads the command name and parent from /proc/<pid>/stat
// ("pid (comm) state ppid ..."). The command is parenthesised and may itself hold spaces and
// parentheses, so the fields are located from the last ')'. A zombie, dead or untraceable entry
// is refused.
func parseProcStat(stat string) (comm string, ppid uint32, ok bool) {
	open := strings.IndexByte(stat, '(')
	closeParen := strings.LastIndexByte(stat, ')')
	if open < 0 || closeParen < open {
		return "", 0, false
	}
	fields := strings.Fields(stat[closeParen+1:])
	if len(fields) < 2 {
		return "", 0, false
	}
	switch fields[0] {
	case "Z", "X", "x":
		return "", 0, false
	}
	parent, err := strconv.ParseUint(fields[1], 10, 32)
	if err != nil {
		return "", 0, false
	}
	return stat[open+1 : closeParen], uint32(parent), true
}
