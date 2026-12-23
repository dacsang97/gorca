//go:build linux

package orcadserver

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/dacsang97/gorca/internal/orcad"
)

// clipboardAttachmentDir is the private folder for pasted images and dropped files, made on use.
//
// Linux's /tmp is shared by every user, so a fixed name there could be a folder somebody else made
// first. The folder goes in $XDG_RUNTIME_DIR (the user's own, mode 0700, emptied when the session
// ends) when there is one, and otherwise in /tmp under a name with the user's id; either way it
// must be this user's own, or it is refused.
func clipboardAttachmentDir() (string, error) {
	base, name := os.TempDir(), "gorca-clipboard-images-"+strconv.Itoa(os.Getuid())
	if run := os.Getenv("XDG_RUNTIME_DIR"); run != "" && filepath.IsAbs(run) && ownedPrivateDir(run) == nil {
		base, name = run, "gorca-clipboard-images"
	}
	dir := filepath.Join(base, name)
	if err := orcad.EnsurePrivateDir(dir); err != nil {
		return "", err
	}
	return dir, ownedPrivateDir(dir)
}

// ownedPrivateDir: dir is a real folder (not a link) of this user that nobody else can enter.
func ownedPrivateDir(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.IsDir() || !ok || st.Uid != uint32(os.Getuid()) || fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s is not a private folder of this user", dir)
	}
	return nil
}
