//go:build linux

package orcad

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// The comm field can contain spaces and parentheses. State follows its final ')'.
func processStatFields(pid int) ([]string, error) {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return nil, err
	}
	stat := string(raw)
	end := strings.LastIndexByte(stat, ')')
	if end < 0 || end+2 >= len(stat) {
		return nil, nil
	}
	return strings.Fields(stat[end+2:]), nil
}

func exitedProcessStat(fields []string) bool {
	return len(fields) > 0 && (fields[0] == "Z" || fields[0] == "X" || fields[0] == "x")
}

func processStartTicks(pid int) (int64, bool) {
	if pid <= 0 {
		return 0, false
	}
	fields, err := processStatFields(pid)
	if err != nil || len(fields) <= 19 || exitedProcessStat(fields) {
		return 0, false
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	return ticks, err == nil
}

func linuxBootTimeSec() int64 {
	procStat, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0
	}
	for line := range strings.SplitSeq(string(procStat), "\n") {
		if value, ok := strings.CutPrefix(line, "btime "); ok {
			sec, _ := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			return sec
		}
	}
	return 0
}

// ProcessStartTimeMS returns the kernel process start timestamp in Unix milliseconds on Linux.
func ProcessStartTimeMS(pid int) (int64, bool) {
	ticks, ok := processStartTicks(pid)
	if !ok || ticks <= 0 {
		return 0, false
	}
	btimeSec := linuxBootTimeSec()
	if btimeSec <= 0 {
		return 0, false
	}
	// Standard Linux USER_HZ is 100 ticks/sec.
	return btimeSec*1000 + (ticks*1000)/100, true
}

// ProcessParentPID returns the parent process ID of pid on Linux.
func ProcessParentPID(pid int) (int, bool) {
	if pid <= 0 {
		return 0, false
	}
	fields, err := processStatFields(pid)
	if err != nil || len(fields) < 2 || exitedProcessStat(fields) {
		return 0, false
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil || ppid < 0 {
		return 0, false
	}
	return ppid, true
}

// ProbeProcessAlive reports whether pid is alive and whether permission restrictions prevented full verification.
func ProbeProcessAlive(pid int) (alive bool, unverifiable bool) {
	if pid <= 0 {
		return false, false
	}
	fields, err := processStatFields(pid)
	if err == nil {
		return !exitedProcessStat(fields), false
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
		return true, true
	}
	if kerr := syscall.Kill(pid, 0); kerr != nil {
		if errors.Is(kerr, syscall.EPERM) {
			return true, true
		}
		if errors.Is(kerr, syscall.ESRCH) {
			return false, false
		}
		return true, true
	}
	return true, false
}

func currentOwnerIdentity() string {
	return fmt.Sprintf("%d", os.Getuid())
}

func nodePlatformName() string { return "linux" }

func readPIDNamespace() *string {
	ns, err := os.Readlink("/proc/self/ns/pid")
	if err != nil || ns == "" {
		return nil
	}
	return &ns
}

func readBootIdentity() *string {
	raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return nil
	}
	v := strings.TrimSpace(string(raw))
	if v == "" {
		return nil
	}
	return &v
}

func readMachineIdentity() *string {
	raw, err := os.ReadFile("/etc/machine-id")
	if err != nil {
		return nil
	}
	v := strings.ToLower(strings.TrimSpace(string(raw)))
	if len(v) != 32 || strings.Trim(v, "0") == "" {
		return nil
	}
	return &v
}

func readProcessStartIdentity(pid int) *string {
	ticks, ok := processStartTicks(pid)
	if !ok || ticks < 0 {
		return nil
	}
	out := fmt.Sprintf("linux-start-ticks:%d", ticks)
	return &out
}

func writtenThisBoot(path string) bool {
	btimeSec := linuxBootTimeSec()
	if btimeSec <= 0 {
		return false
	}
	st, err := os.Stat(path)
	if err != nil {
		return false
	}
	return st.ModTime().UnixMilli() > btimeSec*1000
}

func restrictPathOwnerOnly(path string, isDir bool) error {
	mode := os.FileMode(0o600)
	if isDir {
		mode = 0o700
	}
	return os.Chmod(path, mode)
}

func HideConsoleWindow(*exec.Cmd) {}

func DetachCompanionProcess(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
}

func StartCompanionDetached(cmd *exec.Cmd) error {
	DetachCompanionProcess(cmd)
	return cmd.Start()
}
