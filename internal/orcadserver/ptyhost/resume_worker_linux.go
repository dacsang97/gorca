package ptyhost

import (
	"bufio"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func resumeUnelevated() bool {
	uid, effective, saved := unix.Getresuid()
	gid, egid, sgid := unix.Getresgid()
	if uid <= 0 || uid != effective || uid != saved || gid <= 0 || gid != egid || gid != sgid {
		return false
	}
	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var caps [2]unix.CapUserData
	if err := unix.Capget(&header, &caps[0]); err != nil {
		return false
	}
	for _, cap := range caps {
		if cap.Effective != 0 || cap.Permitted != 0 || cap.Inheritable != 0 {
			return false
		}
	}
	return true
}

func resumeBootScope() (string, string) {
	procSelf, _ := os.Readlink("/proc/self")
	if procSelf != strconv.Itoa(os.Getpid()) {
		return "", "" // The mounted procfs isn't in our PID namespace.
	}
	ns, err := os.Readlink("/proc/self/ns/pid")
	if err != nil || ns == "" {
		return "", ""
	}
	boot, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(boot)), ns
}

func resumeProcDir(pid int) (int, error) {
	return unix.Open("/proc/"+strconv.Itoa(pid), unix.O_RDONLY|unix.O_CLOEXEC|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
}

func resumeProbeProcess(pid, uid int) (resumeProcess, resumePresence) {
	fd, err := resumeProcDir(pid)
	if err != nil {
		if errors.Is(unix.Kill(pid, 0), unix.ESRCH) {
			return resumeProcess{}, resumeGone
		}
		return resumeProcess{}, resumeUnknown
	}
	defer unix.Close(fd)
	p, status := resumeLinuxStat(fd, pid)
	if status == resumeAlive && uid >= 0 {
		p.owned = resumeLinuxOwned(fd, uid)
	}
	return p, status
}

func resumeLinuxStat(fd, pid int) (resumeProcess, resumePresence) {
	stat, err := resumeOpenProcFile(fd, "stat")
	if errors.Is(err, unix.ESRCH) || errors.Is(err, unix.ENOENT) && errors.Is(unix.Kill(pid, 0), unix.ESRCH) {
		return resumeProcess{}, resumeGone
	}
	if err != nil {
		return resumeProcess{}, resumeUnknown
	}
	data, err := io.ReadAll(stat)
	_ = stat.Close()
	if err != nil {
		if errors.Is(err, unix.ESRCH) {
			return resumeProcess{}, resumeGone
		}
		return resumeProcess{}, resumeUnknown
	}
	text := string(data)
	end := strings.LastIndexByte(text, ')')
	if end < 0 {
		return resumeProcess{}, resumeUnknown
	}
	fields := strings.Fields(text[end+1:])
	if len(fields) <= 19 {
		return resumeProcess{}, resumeUnknown
	}
	switch fields[0] {
	case "Z", "X", "x":
		return resumeProcess{}, resumeGone
	}
	parent, pErr := strconv.Atoi(fields[1])
	start, sErr := strconv.ParseUint(fields[19], 10, 64)
	if pErr != nil || sErr != nil || start == 0 {
		return resumeProcess{}, resumeUnknown
	}
	return resumeProcess{resumeProcessID: resumeProcessID{PID: pid, Start: start}, parent: parent}, resumeAlive
}

func resumeOpenProcFile(dir int, name string) (*os.File, error) {
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func resumeLinuxOwned(dir, uid int) bool {
	status, err := resumeOpenProcFile(dir, "status")
	if err != nil {
		return false
	}
	defer status.Close()
	scanner := bufio.NewScanner(status)
	for scanner.Scan() {
		if raw, ok := strings.CutPrefix(scanner.Text(), "Uid:"); ok {
			ids := strings.Fields(raw)
			wanted := strconv.Itoa(uid)
			return len(ids) == 4 && ids[0] == wanted && ids[1] == wanted && ids[2] == wanted && ids[3] == wanted
		}
	}
	return false
}

func resumeOwnerCWD(owner resumeProcessID) string {
	fd, err := resumeProcDir(owner.PID)
	if err != nil {
		return ""
	}
	defer unix.Close(fd)
	p, status := resumeLinuxStat(fd, owner.PID)
	if status != resumeAlive || p.resumeProcessID != owner {
		return ""
	}
	var buf [4096]byte
	n, err := unix.Readlinkat(fd, "cwd", buf[:])
	if err != nil || n >= len(buf) {
		return ""
	}
	path := string(buf[:n])
	if !filepath.IsAbs(path) || strings.HasSuffix(path, " (deleted)") {
		return ""
	}
	return path
}
