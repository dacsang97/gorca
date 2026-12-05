//go:build darwin

package orcad

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var darwinPlatformUUIDRe = regexp.MustCompile(`"IOPlatformUUID"\s*=\s*"([^"]+)"`)

// ProcessStartTimeMS returns the kernel process start timestamp in Unix milliseconds.
func ProcessStartTimeMS(pid int) (int64, bool) {
	if pid <= 0 {
		return 0, false
	}
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || kp == nil {
		return 0, false
	}
	// SZOMB == 5 in <sys/proc.h>: never treat an unreaped zombie as a live owner.
	if kp.Proc.P_stat == 5 {
		return 0, false
	}
	ms := int64(kp.Proc.P_starttime.Sec)*1000 + int64(kp.Proc.P_starttime.Usec)/1000
	if ms <= 0 {
		return 0, false
	}
	return ms, true
}

// ProcessParentPID returns the parent process ID of pid on macOS.
func ProcessParentPID(pid int) (int, bool) {
	if pid <= 0 {
		return 0, false
	}
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || kp == nil || kp.Proc.P_stat == 5 {
		return 0, false
	}
	return int(kp.Eproc.Ppid), true
}

// ProbeProcessAlive reports whether pid is alive and whether permission restrictions prevented full verification.
func ProbeProcessAlive(pid int) (alive bool, unverifiable bool) {
	if pid <= 0 {
		return false, false
	}
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err == nil && kp != nil {
		if kp.Proc.P_stat == 5 {
			return false, false
		}
		return true, false
	}
	if kerr := unix.Kill(pid, 0); kerr != nil {
		if errors.Is(kerr, unix.EPERM) {
			return true, true
		}
		if errors.Is(kerr, unix.ESRCH) {
			return false, false
		}
		return true, true
	}
	return true, false
}

func currentOwnerIdentity() string {
	return fmt.Sprintf("%d", os.Getuid())
}

func nodePlatformName() string { return "darwin" }

func readPIDNamespace() *string { return nil }

func readBootIdentity() *string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/sysctl", "-n", "kern.bootsessionuuid").Output()
	if err != nil {
		return nil
	}
	v := strings.TrimSpace(string(out))
	if v == "" {
		return nil
	}
	return &v
}

func readMachineIdentity() *string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
	if err != nil {
		return nil
	}
	m := darwinPlatformUUIDRe.FindSubmatch(out)
	if len(m) < 2 {
		return nil
	}
	v := strings.ToLower(strings.TrimSpace(string(m[1])))
	if len(v) != 36 || strings.Trim(v, "0-") == "" {
		return nil
	}
	return &v
}

func readProcessStartIdentity(pid int) *string {
	ms, ok := ProcessStartTimeMS(pid)
	if !ok || ms <= 0 {
		return nil
	}
	out := fmt.Sprintf("darwin-utc-start-ms:%d", ms)
	return &out
}

func writtenThisBoot(_ string) bool { return false }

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
		cmd.SysProcAttr = &unix.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
}

func StartCompanionDetached(cmd *exec.Cmd) error {
	DetachCompanionProcess(cmd)
	return cmd.Start()
}
