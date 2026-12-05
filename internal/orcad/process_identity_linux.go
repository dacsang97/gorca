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

// ProcessStartTimeMS returns the kernel process start timestamp in Unix milliseconds on Linux.
func ProcessStartTimeMS(pid int) (int64, bool) {
	if pid <= 0 {
		return 0, false
	}
	statBytes, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, false
	}
	statStr := string(statBytes)
	closeParen := strings.LastIndexByte(statStr, ')')
	if closeParen < 0 || closeParen+2 >= len(statStr) {
		return 0, false
	}
	fields := strings.Fields(statStr[closeParen+2:])
	if len(fields) <= 19 {
		return 0, false
	}
	if fields[0] == "Z" || fields[0] == "X" || fields[0] == "x" {
		return 0, false
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil || ticks <= 0 {
		return 0, false
	}
	procStat, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, false
	}
	var btimeSec int64
	for _, line := range strings.Split(string(procStat), "\n") {
		if strings.HasPrefix(line, "btime ") {
			btimeSec, _ = strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "btime ")), 10, 64)
			break
		}
	}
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
	statBytes, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, false
	}
	statStr := string(statBytes)
	closeParen := strings.LastIndexByte(statStr, ')')
	if closeParen < 0 || closeParen+2 >= len(statStr) {
		return 0, false
	}
	fields := strings.Fields(statStr[closeParen+2:])
	if len(fields) < 2 || fields[0] == "Z" || fields[0] == "X" || fields[0] == "x" {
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
	statBytes, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err == nil {
		statStr := string(statBytes)
		closeParen := strings.LastIndexByte(statStr, ')')
		if closeParen >= 0 && closeParen+2 < len(statStr) {
			fields := strings.Fields(statStr[closeParen+2:])
			if len(fields) > 0 && (fields[0] == "Z" || fields[0] == "X" || fields[0] == "x") {
				return false, false
			}
		}
		return true, false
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
	if pid <= 0 {
		return nil
	}
	statBytes, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return nil
	}
	statStr := string(statBytes)
	closeParen := strings.LastIndexByte(statStr, ')')
	if closeParen < 0 || closeParen+2 >= len(statStr) {
		return nil
	}
	fields := strings.Fields(statStr[closeParen+2:])
	if len(fields) <= 19 || fields[0] == "Z" || fields[0] == "X" || fields[0] == "x" {
		return nil
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil || ticks < 0 {
		return nil
	}
	out := fmt.Sprintf("linux-start-ticks:%d", ticks)
	return &out
}

func writtenThisBoot(path string) bool {
	procStat, err := os.ReadFile("/proc/stat")
	if err != nil {
		return false
	}
	var btimeSec int64
	for _, line := range strings.Split(string(procStat), "\n") {
		if strings.HasPrefix(line, "btime ") {
			btimeSec, _ = strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "btime ")), 10, 64)
			break
		}
	}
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
