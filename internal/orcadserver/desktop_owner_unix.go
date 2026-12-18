//go:build !windows

package orcadserver

import (
	"os"
	"path/filepath"
	"syscall"
)

// ownedByRoot: the file, and every folder from its app bundle (or its own folder) down to it, are
// root's and not writable by group or others: only an administrator could have put it there.
// (The folder holding the bundle, /Applications, is the admin group's by design: a bundle put in
// another's place there is not root's.)
func ownedByRoot(path string) bool {
	top := appBundleOf(path)
	if top == "" {
		top = filepath.Dir(path)
	}
	for p := path; ; p = filepath.Dir(p) {
		fi, err := os.Lstat(p)
		if err != nil {
			return false
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok || st.Uid != 0 || fi.Mode().Perm()&0o022 != 0 {
			return false
		}
		if p == top || p == filepath.Dir(p) {
			return true
		}
	}
}
