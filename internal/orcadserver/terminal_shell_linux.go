//go:build linux

package orcadserver

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// defaultLoginShellLookup reads the account's login shell from the user database, which a shell
// changed with `chsh` is written to. getent asks every source the system is set up with (files,
// LDAP, SSSD); /etc/passwd alone answers when getent is missing.
func defaultLoginShellLookup() (string, error) {
	uid := strconv.Itoa(os.Getuid())
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "/usr/bin/getent", "passwd", uid).Output(); err == nil {
		if shell := passwdShell(string(out), uid); shell != "" {
			return shell, nil
		}
	}
	if data, err := os.ReadFile("/etc/passwd"); err == nil {
		if shell := passwdShell(string(data), uid); shell != "" {
			return shell, nil
		}
	}
	return "", errors.New("login shell not found in the user database")
}

// passwdShell returns the shell field of the passwd entry for uid in db (name:pw:uid:gid:gecos:home:shell).
func passwdShell(db, uid string) string {
	for line := range strings.Lines(db) {
		fields := strings.Split(strings.TrimRight(line, "\r\n"), ":")
		if len(fields) >= 7 && fields[2] == uid {
			return strings.TrimSpace(fields[6])
		}
	}
	return ""
}
