package orcadserver

import (
	"io/fs"
	"os"
	"path/filepath"
)

func renameNoClobber(root *os.Root, oldPath, newPath string) error {
	if !filepath.IsLocal(oldPath) || !filepath.IsLocal(newPath) {
		return fs.ErrInvalid
	}
	if oldPath == newPath {
		_, err := root.Lstat(oldPath)
		return err
	}
	oldParent, newParent := filepath.Dir(oldPath), filepath.Dir(newPath)
	from, err := root.Open(oldParent)
	if err != nil {
		return err
	}
	defer from.Close()
	to := from
	if oldParent != newParent {
		to, err = root.Open(newParent)
		if err != nil {
			return err
		}
		defer to.Close()
	}
	return renameNoClobberAt(from, filepath.Base(oldPath), to, filepath.Base(newPath))
}
