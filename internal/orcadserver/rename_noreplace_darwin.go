//go:build !ios

package orcadserver

import (
	"io/fs"
	"os"
	"runtime"
	"strings"

	"golang.org/x/sys/unix"
)

func exchangeSkillDirsAt(fromDir *os.File, fromName string, toDir *os.File, toName string) error {
	err := unix.RenameatxNp(int(fromDir.Fd()), fromName, int(toDir.Fd()), toName, unix.RENAME_SWAP)
	runtime.KeepAlive(fromDir)
	runtime.KeepAlive(toDir)
	if err == unix.ENOTSUP {
		return errSkillExchangeUnsupported
	}
	return err
}

func renameNoClobberAt(fromDir *os.File, fromName string, toDir *os.File, toName string) error {
	if fromName == "" || fromName == "." || fromName == ".." || strings.ContainsRune(fromName, '/') ||
		toName == "" || toName == "." || toName == ".." || strings.ContainsRune(toName, '/') {
		return fs.ErrInvalid
	}
	err := unix.RenameatxNp(int(fromDir.Fd()), fromName, int(toDir.Fd()), toName, unix.RENAME_EXCL)
	runtime.KeepAlive(fromDir)
	runtime.KeepAlive(toDir)
	return err
}
