//go:build windows

package orcad

import (
	"errors"
	"fmt"
	"os/exec"
	"os/user"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// ProcessStartTimeMS returns the Win32 CreationTime of pid in Unix milliseconds.
func ProcessStartTimeMS(pid int) (int64, bool) {
	if pid <= 0 {
		return 0, false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return 0, false
	}
	// On Windows, OpenProcess + GetProcessTimes still succeeds for an exited process while any
	// handle remains open; a non-zero ExitTime proves the process has already terminated.
	if exit.HighDateTime != 0 || exit.LowDateTime != 0 {
		return 0, false
	}
	ns := creation.Nanoseconds()
	if ns <= 0 {
		return 0, false
	}
	return ns / 1_000_000, true
}

// ProcessParentPID returns the parent process ID of pid on Windows.
func ProcessParentPID(pid int) (int, bool) {
	if pid <= 0 {
		return 0, false
	}
	if alive, _ := ProbeProcessAlive(pid); !alive {
		return 0, false
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		return 0, false
	}
	for {
		if int(pe.ProcessID) == pid {
			return int(pe.ParentProcessID), true
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return 0, false
}

// ProbeProcessAlive reports whether pid is alive and whether ERROR_ACCESS_DENIED prevented verification.
func ProbeProcessAlive(pid int) (alive bool, unverifiable bool) {
	if pid <= 0 {
		return false, false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return probeAccessDeniedPID(uint32(pid), windows.Process32Next)
		}
		return false, false
	}
	defer windows.CloseHandle(h)
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return true, true
	}
	if exit.HighDateTime != 0 || exit.LowDateTime != 0 {
		return false, false
	}
	return true, false
}

// Access denied is inconclusive unless a complete process snapshot omits the PID.
func probeAccessDeniedPID(pid uint32, next func(windows.Handle, *windows.ProcessEntry32) error) (bool, bool) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return true, true
	}
	defer windows.CloseHandle(snap)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if windows.Process32First(snap, &entry) != nil {
		return true, true
	}
	for {
		if entry.ProcessID == pid {
			return true, true
		}
		switch err := next(snap, &entry); {
		case errors.Is(err, windows.ERROR_NO_MORE_FILES):
			return false, false
		case err != nil:
			return true, true
		}
	}
}

// CurrentUserSIDString returns the current process token user SID string (e.g. S-1-5-21-...).
func CurrentUserSIDString() (string, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return tu.User.Sid.String(), nil
}

func currentOwnerIdentity() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		// Strip DOMAIN\ prefix if present to match Node os.userInfo().username.
		if idx := strings.LastIndexByte(u.Username, '\\'); idx >= 0 && idx+1 < len(u.Username) {
			return u.Username[idx+1:]
		}
		return u.Username
	}
	if sid, err := CurrentUserSIDString(); err == nil && sid != "" {
		return strings.ToLower(sid)
	}
	return ""
}

func nodePlatformName() string { return "win32" }

func readBootIdentity() *string { return nil }

func readPIDNamespace() *string { return nil }

func readMachineIdentity() *string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Cryptography`, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer k.Close()
	val, _, err := k.GetStringValue("MachineGuid")
	if err != nil {
		return nil
	}
	v := strings.ToLower(strings.TrimSpace(val))
	if len(v) != 36 || v == "00000000-0000-0000-0000-000000000000" {
		return nil
	}
	out := "win32-machine-guid:" + v
	return &out
}

func readProcessStartIdentity(pid int) *string {
	ms, ok := ProcessStartTimeMS(pid)
	if !ok || ms <= 0 {
		return nil
	}
	out := fmt.Sprintf("win32-creation-ms:%d", ms)
	return &out
}

func writtenThisBoot(_ string) bool { return false }

var (
	ownerDACLOnce sync.Once
	ownerFileDACL *windows.ACL
	ownerDirDACL  *windows.ACL
	ownerDACLErr  error
)

func cachedOwnerDACL(isDir bool) (*windows.ACL, error) {
	ownerDACLOnce.Do(func() {
		sid, err := CurrentUserSIDString()
		if err != nil {
			ownerDACLErr = err
			return
		}
		fileSD, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;" + sid + ")")
		if err != nil {
			ownerDACLErr = err
			return
		}
		fileDACL, _, err := fileSD.DACL()
		if err != nil {
			ownerDACLErr = err
			return
		}
		dirSD, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + sid + ")")
		if err != nil {
			ownerDACLErr = err
			return
		}
		dirDACL, _, err := dirSD.DACL()
		if err != nil {
			ownerDACLErr = err
			return
		}
		ownerFileDACL = fileDACL
		ownerDirDACL = dirDACL
	})
	if ownerDACLErr != nil {
		return nil, ownerDACLErr
	}
	if isDir {
		return ownerDirDACL, nil
	}
	return ownerFileDACL, nil
}

func restrictPathOwnerOnly(path string, isDir bool) error {
	dacl, err := cachedOwnerDACL(isDir)
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	)
}

func HideConsoleWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
}

func DetachCompanionProcess(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS
}

func StartCompanionDetached(cmd *exec.Cmd) error {
	DetachCompanionProcess(cmd)
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_BREAKAWAY_FROM_JOB
	err := cmd.Start()
	if err != nil && errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		// Parent Job Object forbids breakaway: fall back cleanly to detached hidden process group.
		cmd.SysProcAttr.CreationFlags &^= windows.CREATE_BREAKAWAY_FROM_JOB
		return cmd.Start()
	}
	return err
}
