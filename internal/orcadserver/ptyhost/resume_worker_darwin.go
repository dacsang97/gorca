package ptyhost

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func resumeUnelevated() bool {
	uid, gid := os.Getuid(), os.Getgid()
	if uid <= 0 || uid != os.Geteuid() || gid <= 0 || gid != os.Getegid() {
		return false
	}
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", os.Getpid())
	return err == nil && kp != nil && kp.Eproc.Pcred.P_svuid == uint32(uid) && kp.Eproc.Pcred.P_svgid == uint32(gid)
}

func resumeBootScope() (string, string) {
	boot, _ := unix.Sysctl("kern.bootsessionuuid")
	return strings.TrimSpace(boot), ""
}

func resumeProbeProcess(pid, uid int) (resumeProcess, resumePresence) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || kp == nil || int(kp.Proc.P_pid) != pid {
		if errors.Is(unix.Kill(pid, 0), unix.ESRCH) {
			return resumeProcess{}, resumeGone
		}
		return resumeProcess{}, resumeUnknown
	}
	if kp.Proc.P_stat == 5 { // SZOMB: the process has already exited.
		return resumeProcess{}, resumeGone
	}
	start := kp.Proc.P_starttime
	if start.Sec <= 0 || start.Usec < 0 || start.Usec >= 1_000_000 {
		return resumeProcess{}, resumeUnknown
	}
	return resumeProcess{
		resumeProcessID: resumeProcessID{PID: pid, Start: uint64(start.Sec)*1_000_000 + uint64(start.Usec)},
		parent:          int(kp.Eproc.Ppid),
		owned: uid >= 0 && kp.Eproc.Ucred.Uid == uint32(uid) &&
			kp.Eproc.Pcred.P_ruid == uint32(uid) && kp.Eproc.Pcred.P_svuid == uint32(uid),
	}, resumeAlive
}

// This worker has no Darwin proc_pidinfo vnode-path helper. Use the normal
// configured working directory when an owner does not supply its own.
func resumeOwnerCWD(resumeProcessID) string { return "" }
