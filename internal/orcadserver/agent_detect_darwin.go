//go:build darwin

package orcadserver

import (
	"bytes"
	"encoding/binary"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const procCacheTTL = 1200 * time.Millisecond

// readProcessSnapshot reads all non-zombie processes owned by the current UID via
// unix.SysctlKinfoProcSlice("kern.proc.all"), eliminating periodic /bin/ps spawns on macOS.
func readProcessSnapshot() (procSnapshot, error) {
	kprocs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return procSnapshot{}, err
	}
	uid := uint32(os.Getuid())
	byPP := make(map[uint32][]procSnapshotEntry, 128)
	for i := range kprocs {
		kp := &kprocs[i]
		// P_stat == 5 (SZOMB)
		if kp.Proc.P_stat == 5 {
			continue
		}
		if kp.Eproc.Ucred.Uid != uid {
			continue
		}
		pid := uint32(kp.Proc.P_pid)
		ppid := uint32(kp.Eproc.Ppid)
		if pid == 0 {
			continue
		}
		comm := cstringFromBytes(kp.Proc.P_comm[:])
		byPP[ppid] = append(byPP[ppid], procSnapshotEntry{
			pid:  pid,
			ppid: ppid,
			comm: comm,
		})
	}
	return procSnapshot{byPP: byPP}, nil
}

// processConsoleHost is Windows-only; Unix PTYs reach every job through the process tree.
func processConsoleHost(uint32) uint32 { return 0 }

// readSingleProcess inspects a single PID directly via kern.proc.pid + argc-bounded KERN_PROCARGS2.
func readSingleProcess(pid int) (procSnapshotEntry, bool) {
	if pid <= 0 {
		return procSnapshotEntry{}, false
	}
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || kp == nil || kp.Proc.P_stat == 5 {
		return procSnapshotEntry{}, false
	}
	if kp.Eproc.Ucred.Uid != uint32(os.Getuid()) {
		return procSnapshotEntry{}, false
	}
	comm := cstringFromBytes(kp.Proc.P_comm[:])
	args := readProcessArgs(pid)
	return procSnapshotEntry{
		pid:  uint32(kp.Proc.P_pid),
		ppid: uint32(kp.Eproc.Ppid),
		comm: comm,
		args: args,
	}, true
}

// readProcessArgs parses Darwin KERN_PROCARGS2 strictly bounded by the leading int32 argc
// so zero envp secret bytes ever enter Go strings.
func readProcessArgs(pid int) string {
	if pid <= 0 {
		return ""
	}
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(raw) < 4 {
		return ""
	}
	return parseDarwinProcArgs2(raw)
}

func parseDarwinProcArgs2(raw []byte) string {
	if len(raw) < 4 {
		return ""
	}
	argc := int(int32(binary.LittleEndian.Uint32(raw[:4])))
	if argc <= 0 || argc > 1024 {
		return ""
	}
	pos := 4
	// Skip exec_path (NUL-terminated).
	nul := bytes.IndexByte(raw[pos:], 0)
	if nul < 0 {
		return ""
	}
	pos += nul
	// Skip trailing NUL alignment padding between exec_path and argv[0].
	for pos < len(raw) && raw[pos] == 0 {
		pos++
	}
	var parts []string
	for len(parts) < argc && pos < len(raw) {
		end := bytes.IndexByte(raw[pos:], 0)
		if end < 0 {
			parts = append(parts, string(raw[pos:]))
			break
		}
		parts = append(parts, string(raw[pos:pos+end]))
		pos += end + 1
	}
	return strings.Join(parts, " ")
}

func cstringFromBytes(buf []byte) string {
	if idx := bytes.IndexByte(buf, 0); idx >= 0 {
		return string(buf[:idx])
	}
	return string(buf)
}
